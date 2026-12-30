package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"strings"
	"time"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/timing"
	"github.com/PiDmitrius/klax/internal/transport"
)

// channel is one way to reach the daemon: a messenger or the web UI. A prefix of its own names it in
// chat ids ("tg:123") and in the maps of the daemon.
type channel struct {
	transport.Transport                           // delivers what klax writes
	format              string                    // of the text klax writes itself: "html", or "" for plain
	hello               func() error              // whether the platform accepts the bot; nil for the web UI
	run                 func(ctx context.Context) // receives until ctx is cancelled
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
		d.channels[uiPrefix] = channel{Transport: &uiTransport{d: d}, run: (&uiServer{d: d, addr: cfg.UIListen, tokens: tokens}).run}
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

// connectTransport runs one transport's startup handshake in the background and starts its poll loop
// when it succeeds. A transient failure retries forever; a permanent one (bad or revoked token)
// abandons this transport's connection attempt and leaves the rest of the daemon running.
func connectTransport(name string, handshake func() error, onReady, onDone func()) {
	go func() {
		if onDone != nil {
			defer onDone()
		}
		for attempt := 0; ; attempt++ {
			err := handshake()
			if err == nil {
				onReady()
				return
			}
			if isPermanentStartupError(err) {
				log.Printf("[FAIL] %s not connected: %v — other transports are unaffected", name, err)
				return
			}
			wait := retryWait(err, connectBackoff(attempt))
			log.Printf("%s unreachable: %v (retry in %v)", name, err, wait)
			time.Sleep(wait)
		}
	}()
}

// announceStartup tells the messengers the daemon is up, without waiting: a send retries for up to
// sendTimeout per user against an unreachable platform, and nothing on the startup path may block on
// that. The UI reads the same fact from /api/state.
func (d *daemon) announceStartup(text string) { go d.notifyMessengerUsers(text) }

// connect runs the readiness check of a messenger that is configured and not turned off in the
// background, and starts its poll loop when it succeeds. Used at startup and by `/transports on`,
// so enabling always revalidates.
//
// Idempotent, and that is load-bearing: the handshake drains the platform's pending updates, which
// DISCARDS them. Re-running it against a transport that is already polling would eat live messages
// and mutate the bot's cursor underneath its own poll loop.
func (d *daemon) connect(name string) {
	c, ok := d.channels[name]
	d.mu.Lock()
	_, polling := d.pollCtx[name]
	if !ok || polling || d.disabled[name] || d.connecting[name] {
		d.mu.Unlock()
		return
	}
	d.connecting[name] = true
	d.mu.Unlock()

	connectTransport(name, c.hello, func() { d.startPoll(name) }, func() {
		d.mu.Lock()
		delete(d.connecting, name)
		d.mu.Unlock()
	})
}

// connectBackoff is a variable so tests can shorten the schedule.
var connectBackoff = timing.RetryDelay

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
	if prefix, _, ok := strings.Cut(chatID, ":"); ok {
		return prefix
	}
	return "tg" // legacy chatIDs without prefix are telegram
}

// transportFor returns the transport, raw chatID (prefix stripped), and format for a prefixed chatID.
func (d *daemon) transportFor(chatID string) (transport.Transport, string, string) {
	if prefix, raw, ok := strings.Cut(chatID, ":"); ok {
		if c, ok := d.channels[prefix]; ok {
			return c.Transport, raw, c.format
		}
	}
	c := d.channels["tg"]
	return c.Transport, chatID, c.format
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

// startPoll starts receiving from the given channel.
func (d *daemon) startPoll(name string) {
	d.mu.Lock()
	// A background handshake can succeed long after `/transports off` was issued — the retry runs for
	// as long as the platform is down. Read the flag here, when the poll actually starts, so a
	// disabled transport stays disabled. `/transports on` clears it before calling.
	if d.disabled[name] {
		d.mu.Unlock()
		log.Printf("poll start skipped: %s is disabled", name)
		return
	}
	// Stop existing loop if running.
	if cancel, ok := d.pollCtx[name]; ok {
		cancel()
	}
	c, ok := d.channels[name]
	if !ok {
		d.mu.Unlock()
		log.Printf("poll start skipped: no channel %q", name)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.pollCtx[name] = cancel
	d.mu.Unlock()

	go c.run(ctx)
	log.Printf("poll started: %s", name)
}

// stopPoll stops receiving from the given channel.
func (d *daemon) stopPoll(name string) {
	d.mu.Lock()
	if cancel, ok := d.pollCtx[name]; ok {
		cancel()
		delete(d.pollCtx, name)
	}
	d.mu.Unlock()
	log.Printf("poll stopped: %s", name)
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
