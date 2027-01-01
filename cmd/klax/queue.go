package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/PiDmitrius/klax/internal/history"
	"github.com/PiDmitrius/klax/internal/inbound"
	"github.com/PiDmitrius/klax/internal/sessfiles"
	"github.com/PiDmitrius/klax/internal/session"
)

// progressEditInterval is the minimum gap between two Telegram edits of the
// same progress message. Keeps us well under Telegram's per-chat edit rate
// limit without coupling stdout reading to network latency. Matches the
// openclaw draft-stream default (DEFAULT_THROTTLE_MS = 1000) — at 500ms the
// rapid look-ahead/idle bursts from the runner could flicker.
const progressEditInterval = 1 * time.Second

// enqueueToSessionOrigin queues a message against a session in the chat. targetKlaxID
// selects which: "" binds to whichever session is active right now (every
// messenger path — /switch and /new after this only affect future messages),
// while a klax id binds to exactly that session (a web-UI tab), validated
// up front so a stale tab gets a clear error instead of silently hitting the
// active session.
// enqueueToSession returns true if the message was durably accepted (queued, or
// persisted-for-replay while draining), false if it was dropped (empty text and no
// files, no such session, or a durable-write failure) — the web UI's handleSend
// uses this to answer success vs restore the composer.
func (d *daemon) enqueueToSessionOrigin(chatID, msgID, text, originalText string, attachments []attachment, targetKlaxID, nonce string, origin inbound.Origin, admission *sendAdmission) bool {
	if text == "" && len(attachments) == 0 {
		d.sendMessage(chatID, msgID, "∅")
		return false
	}
	sk := d.sessionKey(chatID)
	var sess *session.Session
	if targetKlaxID != "" {
		// Explicit target (a UI tab): bind to exactly that session.
		sess = d.store.Get(sk, targetKlaxID)
		if sess == nil {
			d.sendMessage(chatID, msgID, "❌ Сессия не найдена.")
			return false
		}
	} else {
		// Bind the message to whichever session is active right now. /switch and
		// /new after this point only affect future messages — this one will run
		// against the captured session even if the user moves on.
		sess = d.store.Active(sk)
		if sess == nil {
			d.sendMessage(chatID, msgID, "❌ Нет активной сессии. Напиши /new")
			return false
		}
	}
	sr := d.getRunner(sk, sess.KlaxID)
	run, err := d.accept(sr, queuedMsg{chatID: chatID, msgID: msgID, text: text, originalText: originalText, sessKey: sk, klaxID: sess.KlaxID, origin: origin}, attachments, nonce, admission)
	if err != nil {
		if admission != nil {
			admission.err = err
		}
		if err.Code == "enqueue-failed" {
			d.sendMessage(chatID, msgID, "❌ Не удалось сохранить сообщение, попробуйте снова.")
		}
		return false
	}
	d.broadcastSessions(sk) // the detector publishes the turn from the durable log
	if run {
		go d.processSessionQueue(sr)
		go d.syncQueueNotices(sr)
	}
	return true
}

// accept records msg durably and puts it into its session's queue. There is nothing to run when it is
// a repeated message, or one left to the replay after the restart. Nothing under acceptMu waits for a
// messenger: the session's page and /abort would wait with it.
func (d *daemon) accept(sr *sessionRunner, msg queuedMsg, attachments []attachment, nonce string, admission *sendAdmission) (run bool, failure *apiError) {
	draining := d.isDraining()
	sr.acceptMu.Lock()
	defer sr.acceptMu.Unlock()
	sr.mu.Lock()
	closing := sr.closing
	sr.mu.Unlock()
	if closing || d.store.Get(msg.sessKey, msg.klaxID) == nil {
		return false, apiFailure("session-deleted")
	}

	// Write the files and the enq record before acking, with no disk I/O under sr.mu.
	// The in-memory queue holds only the turn sequence and stored names.
	readers := make([]sessfiles.NamedReader, 0, len(attachments))
	for _, a := range attachments {
		readers = append(readers, sessfiles.NamedReader{Name: a.filename, R: bytes.NewReader(a.data)})
	}
	turnSeq, files, duplicate, acceptedAt, err := sr.store.Enqueue(sessfiles.Incoming{
		ChatID: msg.chatID, MsgID: msg.msgID, Nonce: nonce, Text: msg.text, OriginalText: msg.originalText,
		Files: readers, Origin: msg.origin, Read: admission != nil && admission.read,
	})
	if err != nil {
		log.Printf("durable enqueue (%s/%s): %v", msg.sessKey, msg.klaxID, err)
		return false, apiFailure("enqueue-failed")
	}

	sr.mu.Lock()
	defer sr.mu.Unlock()
	if sr.results == nil {
		sr.results = make(map[int64]*turnWait)
	}
	msg.completion = sr.results[turnSeq]
	if !duplicate {
		msg.completion = newTurnWait()
		sr.results[turnSeq] = msg.completion
	}
	if admission != nil {
		admission.completion = msg.completion
	}
	if duplicate {
		return false, nil
	}
	// Accept-during-drain: the message is persisted but NOT started here — startup
	// replay re-enqueues it after the restart. No runner is launched, so there is no
	// drainWg Add-after-Wait race. The user still sees it land in the UI.
	if draining {
		msg.completion.fail("result-unavailable")
		sr.pruneResultsLocked()
		return false, nil
	}
	msg.turnSeq, msg.files, msg.acceptedAt = turnSeq, files, acceptedAt
	// The UI streams independently, so only a messenger is told about the queue.
	if sr.runner.IsBusy() && transportPrefix(msg.chatID) != uiPrefix {
		msg.notice = newQueueNotice()
	}
	sr.queue = append(sr.queue, msg)
	return true, nil
}

