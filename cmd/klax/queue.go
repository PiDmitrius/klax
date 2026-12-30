package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/PiDmitrius/klax/internal/history"
	"github.com/PiDmitrius/klax/internal/inbound"
	"github.com/PiDmitrius/klax/internal/promptcanon"
	"github.com/PiDmitrius/klax/internal/runner"
	"github.com/PiDmitrius/klax/internal/sessfiles"
	"github.com/PiDmitrius/klax/internal/session"
	"github.com/PiDmitrius/klax/internal/turnaudit"
)

// progressEditInterval is the minimum gap between two Telegram edits of the
// same progress message. Keeps us well under Telegram's per-chat edit rate
// limit without coupling stdout reading to network latency. Matches the
// openclaw draft-stream default (DEFAULT_THROTTLE_MS = 1000) — at 500ms the
// rapid look-ahead/idle bursts from the runner could flicker.
const progressEditInterval = 1 * time.Second

func sanitizeAttachmentFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == string(filepath.Separator) {
		return "attachment"
	}
	return name
}

func formatRunFailureChunks(logItems []runner.ProgressEvent, format string, err error) []string {
	// In rich mode each trailing marker must be its own block, and the error text
	// must be escaped so stray <, > or & don't break the rich parser.
	mark := func(s string) string {
		if format == "rich" {
			return "<p>" + s + "</p>"
		}
		return s
	}
	errLine := func(e error) string {
		s := fmt.Sprintf("❌ Ошибка: %v", e)
		switch format {
		case "rich":
			return "<p>" + htmlEscapeLogText(s) + "</p>"
		case "html":
			return htmlEscapeLogText(s)
		}
		return s
	}

	if errors.Is(err, context.Canceled) {
		if len(logItems) > 0 {
			return formatLogChunks(logItems, mark("❌ Прервано."), format, maxMessageLen)
		}
		return splitMessage(mark("❌ Прервано."), maxMessageLen, format)
	}
	if err.Error() == turnErrAuditStartFailed {
		return splitMessage(mark("❌ Ошибка инфраструктуры аудита: запрос не был запущен."), maxMessageLen, format)
	}

	if len(logItems) > 0 {
		return formatLogChunks(logItems, errLine(err), format, maxMessageLen)
	}
	return splitMessage(errLine(err), maxMessageLen, format)
}

