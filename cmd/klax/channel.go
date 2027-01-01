package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"strings"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/timing"
	"github.com/PiDmitrius/klax/internal/transport"
)

// channel is one way to reach the daemon: a messenger or the web UI. A prefix of its own names it in
// chat ids ("tg:123") and in the maps of the daemon.
type channel struct {
	transport.Transport                                           // delivers what klax writes
	format              string                                    // of the text klax writes itself: "html", or "" for plain
	hello               func() (account string, err error)        // whether the platform accepts the bot, and as whom; nil for the web UI
	run                 func(ctx context.Context, account string) // receives until ctx is cancelled
}

// messengers are the chat platforms klax can use, in the order they are listed and connected.
var messengers = []string{"tg", "mx", "vk", "ym"}

// openChannels prepares every configured channel without any I/O: whether a platform can be reached
// is found out by connect. The result is not changed afterwards, so it is read without a lock.
func (d *daemon) openChannels() error {
	cfg := d.cfg
	d.channels = make(map[string]channel)
	if cfg.TelegramToken != "" {
		d.channels["tg"] = d.openTG(cfg.TelegramToken)
	}
	if cfg.MaxToken != "" {
		d.channels["mx"] = d.openMAX(cfg.MaxToken)
	}
	if cfg.VKToken != "" {
		d.channels["vk"] = d.openVK(cfg.VKToken)
	}
	if cfg.YmToken != "" {
		d.channels["ym"] = d.openYM(cfg.YmToken)
	}
	if cfg.UIListen == "" {
		return nil
	}
	tokens, err := buildUITokens(cfg.Users)
	if err != nil {
		return fmt.Errorf("ui config: %w", err)
	}
	if len(tokens) > 0 {
		d.uiHub = newUIHub()
		d.rebuildFileTokenIndex() // load every session's links.json so existing tokens resolve at once
		server := &uiServer{d: d, addr: cfg.UIListen, tokens: tokens}
		d.channels[uiPrefix] = channel{Transport: &uiTransport{d: d}, run: func(ctx context.Context, _ string) { server.run(ctx) }}
	}
	return nil
}

func hasConfiguredTransport(cfg *config.Config) bool {
	if cfg.TelegramToken != "" || cfg.MaxToken != "" || cfg.VKToken != "" || cfg.YmToken != "" {
		return true
	}
	// The web UI can be the only configured channel.
	if cfg.UIListen != "" {
		for _, u := range cfg.Users {
			if u.UIToken != "" || u.UIReadToken != "" {
				return true
			}
		}
	}
	return false
}

// announceStartup tells the messengers the daemon is up, without waiting: a send retries for up to
// sendTimeout per user against an unreachable platform, and nothing on the startup path may block on
// that. The UI reads the same fact from /api/state.
func (d *daemon) announceStartup(text string) { go d.notifyMessengerUsers(text) }

// connection is what a channel does until ctx ends: it tries to reach the platform and then receives.
type connection struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{} // closed when nothing of it runs any more
}

// connect starts a channel that is configured and not turned off, in the background: a platform that
// does not answer holds up nothing else. Used at startup and by `/transports on`, so enabling always
// revalidates.
//
// Idempotent, and that is load-bearing: a second poll loop of a transport would confirm the messages of
// the first one and move the bot's cursor underneath it.
func (d *daemon) connect(name string) {
	c, ok := d.channels[name]
	d.mu.Lock()
	defer d.mu.Unlock()
	last := d.conns[name]
	if !ok || d.disabled[name] || last != nil && last.ctx.Err() == nil {
		return
	}
	conn := &connection{done: make(chan struct{})}
	conn.ctx, conn.cancel = context.WithCancel(context.Background())
	d.conns[name] = conn
	go func() {
		defer close(conn.done)
		defer conn.cancel()
		if last != nil {
			<-last.done
		}
		account, ok := "", true
		if c.hello != nil {
			account, ok = greet(conn.ctx, name, c.hello)
		}
		if ok {
			log.Printf("poll started: %s", name)
			c.run(conn.ctx, account)
			log.Printf("poll stopped: %s", name)
		}
	}()
}

// disconnect turns a channel off: it neither receives nor tries to reach its platform.
func (d *daemon) disconnect(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.disabled[name] = true
	if conn := d.conns[name]; conn != nil {
		conn.cancel()
	}
}

// greet repeats a platform's handshake until it succeeds and reports whether it has. A permanent error
// (a bad or revoked token) and the end of ctx give up.
func greet(ctx context.Context, name string, hello func() (string, error)) (account string, ok bool) {
	for attempt := 0; ctx.Err() == nil; attempt++ {
		account, err := hello()
		if err == nil {
			return account, ctx.Err() == nil
		}
		if isPermanentStartupError(err) {
			log.Printf("[FAIL] %s not connected: %v — other transports are unaffected", name, err)
			return "", false
		}
		wait := retryWait(err, timing.RetryDelay(attempt))
		log.Printf("%s unreachable: %v (retry in %v)", name, err, wait)
		sleepCtx(ctx, wait)
	}
	return "", false
}

func isPermanentStartupError(err error) bool {
	var apiErr *transport.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Platform {
	case "tg", "max", "ym":
		return apiErr.Code == 400 || apiErr.Code == 401 || apiErr.Code == 403
	case "vk":
		return apiErr.Code == 5 || apiErr.Code == 15
	default:
		return false
	}
}

// transportPrefix extracts the transport prefix from a chatID (e.g. "tg" from "tg:123").
func transportPrefix(chatID string) string {
	prefix, _, _ := strings.Cut(chatID, ":")
	return prefix
}

// transportFor returns the transport, raw chatID (prefix stripped), and format for a prefixed chatID.
// The transport is nil when its channel is not configured.
func (d *daemon) transportFor(chatID string) (transport.Transport, string, string) {
	prefix, raw, _ := strings.Cut(chatID, ":")
	c := d.channels[prefix]
	return c.Transport, raw, c.format
}

// answerFormat is the delivery format for a rendered agent answer (and its
// progress log) in a chat: the static per-transport default, upgraded to "rich"
// when the global Telegram rich-message toggle (/rich) is on. Command/UI replies
// deliberately keep the static default (hand-written legacy HTML), so only the
// agent's Markdown answer becomes a Rich Message.
func (d *daemon) answerFormat(chatID string) string {
	if transportPrefix(chatID) == "tg" && d.tgRich.Load() {
		return "rich"
	}
	_, _, f := d.transportFor(chatID)
	return f
}

// notifyAllUsers sends a message to all allowed users on enabled platforms and returns the seq of
// its UI notice. These are self-initiated messages (no replyTo).
func (d *daemon) notifyAllUsers(text string) uint64 {
	d.notifyMessengerUsers(text)
	return d.uiNotifyAll(text)
}

// Runs concurrently with the poll loops, and /transports mutates the disabled set under d.mu, so
// that set is snapshotted under the lock rather than read live.
func (d *daemon) notifyMessengerUsers(text string) {
	d.mu.Lock()
	disabled := maps.Clone(d.disabled)
	d.mu.Unlock()
	for _, chatID := range d.cfg.AllowedChats() {
		name := transportPrefix(chatID)
		if _, ok := d.channels[name]; !ok || disabled[name] {
			continue
		}
		log.Printf("notify %s", chatID)
		d.sendMessage(chatID, "", text)
	}
}