// queueNotice is the messenger message that shows a queued one its place and then becomes its
// progress message. Its lock is held while the messenger answers, so it is never taken under
// acceptMu or sr.mu.
type queueNotice struct {
	ctx      context.Context // ends when the message leaves the queue
	end      context.CancelFunc
	mu       sync.Mutex
	id       string // "" until sent
	text     string
	activity uint64 // chat activity right after it was sent
}

func newQueueNotice() *queueNotice {
	n := &queueNotice{}
	n.ctx, n.end = context.WithCancel(context.Background())
	return n
}

// take returns the notice's message and the chat activity right after it for a message that has left
// the queue. A request under way is waited for, but not repeated.
func (n *queueNotice) take() (id string, activity uint64) {
	if n == nil {
		return "", 0
	}
	n.end()
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.id, n.activity
}

// syncQueueNotice shows a queued message its present place. One that has left the queue is not
// touched: its notice belongs to whoever took it.
func (d *daemon) syncQueueNotice(sr *sessionRunner, msg queuedMsg) {
	n := msg.notice
	if n == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	sr.mu.Lock()
	place := slices.IndexFunc(sr.queue, func(m queuedMsg) bool { return m.turnSeq == msg.turnSeq }) + 1
	sr.mu.Unlock()
	text := fmt.Sprintf("⏳ В очереди: %d", place)
	if place == 0 || n.text == text {
		return
	}
	ctx, cancel := withDeliveryTimeout(n.ctx)
	defer cancel()
	res, err := d.performTransportOp(ctx, transportOp{
		fullChatID: msg.chatID,
		messageID:  n.id,
		replyTo:    msg.msgID,
		text:       text,
		returnID:   true,
		format:     "",
	})
	if err != nil {
		return
	}
	if n.id == "" {
		n.id, n.activity = res.messageID, res.activity
	}
	n.text = text
}

// syncQueueNotices shows the waiting messages their places. It runs beside whatever has changed the
// queue, one pass after another, so that the notices come to a chat in the order of the queue.
func (d *daemon) syncQueueNotices(sr *sessionRunner) {
	sr.noticesMu.Lock()
	defer sr.noticesMu.Unlock()
	sr.mu.Lock()
	queue := slices.Clone(sr.queue)
	sr.mu.Unlock()
	for _, msg := range queue {
		d.syncQueueNotice(sr, msg)
	}
}

