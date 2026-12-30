package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/PiDmitrius/klax/internal/mdhtml"
	"github.com/PiDmitrius/klax/internal/runner"
	"github.com/PiDmitrius/klax/internal/transport"
)

// messengerDelivery streams a turn to a Telegram/MAX/VK chat. Its worker sets up
// the progress message chain (reusing the "В очереди" notice when nothing else
// happened in the chat) and edits it, rate-limited, as cumulative progress
// snapshots arrive. Final renders the answer (or error) and flushes it to the
// chain.
type messengerDelivery struct {
	d            *daemon
	ctx          context.Context // run context; /abort cancels it to unblock edits
	chatID       string
	replyTo      string
	chatFmt      string
	verbose      bool
	hasTransport bool

	// chain is the progress/answer message chain. Only the worker mutates it
	// until stopWorker() returns; Final reads it afterwards (no race).
	chain *messageChain

	logItems     []runner.ProgressEvent // accumulated by Progress, read by Final
	progressCh   chan []runner.ProgressEvent
	progressDone chan struct{}
	workerDone   chan struct{}
	stopOnce     sync.Once
}

func (d *daemon) newMessengerDelivery(ctx context.Context, msg queuedMsg, verbose bool) *messengerDelivery {
	t, _, _ := d.transportFor(msg.chatID)
	m := &messengerDelivery{
		d:            d,
		ctx:          ctx,
		chatID:       msg.chatID,
		replyTo:      msg.msgID,
		chatFmt:      d.answerFormat(msg.chatID),
		verbose:      verbose,
		hasTransport: t != nil,
		progressCh:   make(chan []runner.ProgressEvent, 1),
		progressDone: make(chan struct{}),
		workerDone:   make(chan struct{}),
	}
	m.startWorker(msg)
	return m
}

// open puts the turn's progress message into the chat. The notice about the queue becomes that
// message when nothing has happened in the chat since. Otherwise it points to the new one below.
func (m *messengerDelivery) open(msg queuedMsg) {
	if !m.hasTransport {
		return
	}
	d := m.d
	// Rich messages have their own message type: a Rich Message can only be
	// edit-streamed from a message that was *born* rich (editMessageText with
	// rich_message). So in rich mode the plain notice is never reused, and the
	// placeholder itself is created as rich.
	placeholder, format := "...", ""
	if m.chatFmt == "rich" {
		placeholder, format = "<p>…</p>", "rich"
	}
	id, activity := msg.notice.take()
	reuse := id != "" && m.chatFmt != "rich" && d.chatActivity(m.chatID) == activity
	if reuse {
		m.chain = newMessageChain(id)
		// The notice was created as a reply to msg.msgID — record that so its
		// first edit here resends it too (ym needs reply_message_id on every
		// edit or it drops the link).
		m.chain.replyTos[id] = m.replyTo
		m.chain.lastCreateActivity = activity
	}
	chain, err := d.syncMessageChain(m.ctx, m.chatID, m.replyTo, m.chain, placeholder, format)
	var refused *transport.APIError
	if errors.As(err, &refused) {
		chain = nil // Final starts anew instead of editing what cannot be edited
	}
	m.chain = chain
	if id != "" && !reuse {
		go d.markQueuedMessages([]queuedMsg{msg}, "↓")
	}
}

// startWorker opens the progress message and runs the rate-limited edit loop.
// onProgress hands it cumulative logItems snapshots via the mailbox channel and
// this goroutine does the network edits, so neither the start of the run nor
// reading its stdout waits for the messenger.
func (m *messengerDelivery) startWorker(msg queuedMsg) {
	d := m.d
	go func() {
		defer close(m.workerDone)
		m.open(msg)
		var lastSentText string
		for {
			var snapshot []runner.ProgressEvent
			select {
			case <-m.progressDone:
				return
			case s, ok := <-m.progressCh:
				if !ok {
					return
				}
				snapshot = s
			}
			select {
			case <-m.progressDone:
				return
			default:
			}
			chunks := withProgressEllipsis(formatLogChunks(snapshot, "", m.chatFmt, maxMessageLen), m.chatFmt, maxMessageLen)
			cacheKey := fmt.Sprintf("%q", chunks)
			if cacheKey == lastSentText {
				continue
			}
			lastSentText = cacheKey
			if m.chain != nil && len(m.chain.ids) > 0 {
				pc, err := d.syncMessageChainChunks(m.ctx, m.chatID, m.replyTo, m.chain, chunks, m.chatFmt)
				if err != nil {
					log.Printf("progress update failed: %v", err)
					continue
				}
				m.chain = pc
			}
			// Rate-limit edits so Telegram does not 429 us. Cancellation
			// shortcuts the wait so /abort unblocks quickly.
			select {
			case <-m.progressDone:
				return
			case <-m.ctx.Done():
			case <-time.After(progressEditInterval):
			}
		}
	}()
}