func (d *daemon) syncFinalMessageChain(fullChatID, replyTo string, chain *messageChain, text, format string) (*messageChain, error) {
	ctx, cancel := withDeliveryTimeout(context.Background())
	defer cancel()
	return d.syncMessageChain(ctx, fullChatID, replyTo, chain, text, format)
}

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

	// Durably accept the message BEFORE acking: write its files and append a fsynced
	// enq record, holding only the durable-store lock — never sr.mu (the two-lock
	// rule: no disk I/O under sr.mu). The bytes go to disk; the in-memory queue then
	// holds only a reference (turnSeq + stored names + marker).
	readers := make([]sessfiles.NamedReader, 0, len(attachments))
	for _, a := range attachments {
		readers = append(readers, sessfiles.NamedReader{Name: a.filename, R: bytes.NewReader(a.data)})
	}
	turnSeq, _, files, duplicate, acceptedAt, err := sr.store.EnqueueOrigin(msg.chatID, msg.msgID, nonce, msg.text, msg.originalText, readers, msg.origin, admission != nil && admission.read)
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
// (enq without run — safe to run). A run without terminal is never auto-rerun
// because the backend may already have written a transcript answer; the read model
// resolves idle run records to done instead of showing a permanent spinner.
func (d *daemon) replayDurableQueues() {
	var repair []bindingRepair
	var warm []transcriptRef
	for sk, cs := range d.store.Chats {
		for _, sess := range cs.Sessions {
			if sess.BackendID != "" {
				backend := resolveSessionBackend(sess, d.scopeDefaults(sk), d.cfg.GetDefaultBackend())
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
			for _, t := range recovered {
				log.Printf("durable replay: recovered run without terminal for %s/%s turn %d", sk, sess.KlaxID, t.Seq)
			}
			if turns, err := sr.store.InboundLog(); err != nil {
				log.Printf("durable replay queue (%s/%s): %v", sk, sess.KlaxID, err)
			} else {
				repair = append(repair, bindingRepairs(sk, sess.KlaxID, turns)...)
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
		restart := len(sr.queue) > 0
		sr.mu.Unlock()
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
		if len(sr.queue) == 0 {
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

func (d *daemon) runBackend(msg queuedMsg) {
	defer msg.completion.fail(turnErrRunStartFailed)
	sk := msg.sessKey
	// Look up the session bound at enqueue time. If the user deleted the
	// session in the meantime the message has nowhere to land — surface that
	// instead of silently picking a different session.
	sess := d.store.Get(sk, msg.klaxID)
	if sess == nil {
		msg.completion.fail("session-deleted")
		d.sendMessage(msg.chatID, msg.msgID, "❌ Сессия удалена, сообщение не обработано.")
		return
	}

	sr := d.getRunner(sk, sess.KlaxID)

	// Create a cancellable context for this run.
	// /abort cancels it, which stops both claude and retry loops.
	ctx, cancel := context.WithCancel(context.Background())
	sr.mu.Lock()
	sr.cancel = cancel
	closing := sr.closing
	sr.mu.Unlock()
	defer cancel()
	// Clear the cancel handle once the run is done so a later /abort on an
	// idle session reports "Нет активных сообщений в сессии." instead of the abort text.
	defer func() {
		sr.mu.Lock()
		sr.cancel = nil
		sr.mu.Unlock()
	}()

	// Guard against /nuke racing this run. closing and sr.cancel are read/written
	// under the same sr.mu as abortSession, so the two orderings are covered:
	//   - abortSession ran first → we observe closing here and bail;
	//   - we installed cancel first → abortSession sees it and cancels our ctx.
	// The remaining case is /nuke having already dropped the runner, so getRunner
	// above handed us a fresh sr without closing; the store.Get re-check catches
	// it, since dropRunner only happens after the session is Deleted.
	if closing || d.store.Get(sk, sess.KlaxID) == nil {
		d.dropRunner(sk, sess.KlaxID)
		d.abortQueuedMessages([]queuedMsg{msg})
		return
	}

	// Output for this turn goes through a per-turn Delivery, picked by the
	// chat's transport. The messenger delivery owns the progress message chain,
	// the rate-limited edit worker and the final render/split; the UI delivery
	// streams raw events. Persisting the session below stays here (not in the
	// delivery) so business logic is not duplicated across delivery backends.
	verbose := d.chatVerboseEnabled(msg.chatID)
	del := d.deliveryFor(ctx, msg, verbose)
	defer del.Close()

	prompt, tmpDir, err := d.buildTurnPrompt(sr, msg)
	if tmpDir != "" {
		defer os.RemoveAll(tmpDir)
	}
	if err != nil {
		msg.completion.fail(turnErrAttachmentsMissing)
		log.Printf("buildTurnPrompt (%s/%s): %v", sk, sess.KlaxID, err)
		if mErr := sr.store.MarkErr(msg.turnSeq, turnErrAttachmentsMissing, 0); mErr != nil && !errors.Is(mErr, sessfiles.ErrRemoved) {
			log.Printf("durable MarkErr (%s/%s): %v", sk, sess.KlaxID, mErr)
		}
		del.Final(runner.RunResult{Error: errors.New(turnErrAttachmentsMissing)})
		return
	}

	prompt = promptcanon.Canonical(prompt)
	backend := d.backendFor(sk, sess)
	if sess.Backend == "" {
		sess, err = d.store.UpdateSessionPersisted(sk, sess.KlaxID, nil, func(cur *session.Session) {
			cur.Backend = backend.Name()
		})
		if err != nil {
			log.Printf("save session backend (%s/%s): %v", sk, msg.klaxID, err)
			_ = sr.store.MarkErr(msg.turnSeq, turnErrRunStartFailed, 0)
			del.Final(runner.RunResult{Error: errors.New(turnErrRunStartFailed)})
			return
		}
	}
	fromEvent := int64(0)
	if sess.BackendID != "" {
		if _, cursor, snapErr := history.Snapshot(backend.Name(), sess.BackendID); snapErr != nil {
			log.Printf("transcript cursor (%s/%s): %v", sk, sess.KlaxID, snapErr)
			if mErr := sr.store.MarkErr(msg.turnSeq, turnErrRunStartFailed, 0); mErr != nil && !errors.Is(mErr, sessfiles.ErrRemoved) {
				log.Printf("durable MarkErr (%s/%s): %v", sk, sess.KlaxID, mErr)
			}
			del.Final(runner.RunResult{Error: errors.New(turnErrRunStartFailed)})
			return
		} else {
			fromEvent = cursor
		}
	}
	// MarkRun is a hard pre-run fence: if the durable append fails we must NOT run
	// the backend, or a crash would replay the (still enq) turn and duplicate work.
	if err := sr.store.MarkRunMeta(msg.turnSeq, backend.Name(), sess.BackendID, promptcanon.Digest(prompt), fromEvent); err != nil {
		log.Printf("durable MarkRun (%s/%s): %v", sk, sess.KlaxID, err)
		if mErr := sr.store.MarkErr(msg.turnSeq, turnErrRunStartFailed, 0); mErr != nil && !errors.Is(mErr, sessfiles.ErrRemoved) {
			log.Printf("durable MarkErr (%s/%s): %v", sk, sess.KlaxID, mErr)
		}
		del.Final(runner.RunResult{Error: errors.New(turnErrRunStartFailed)})
		return
	}
	if sess.BackendID != "" {
		// This durable cursor closes the preceding run's interval; reconcile it
		// before the backend can append this turn's record.
		d.reconcileBindings(sk, sess.KlaxID, backend.Name(), sess.BackendID)
	}
	// enq→run is now durable — poke so the tab flips "queued"→"processing" immediately. The turn
	// has no answer block yet (the backend may "think" for seconds), and the delivery-creation poke
	// above fired BEFORE this MarkRun, so without this the run state would only reach the UI on the
	// first progress block. The state-coded tail cursor carries the state change with no new block.
	d.broadcastSessions(sk)

	// This is the exact pre-execution audit boundary: every klax check and the
	// durable run fence have succeeded, the final prompt and launch options are
	// known, and no backend process has been started yet.
	var runStarted time.Time
	var auditTurn *turnaudit.Turn
	if d.auditEnabled() || msg.completion != nil {
		snapshotAt := time.Now()
		turn, auditErr := newAuditTurn(msg, sr.store, sess, prompt, backend.Name(), snapshotAt)
		if auditErr != nil {
			log.Printf("audit turn.start snapshot (%s/%s): %v", sk, sess.KlaxID, auditErr)
			if mErr := sr.store.MarkHookError(msg.turnSeq, "audit.turn.start", turnErrAuditStartFailed); mErr != nil && !errors.Is(mErr, sessfiles.ErrRemoved) {
				log.Printf("durable audit.turn.start error (%s/%s): %v", sk, sess.KlaxID, mErr)
			}
			d.broadcastSessions(sk)
			msg.completion.fail(turnErrAuditStartFailed)
			del.Final(runner.RunResult{Error: errors.New(turnErrAuditStartFailed)})
			return
		}
		runStarted = time.Now()
		turn.StartAt = turnaudit.Time(runStarted)
		auditTurn = &turn
		startEvent := startAuditEvent(turn)
		if auditErr := d.invokeAudit(startEvent); auditErr != nil {
			if mErr := sr.store.MarkHookError(msg.turnSeq, "audit.turn.start", turnErrAuditStartFailed); mErr != nil && !errors.Is(mErr, sessfiles.ErrRemoved) {
				log.Printf("durable audit.turn.start error (%s/%s): %v", sk, sess.KlaxID, mErr)
			}
			d.broadcastSessions(sk)
			msg.completion.fail(turnErrAuditStartFailed)
			del.Final(runner.RunResult{Error: errors.New(turnErrAuditStartFailed)})
			return
		}
		msg.completion.publish(false, boundaryReply{event: &startEvent})
	} else {
		runStarted = time.Now()
	}
	backendStarted := time.Now()

	// Live UI content comes from the backend's transcript FILE, which klax does not own the
	// write timing of. Two consequences we cover here: (a) a brand-new session has no transcript
	// address (sess.ID) until the run ends, so its first turn could not be rendered mid-run —
	// OnSessionID persists the id the moment the backend announces it, making the transcript
	// addressable at once; (b) a stdout progress event can precede the matching transcript append,
	// so a poke tied only to stdout can rebuild too early and miss the block until the next event —
	// watchRunTranscript pokes on the file's own mtime/size change. Both stop when the run returns.
	watchStop := make(chan struct{})
	defer close(watchStop)
	idKnown := make(chan string, 1)
	var sessionFenceErr error
	onSessionID := func(id string) {
		if id == "" {
			return
		}
		if sess.BackendID == "" {
			if err := sr.store.MarkRunSession(msg.turnSeq, backend.Name(), id, 0); err != nil {
				log.Printf("durable MarkRunSession (%s/%s): %v", sk, sess.KlaxID, err)
				sessionFenceErr = err
				cancel()
				return
			}
		}
		d.store.UpdateSession(sk, sess.KlaxID, func(cur *session.Session) {
			if cur.BackendID == "" {
				cur.BackendID = id
			}
		})
		d.saveStore()
		select {
		case idKnown <- id:
		default:
		}
		d.uiPoke(uiUserForKey(sk)) // transcript now addressable → let the live channel pick up first-turn content
		d.reconcileBindings(sk, sess.KlaxID, backend.Name(), id)
	}
	go d.watchRunTranscript(watchStop, idKnown, backend.Name(), sk, sess.KlaxID, sess.BackendID)

	result := sr.runner.Run(ctx, backend, runner.RunOptions{
		Prompt:                    prompt,
		KlaxID:                    sess.KlaxID,
		SessionID:                 sess.BackendID,
		CWD:                       sess.CWD,
		Model:                     sess.ModelRequested,
		Effort:                    sess.Think,
		ContextWindowHint:         sess.ContextWindow,
		ClaudeTTY:                 sess.TTY,
		SuppressNarrationProgress: !verbose,
		OnSessionID:               onSessionID,
	}, del.Progress)
	backendFinished := time.Now()
	if sessionFenceErr != nil {
		result.Error = errors.New(turnErrRunStartFailed)
	}
	effBindID := result.SessionID
	if effBindID == "" {
		effBindID = sess.BackendID
	}
	var auditSession *history.AuditSession
	if auditTurn != nil && effBindID != "" {
		var snapshotErr error
		auditSession, snapshotErr = history.ReadAuditSession(backend.Name(), effBindID)
		if snapshotErr != nil {
			log.Printf("audit transcript snapshot (%s/%s): %v", sk, sess.KlaxID, snapshotErr)
		} else {
			d.reconcileBindingsSnapshot(sk, sess.KlaxID, backend.Name(), effBindID, auditSession.Items, auditSession.ToEvent)
		}
	}
	if auditSession == nil {
		d.reconcileBindings(sk, sess.KlaxID, backend.Name(), effBindID)
	}

	// The context snapshot comes from the SAME source the timeline draws — the transcript's
	// last assistant usage (history.LatestContext) — so the number is identical on the strip,
	// the settings modal and the messenger, never a second parallel count off the stream. The
	// stream's window is kept only as the window (Claude's transcript carries none) and fallback.
	var ctxUsed, ctxWindow int
	var trace *turnaudit.Trace
	effID := result.SessionID
	if effID == "" {
		effID = sess.BackendID
	}
	var traceCtxUsed, traceCtxWindow int
	if auditTurn != nil && effID != "" && auditSession != nil {
		traceCtxUsed, traceCtxWindow = auditSession.ContextUsed, auditSession.ContextWindow
		var traceErr error
		trace, traceErr = auditTrace(sr.store, msg.turnSeq, backend.Name(), effID, auditSession)
		if traceErr != nil {
			log.Printf("audit trace (%s/%s): %v", sk, sess.KlaxID, traceErr)
		}
	}
	if result.Error == nil {
		ctxUsed, ctxWindow = traceCtxUsed, traceCtxWindow
		if auditSession == nil {
			ctxUsed, ctxWindow = history.LatestContext(backend.Name(), effID)
		}
		if ctxWindow == 0 {
			ctxWindow = result.Usage.ContextWindow
		}
	}

	// Record the turn's terminal state in the durable queue so a future replay skips
	// it; the record keeps the context window this turn ran with (for a failed run, the one it
	// was started with). A failed append is logged, not fatal: ErrRemoved means a concurrent
	// close deleted the session (record is moot); any other error means replay re-classifies.
	var termErr error
	if result.Error != nil {
		termErr = sr.store.MarkErr(msg.turnSeq, turnErrorReason(result.Error), sess.ContextWindow)
	} else {
		termErr = sr.store.MarkDone(msg.turnSeq, ctxWindow)
	}
	if termErr != nil && !errors.Is(termErr, sessfiles.ErrRemoved) {
		log.Printf("durable terminal mark (%s/%s): %v", sk, sess.KlaxID, termErr)
	}

	// Persist changes onto the same session record that started the run.
	d.store.UpdateSession(sk, sess.KlaxID, func(current *session.Session) {
		current.Messages++
		current.LastUsed = time.Now().Unix()
		if result.SessionID != "" {
			current.BackendID = result.SessionID
		}
		// Only update model/usage from successful runs.
		// On kill/error, system event may report a wrong default model.
		if result.Error == nil {
			current.ModelUsed = result.Usage.Model
			if ctxWindow > 0 {
				current.ContextWindow = ctxWindow
			}
			if ctxUsed > 0 {
				current.ContextUsed = ctxUsed
			}
		}
	})
	if result.RateLimit != nil {
		d.saveRateLimit(backend.Name(), result.RateLimit)
	}
	resultSaveErr := d.store.Save()
	if resultSaveErr != nil {
		log.Printf("save sessions: %v", resultSaveErr)
	}

	// Audit the completed computation synchronously before final delivery. The
	// hook sees the answer klax is about to release, not transport-specific
	// chunks or a later reconstruction from the transcript.
	runFinished := time.Now()
	if auditTurn != nil && result.SessionID != "" {
		if auditTurn.Execution.BackendID == "" {
			auditTurn.Execution.BackendID = result.SessionID
		} else if auditTurn.Execution.BackendID != result.SessionID {
			log.Printf("audit backend session changed (%s/%s): %s -> %s", sk, sess.KlaxID, auditTurn.Execution.BackendID, result.SessionID)
			trace = nil
		}
	}
	if auditTurn != nil {
		event := finishAuditEvent(*auditTurn, result, trace, ctxUsed, ctxWindow, runStarted, backendStarted, backendFinished, runFinished)
		var warnings []apiWarning
		if auditErr := d.invokeAudit(event); auditErr != nil {
			warnings = []apiWarning{{Code: turnWarnAuditFinishFailed, Message: turnWarnAuditFinishText}}
			if mErr := sr.store.MarkHookError(msg.turnSeq, "audit.turn.finish", turnWarnAuditFinishFailed); mErr != nil && !errors.Is(mErr, sessfiles.ErrRemoved) {
				log.Printf("durable audit.turn.finish error (%s/%s): %v", sk, sess.KlaxID, mErr)
			}
			d.broadcastSessions(sk)
			del.Warning(turnWarnAuditFinishText)
		}
		if termErr != nil || resultSaveErr != nil {
			msg.completion.fail("result-save-failed")
		} else {
			msg.completion.publish(true, boundaryReply{event: &event, warnings: warnings})
		}
	}

	del.Final(result)
}

// buildTurnPrompt materializes the message's durable files into a clean per-turn
// run-view (a /tmp dir holding the ORIGINAL names, never the internal store paths),
// folds those paths into the prompt. Correlation metadata never enters the prompt.
// Returns the prompt and the
// run-view dir (empty when there are no files); the caller owns removing tmpDir.
func (d *daemon) buildTurnPrompt(sr *sessionRunner, msg queuedMsg) (prompt, tmpDir string, err error) {
	prompt = msg.text
	if len(msg.files) > 0 {
		tmpDir, err = os.MkdirTemp("", "klax-attach-*")
		if err != nil {
			return prompt, "", fmt.Errorf("create run-view dir: %w", err)
		}
		paths, mErr := sr.store.Materialize(msg.files, tmpDir)
		if mErr != nil {
			return prompt, tmpDir, fmt.Errorf("materialize attachments: %w", mErr)
		}
		// Never run a turn missing files the user sent (contract §3): a short
		// materialization is a corrupt-message error, not a silent text-only run.
		if len(paths) != len(msg.files) {
			return prompt, tmpDir, fmt.Errorf("materialized %d of %d attachment(s)", len(paths), len(msg.files))
		}
		fileList := strings.Join(paths, "\n")
		if prompt == "" {
			prompt = fmt.Sprintf("Пользователь отправил файлы. Прочитай и проанализируй их:\n%s", fileList)
		} else {
			prompt = fmt.Sprintf("%s\n\nПрикреплённые файлы:\n%s", prompt, fileList)
		}
	}
	return prompt, tmpDir, nil
}