// replayDurableQueues runs once at startup, before transports begin polling (so the
// session store and runner map are accessed single-threaded here). For every
// session it re-enqueues messages that were durably accepted but never started
// (enq without run — safe to run). A run without terminal is never auto-rerun, because the
// backend may already have done its work: it is closed as interrupted.
func (d *daemon) replayDurableQueues() {
	var repair []bindingRepair
	var warm []transcriptRef
	for sk, cs := range d.store.Chats {
		for _, sess := range cs.Sessions {
			if sess.BackendID != "" {
				backend := d.backendName(sk, sess)
				warm = append(warm, transcriptRef{sk, backend, sess.BackendID})
			}
			sr := d.getRunner(sk, sess.KlaxID)
			sr.store.RemoveTemps()
			reenq, recovered, err := sr.store.Replay()
			if err != nil {
				log.Printf("durable replay (%s/%s): %v", sk, sess.KlaxID, err)
				d.dropRunner(sk, sess.KlaxID)
				continue
			}
			turns, err := sr.store.InboundLog()
			if err != nil {
				log.Printf("durable replay queue (%s/%s): %v", sk, sess.KlaxID, err)
			}
			repair = append(repair, bindingRepairs(sk, sess.KlaxID, turns)...)
			for _, t := range recovered {
				log.Printf("durable replay: interrupted turn %d of %s/%s", t.Seq, sk, sess.KlaxID)
				if err := sr.store.MarkErr(t.Seq, turnErrInterrupted, sess.ContextWindow); err != nil {
					log.Printf("durable replay (%s/%s): %v", sk, sess.KlaxID, err)
					continue
				}
				// A chat that has since gone on to other turns needs no word about this one.
				if later := slices.ContainsFunc(turns, func(n sessfiles.Turn) bool { return n.Seq > t.Seq && n.Last != "enq" }); !later && transportPrefix(t.ChatID) != uiPrefix {
					format := d.answerFormat(t.ChatID)
					go d.deliverOutcome(t.ChatID, t.MsgID, nil, formatRunFailureChunks(nil, format, errors.New(turnErrInterrupted)), format)
				}
			}
			if len(reenq) == 0 {
				d.dropRunner(sk, sess.KlaxID) // no pending work — don't keep the runner
				continue
			}
			sr.mu.Lock()
			for _, t := range reenq {
				sr.queue = append(sr.queue, queuedMsg{
					chatID: t.ChatID, msgID: t.MsgID, text: t.Text,
					originalText: t.OriginalText,
					turnSeq:      t.Seq, files: t.Files,
					sessKey: sk, klaxID: sess.KlaxID,
					acceptedAt: t.TS, origin: t.Origin,
				})
			}
			n := len(sr.queue)
			sr.mu.Unlock()
			log.Printf("durable replay: re-enqueued %d message(s) for %s/%s", n, sk, sess.KlaxID)
			go d.processSessionQueue(sr)
		}
	}
	go d.repairBindings(repair)
	go d.warmTranscripts(warm...) // so the first UI request does not wait for its session
}

type transcriptRef struct{ sk, backend, session string }

// transcriptWarmer indexes transcripts nobody waits for, one at a time, smallest first.
type transcriptWarmer struct {
	mu      sync.Mutex
	pending map[transcriptRef]int64 // size when asked, the one being indexed included
}

// warmTranscripts has transcripts indexed in the background and wakes the user's tabs after each.
func (d *daemon) warmTranscripts(refs ...transcriptRef) {
	w := &d.warmer
	w.mu.Lock()
	defer w.mu.Unlock()
	idle := len(w.pending) == 0
	if w.pending == nil {
		w.pending = make(map[transcriptRef]int64)
	}
	for _, ref := range refs {
		if _, ok := w.pending[ref]; !ok {
			_, w.pending[ref], _ = history.Stat(ref.backend, ref.session)
		}
	}
	if idle && len(w.pending) > 0 {
		go d.runWarmer()
	}
}

func (d *daemon) runWarmer() {
	defer history.PruneIndexes(d.store.BackendIDs) // a queued scan can start after close
	w := &d.warmer
	w.mu.Lock()
	defer w.mu.Unlock()
	for len(w.pending) > 0 {
		var next transcriptRef
		size := int64(-1)
		for ref, n := range w.pending {
			if size < 0 || n < size {
				next, size = ref, n
			}
		}
		w.mu.Unlock()
		_, err := history.Load(next.backend, next.session)
		w.mu.Lock()
		delete(w.pending, next)
		if err != nil {
			log.Printf("transcript index (%s/%s): %v", next.sk, next.session, err)
			continue // the next detector pass asks again
		}
		d.broadcastSessions(next.sk)
	}
}

func (d *daemon) processSessionQueue(sr *sessionRunner) {
	sr.mu.Lock()
	if sr.processing {
		sr.mu.Unlock()
		return
	}
	sr.processing = true
	sr.mu.Unlock()

	var lastSK string
	d.drainWg.Add(1)
	defer d.drainWg.Done()

	defer func() {
		sr.mu.Lock()
		sr.processing = false
		restart, closing := len(sr.queue) > 0, sr.closing
		sr.mu.Unlock()
		if closing {
			history.PruneIndexes(d.store.BackendIDs) // the last turn can read its transcript after close
		}
		if lastSK != "" {
			d.broadcastSessions(lastSK)
		}
		if restart && !d.isDraining() {
			go d.processSessionQueue(sr)
		}
	}()

	for {
		sr.acceptMu.Lock()
		sr.mu.Lock()
		if len(sr.queue) == 0 || d.isStopping() {
			sr.mu.Unlock()
			sr.acceptMu.Unlock()
			return
		}
		msg := sr.queue[0]
		sr.queue = sr.queue[1:]
		lastSK = msg.sessKey
		sr.mu.Unlock()
		sr.acceptMu.Unlock()
		go d.syncQueueNotices(sr)

		// A message just left the queue to run — refresh the queue depth.
		d.broadcastSessions(msg.sessKey)

		d.runBackend(msg)
		sr.mu.Lock()
		sr.pruneResultsLocked()
		sr.mu.Unlock()
	}
}