// Progress is the runner.ProgressFunc. It runs in the stdout-scanner goroutine
// and only ever appends and does a non-blocking mailbox send — never network.
func (m *messengerDelivery) Progress(ev runner.ProgressEvent) {
	if !m.verbose {
		return
	}
	// No upstream dedup here on purpose: the progress worker already suppresses
	// duplicate edits via its lastSentText check, and collapsing equal
	// ProgressEvents at this level would hide real repeats (same tool invoked
	// twice, same rate-limit warning reappearing after a cooldown).
	m.logItems = append(m.logItems, ev)
	snapshot := append([]runner.ProgressEvent(nil), m.logItems...)
	// Non-blocking mailbox: drop any stale pending snapshot in favour of the
	// newer, superset one. Never blocks the scanner.
	select {
	case m.progressCh <- snapshot:
	default:
		select {
		case <-m.progressCh:
		default:
		}
		select {
		case m.progressCh <- snapshot:
		default:
		}
	}
}

func (m *messengerDelivery) Warning(text string) {
	m.logItems = append(m.logItems, runner.ProgressEvent{
		Kind: runner.ProgressKindTool,
		Text: "⚠️ " + text,
	})
}

// stopWorker flushes the progress worker: the worker mutates chain, so any
// final-delivery path that reads chain must run this barrier first. Idempotent.
func (m *messengerDelivery) stopWorker() {
	m.stopOnce.Do(func() {
		close(m.progressDone)
		close(m.progressCh)
		<-m.workerDone
	})
}

func (m *messengerDelivery) Final(res runner.RunResult) {
	m.stopWorker()
	d := m.d

	if res.Error != nil {
		finalChunks := formatRunFailureChunks(m.logItems, m.chatFmt, res.Error)
		if m.hasTransport {
			// Deliver with chatFmt so a rich-formatted failure goes out as a Rich
			// Message (and reuses the rich-born progress chain when present).
			if _, err := d.syncFinalMessageChainChunks(m.chatID, m.replyTo, m.chain, finalChunks, m.chatFmt); err != nil {
				log.Printf("final error delivery failed: %v", err)
			}
		} else {
			d.sendMessage(m.chatID, m.replyTo, strings.Join(finalChunks, "\n\n"))
		}
		return
	}

	text := strings.TrimSpace(res.Text)
	if text == "" {
		text = "✅"
	}

	// Convert Claude's Markdown to the transport format.
	var formatted string
	switch m.chatFmt {
	case "rich":
		formatted = mdhtml.ConvertRich(text)
	case "html":
		// Telegram parse_mode=HTML supports <blockquote>; MAX's support is
		// unverified, so it keeps the legacy <pre> for quotes.
		formatted = mdhtml.Convert(text, transportPrefix(m.chatID) == "tg")
	default:
		formatted = text
	}

	// Build final message: progress log + separator + answer.
	var finalChunks []string
	if len(m.logItems) > 0 {
		finalChunks = formatLogChunks(m.logItems, formatted, m.chatFmt, maxMessageLen)
	} else {
		finalChunks = splitMessage(formatted, maxMessageLen, m.chatFmt)
	}

	if m.hasTransport {
		if _, err := d.syncFinalMessageChainChunks(m.chatID, m.replyTo, m.chain, finalChunks, m.chatFmt); err != nil {
			log.Printf("final delivery failed: %v", err)
		}
	}
}

func (m *messengerDelivery) Close() {
	m.stopWorker()
}
