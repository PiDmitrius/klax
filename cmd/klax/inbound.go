package main

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/PiDmitrius/klax/internal/inbound"
	"github.com/PiDmitrius/klax/internal/timing"
)

// posting is a message as a messenger delivers it, before the daemon decides whether to take it.
type posting struct {
	chatID string // with the messenger's prefix
	sender string // the direct chat of the sender: who they are to the allow-list
	ids    string // the answer to /id
	text   string
	files  []postedFile
	origin inbound.Origin
	nonce  string // the same when the message is delivered again, "" when it cannot be recognized
}

// postedFile is an attachment the messenger still holds. kind names it in the log and label to the
// sender when it cannot be fetched.
type postedFile struct {
	kind, label string
	fetch       func() (data []byte, name string, err error)
}

func fileLabel(kind, name string) string {
	if name == "" {
		return kind
	}
	return fmt.Sprintf("%s %q", kind, name)
}

// receive feeds the updates of a messenger's bot to the daemon until ctx is cancelled; read turns one into
// a posting, or refuses what is not a message. updates waits for new ones up to hold and confirms those it
// returned before. pause follows an empty answer of a platform that does not hold the request open.
//
// An update is handled and then confirmed by the next request. What came while klax was away is confirmed
// first, page by page: a message that brings klax down comes again once, not for ever.
func receive[U any](ctx context.Context, d *daemon, account string, pause time.Duration, updates func(hold time.Duration) ([]U, error), read func(U) (posting, bool)) {
	name := transportPrefix(account)
	ask := func(hold time.Duration) []U {
		for attempt := 0; d.waitOutboundReady(ctx, name) && ctx.Err() == nil && (hold > 0 || !d.isDraining()); attempt++ {
			batch, err := updates(hold)
			if err == nil {
				return batch
			}
			wait := retryWait(err, timing.RetryDelay(attempt))
			log.Printf("%s: getUpdates error: %v (retry in %v)", name, err, wait)
			sleepCtx(ctx, wait)
		}
		return nil
	}
	handle := func(batch []U) {
		for _, u := range batch {
			p, ok := read(u)
			if !ok {
				continue
			}
			// A message that klax has not confirmed in time comes again. VK numbers every one of a group chat 0.
			if id := p.origin.Message.ID; id != "" && id != "0" {
				p.nonce = account + " " + p.chatID + " " + id
			}
			d.handlePosting(p)
		}
	}
	for missed := ask(0); len(missed) > 0; {
		d.confirmed.RLock()
		next := ask(0)
		handle(missed)
		d.confirmed.RUnlock()
		missed = next
	}
	for ctx.Err() == nil {
		batch := ask(timing.PollHold)
		handle(batch)
		if len(batch) == 0 && pause > 0 {
			sleepCtx(ctx, pause)
		}
	}
}

// handlePosting answers /id to anyone. A direct message is taken from an allowed user. In a group with the
// group mode on, whoever addresses the bot is heard and can use the commands of a group, an allowed user
// the others too. What is not taken is dropped silently, its files unfetched.
func (d *daemon) handlePosting(p posting) {
	d.bumpChatActivity(p.chatID)
	if text := strings.TrimSpace(p.text); text == "/id" || strings.HasPrefix(text, "/id@") {
		d.sendPlain(p.chatID, "", p.ids)
		return
	}
	if p.text == "" && len(p.files) == 0 {
		return
	}
	msgID := p.origin.Message.ID
	allowed := slices.ContainsFunc(d.cfg.AllowedChats(), func(chat string) bool { return strings.EqualFold(chat, p.sender) })
	if !d.isGroupChat(p.chatID) {
		if allowed {
			d.handleInbound(Inbound{ChatID: p.chatID, MsgID: msgID, Text: p.text, Attachments: d.fetchFiles(p), Origin: p.origin, Nonce: p.nonce})
		}
		return
	}
	if strings.HasPrefix(p.text, "/") && (allowed || isGroupCommand(p.text)) {
		d.ensureSession(p.chatID, d.sessionKey(p.chatID))
		d.handleCommand(p.chatID, msgID, p.text)
		return
	}
	if blocked, addressed := d.groupAttachmentsBlocked(p.chatID, p.text, len(p.files) > 0); blocked {
		if addressed {
			d.sendPlain(p.chatID, msgID, "📎 Вложения выключены: /attachments on")
		}
		return
	}
	prompt, content, ok := d.groupPrompt(p.chatID, p.text, len(p.files) > 0)
	if !ok {
		return
	}
	attachments := d.fetchFiles(p)
	if !content && len(attachments) == 0 {
		return
	}
	d.ensureSession(p.chatID, d.sessionKey(p.chatID))
	d.enqueueToSessionOrigin(p.chatID, msgID, prompt, p.text, attachments, "", p.nonce, p.origin, nil)
}

// fetchFiles downloads the files of a posting and tells its sender which of them could not be.
func (d *daemon) fetchFiles(p posting) []attachment {
	var files []attachment
	var failed []string
	for _, f := range p.files {
		data, name, err := f.fetch()
		if err != nil {
			log.Printf("%s: download %s: %v", transportPrefix(p.chatID), f.kind, err)
			failed = append(failed, fmt.Sprintf("%s: %v", f.label, err))
			continue
		}
		files = append(files, attachment{filename: name, data: data})
	}
	if len(failed) > 0 {
		d.sendPlain(p.chatID, p.origin.Message.ID, "Не удалось скачать:\n• "+strings.Join(failed, "\n• "))
	}
	return files
}

// Inbound is a message taken from any channel, the web UI included.
type Inbound struct {
	admission   *sendAdmission
	ChatID      string
	MsgID       string // user's message ID (for replyTo)
	Text        string
	Attachments []attachment
	// TargetKlaxID binds the message to a specific session. "" means "the
	// active session" — every messenger uses this. The web UI sets it to a
	// tab's klax_id so a message lands in that tab even when it is not active.
	TargetKlaxID string
	Origin       inbound.Origin
	// RawMessage suppresses "/"-command dispatch: the text is always queued as a
	// message, never parsed as a slash command. The web UI sets this — it has no
	// chat commands (every action is a native control), so a message that starts
	// with "/" is just text for the agent.
	RawMessage bool
	// Nonce names the message: a repeated one is not queued again. "" is never repeated.
	Nonce string
}

// handleInbound runs a "/"-command or queues a message. It reports whether the message was accepted, so
// that the web UI can roll its optimistic echo back: an empty one is not, nor is one that comes while
// the daemon drains or to a missing session.
func (d *daemon) handleInbound(in Inbound) bool {
	text := strings.TrimSpace(in.Text)
	if text == "" && len(in.Attachments) == 0 {
		return false
	}
	sk := d.sessionKey(in.ChatID)
	d.ensureSession(in.ChatID, sk)
	if !in.RawMessage && strings.HasPrefix(text, "/") {
		d.handleCommand(in.ChatID, in.MsgID, text)
		// A command may have changed the session list/state (/new, /switch,
		// /model, ...) — refresh any UI tab strip watching this user.
		d.broadcastSessions(sk)
		return true
	}
	return d.enqueueToSessionOrigin(in.ChatID, in.MsgID, text, in.Text, in.Attachments, in.TargetKlaxID, in.Nonce, in.Origin, in.admission)
}