func (d *daemon) clearSessionQueue(sk string, klaxID string) []queuedMsg {
	sr := d.lookupRunner(sk, klaxID)
	if sr == nil {
		return nil
	}
	sr.mu.Lock()
	queued := append([]queuedMsg(nil), sr.queue...)
	sr.queue = nil
	sr.mu.Unlock()
	return queued
}

// abortSession cancels any in-flight run for the session and marks its queued
// messages as aborted. Cancelling the run context makes Runner.Run SIGTERM →
// SIGKILL the backend's process group, so this reaches grandchildren (e.g. rust
// codex behind the npm shim). Returns true if there was anything to abort.
//
// When closing is set (the /nuke teardown path) the runner is flagged so a run
// caught between dequeue and installing its cancel handle bails in runBackend
// instead of launching the backend against a session about to be deleted. On
// that path the active check also counts processing — not just runner.IsBusy()
// — so the same window is reported as aborted. Plain /abort (closing=false)
// keeps the original IsBusy()-only check: it cannot stop a run that has no
// cancel handle yet, so claiming it did would be a lie.
func (d *daemon) abortSession(sk string, klaxID string, closing bool) bool {
	sr := d.lookupRunner(sk, klaxID)
	var cancelFn context.CancelFunc
	var active bool
	if sr != nil {
		sr.acceptMu.Lock()
		defer sr.acceptMu.Unlock()
		sr.mu.Lock()
		if closing {
			for _, completion := range sr.results {
				completion.fail("session-deleted")
			}
			sr.closing = true
		}
		cancelFn = sr.cancel
		active = sr.runner.IsBusy() || (closing && sr.processing)
		sr.mu.Unlock()
	}
	queued := d.clearSessionQueue(sk, klaxID)
	// Durably mark the dropped queued turns aborted, so a restart's replay does not
	// resurrect work the user just aborted (they were enq-without-run on disk).
	if sr != nil {
		for _, qm := range queued {
			qm.completion.fail("aborted")
			if err := sr.store.MarkErr(qm.turnSeq, turnErrAborted, 0); err != nil && !errors.Is(err, sessfiles.ErrRemoved) {
				log.Printf("durable MarkErr aborted (%s/%s): %v", sk, klaxID, err)
			}
			// The err is durable (MarkErr); the broadcastSessions below pokes the live channel, which
			// publishes the error block from the durable log — no separate error event.
		}
	}
	if sr != nil {
		sr.mu.Lock()
		sr.pruneResultsLocked()
		sr.mu.Unlock()
	}
	hasWork := active || cancelFn != nil || len(queued) > 0
	if cancelFn != nil {
		cancelFn()
	}
	go d.abortQueuedMessages(queued)
	d.broadcastSessions(sk)
	return hasWork
}

// cancelQueued removes one not-yet-started message from the session queue once its
// cancellation is durable. found is false when it is no longer queued; a durable-write
// failure leaves it queued and returns the error.
func (d *daemon) cancelQueued(sk, klaxID string, seq int64) (found bool, err error) {
	sr := d.lookupRunner(sk, klaxID)
	if sr == nil {
		return false, nil
	}
	sr.acceptMu.Lock()
	defer sr.acceptMu.Unlock()
	sr.mu.Lock()
	for _, m := range sr.queue {
		found = found || m.turnSeq == seq
	}
	sr.mu.Unlock()
	if !found {
		return false, nil
	}
	if err := sr.store.MarkErr(seq, turnErrCancelled, 0); err != nil {
		return true, err
	}
	sr.mu.Lock()
	var qm queuedMsg
	for i, m := range sr.queue {
		if m.turnSeq == seq {
			qm = m
			sr.queue = append(sr.queue[:i:i], sr.queue[i+1:]...)
			break
		}
	}
	sr.pruneResultsLocked()
	sr.mu.Unlock()
	qm.completion.fail(turnErrCancelled)
	go d.markQueuedMessages([]queuedMsg{qm}, "❌ Отменено.")
	go d.syncQueueNotices(sr)
	d.broadcastSessions(sk)
	return true, nil
}

func (d *daemon) abortQueuedMessages(msgs []queuedMsg) {
	d.markQueuedMessages(msgs, "❌ Прервано.")
}

// markQueuedMessages rewrites the notices of messages that have left the queue.
func (d *daemon) markQueuedMessages(msgs []queuedMsg, text string) {
	for _, qm := range msgs {
		id, _ := qm.notice.take()
		if id == "" {
			continue
		}
		ctx, cancel := withDeliveryTimeout(context.Background())
		_, err := d.performTransportOp(ctx, transportOp{
			fullChatID: qm.chatID,
			messageID:  id,
			replyTo:    qm.msgID,
			text:       text,
			format:     "",
		})
		cancel()
		if err != nil {
			log.Printf("failed to rewrite a queue notice: %v", err)
		}
	}
}
