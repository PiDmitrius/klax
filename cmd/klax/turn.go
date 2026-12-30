package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/PiDmitrius/klax/internal/history"
	"github.com/PiDmitrius/klax/internal/promptcanon"
	"github.com/PiDmitrius/klax/internal/runner"
	"github.com/PiDmitrius/klax/internal/sessfiles"
	"github.com/PiDmitrius/klax/internal/session"
	"github.com/PiDmitrius/klax/internal/turnaudit"
)

// turnRun is one message on its way through the backend.
type turnRun struct {
	d       *daemon
	msg     queuedMsg
	sr      *sessionRunner
	sess    *session.Session // as the run starts with it
	backend runner.Backend
	prompt  string
	del     Delivery
	verbose bool
	audit   *turnaudit.Turn // nil when nobody follows the turn's boundaries

	started, backendStarted, backendFinished time.Time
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
	// streams raw events. The session is persisted here (not in the delivery) so
	// business logic is not duplicated across delivery backends.
	t := &turnRun{d: d, msg: msg, sr: sr, sess: sess, verbose: d.chatVerboseEnabled(msg.chatID)}
	t.del = d.deliveryFor(ctx, msg, t.verbose)
	defer t.del.Close()

	prompt, tmpDir, err := d.buildTurnPrompt(sr, msg)
	if tmpDir != "" {
		defer os.RemoveAll(tmpDir)
	}
	if err != nil {
		log.Printf("buildTurnPrompt (%s/%s): %v", sk, sess.KlaxID, err)
		t.fail(turnErrAttachmentsMissing)
		return
	}
	t.prompt = promptcanon.Canonical(prompt)
	if err := t.prepare(); err != nil {
		log.Printf("start run (%s/%s): %v", sk, sess.KlaxID, err)
		t.fail(turnErrRunStartFailed)
		return
	}
	if !t.passStartGate() {
		return
	}
	result := t.execute(ctx, cancel)
	t.settle(result)
	t.del.Final(result)
}

// saved logs a failed append to the turn's record. A session closed meanwhile has none.
func (t *turnRun) saved(what string, err error) {
	if err != nil && !errors.Is(err, sessfiles.ErrRemoved) {
		log.Printf("durable %s (%s/%s): %v", what, t.msg.sessKey, t.msg.klaxID, err)
	}
}

// fail ends a turn the backend was not started for.
func (t *turnRun) fail(code string) {
	t.saved("MarkErr", t.sr.store.MarkErr(t.msg.turnSeq, code, 0))
	t.msg.completion.fail(code)
	t.del.Final(runner.RunResult{Error: errors.New(code)})
}

// prepare pins the backend and records durably that the turn runs. The record is a hard pre-run
// fence: if it fails we must NOT run the backend, or a crash would replay the (still enq) turn and
// duplicate work.
func (t *turnRun) prepare() error {
	sk, id := t.msg.sessKey, t.msg.klaxID
	t.backend = t.d.backendFor(sk, t.sess)
	name := t.backend.Name()
	if t.sess.Backend == "" {
		pinned, err := t.d.store.UpdateSessionPersisted(sk, id, func(cur *session.Session, _ *session.ScopeDefaults) error {
			cur.Backend = name
			return nil
		})
		if err != nil {
			return fmt.Errorf("save session backend: %w", err)
		}
		t.sess = pinned
	}
	var fromEvent int64
	if t.sess.BackendID != "" {
		_, cursor, err := history.Snapshot(name, t.sess.BackendID)
		if err != nil {
			return fmt.Errorf("transcript cursor: %w", err)
		}
		fromEvent = cursor
	}
	if err := t.sr.store.MarkRunMeta(t.msg.turnSeq, name, t.sess.BackendID, promptcanon.Digest(t.prompt), fromEvent); err != nil {
		return fmt.Errorf("durable MarkRun: %w", err)
	}
	if t.sess.BackendID != "" {
		// This durable cursor closes the preceding run's interval; reconcile it
		// before the backend can append this turn's record.
		t.d.reconcileBindings(sk, id, name, t.sess.BackendID)
	}
	// enq→run is now durable — poke so the tab flips "queued"→"processing" immediately. The turn
	// has no answer block yet (the backend may "think" for seconds), and the delivery-creation poke
	// fired BEFORE this record, so without this the run state would only reach the UI on the
	// first progress block. The state-coded tail cursor carries the state change with no new block.
	t.d.broadcastSessions(sk)
	return nil
}

// passStartGate reports the exact pre-execution audit boundary: every klax check and the
// durable run fence have succeeded, the final prompt and launch options are
// known, and no backend process has been started yet. A refused gate ends the turn.
func (t *turnRun) passStartGate() bool {
	t.started = time.Now()
	if !t.d.auditEnabled() && t.msg.completion == nil {
		return true
	}
	turn, err := newAuditTurn(t.msg, t.sr.store, t.sess, t.prompt, t.backend.Name(), t.started)
	if err != nil {
		log.Printf("audit turn.start snapshot (%s/%s): %v", t.msg.sessKey, t.msg.klaxID, err)
	} else {
		t.started = time.Now() // the snapshot of attachments is not the hook's time
		turn.StartAt = turnaudit.Time(t.started)
		event := startAuditEvent(turn)
		if err = t.d.invokeAudit(event); err == nil {
			t.audit = &turn
			t.msg.completion.publish(false, boundaryReply{event: &event})
			return true
		}
	}
	t.saved("audit.turn.start error", t.sr.store.MarkHookError(t.msg.turnSeq, "audit.turn.start", turnErrAuditStartFailed))
	t.d.broadcastSessions(t.msg.sessKey)
	t.msg.completion.fail(turnErrAuditStartFailed)
	t.del.Final(runner.RunResult{Error: errors.New(turnErrAuditStartFailed)})
	return false
}

// execute runs the backend.
//
// Live UI content comes from the backend's transcript FILE, which klax does not own the
// write timing of. Two consequences are covered here: (a) a brand-new session has no transcript
// address until the backend announces it — learned persists the id at that moment, so the first turn
// is rendered mid-run; (b) a stdout progress event can precede the matching transcript append,
// so a poke tied only to stdout can rebuild too early and miss the block until the next event —
// watchRunTranscript pokes on the file's own mtime/size change. Both stop when the run returns.
func (t *turnRun) execute(ctx context.Context, cancel context.CancelFunc) runner.RunResult {
	sk, id, name := t.msg.sessKey, t.msg.klaxID, t.backend.Name()
	watchStop := make(chan struct{})
	defer close(watchStop)
	idKnown := make(chan string, 1)
	var fenceErr error
	learned := func(backendID string) {
		if backendID == "" {
			return
		}
		if t.sess.BackendID == "" {
			if err := t.sr.store.MarkRunSession(t.msg.turnSeq, name, backendID, 0); err != nil {
				log.Printf("durable MarkRunSession (%s/%s): %v", sk, id, err)
				fenceErr = err
				cancel()
				return
			}
		}
		t.d.store.UpdateSession(sk, id, func(cur *session.Session) {
			if cur.BackendID == "" {
				cur.BackendID = backendID
			}
		})
		if err := t.d.store.Save(); err != nil {
			log.Printf("save backend session id (%s/%s): %v", sk, id, err)
		}
		select {
		case idKnown <- backendID:
		default:
		}
		t.d.uiPoke(uiUserForKey(sk)) // transcript now addressable → let the live channel pick up first-turn content
		t.d.reconcileBindings(sk, id, name, backendID)
	}
	go t.d.watchRunTranscript(watchStop, idKnown, name, sk, id, t.sess.BackendID)

	t.backendStarted = time.Now()
	result := t.sr.runner.Run(ctx, t.backend, runner.RunOptions{
		Prompt:                    t.prompt,
		KlaxID:                    id,
		SessionID:                 t.sess.BackendID,
		CWD:                       t.sess.CWD,
		Model:                     t.sess.ModelRequested,
		Effort:                    t.sess.Think,
		ContextWindowHint:         t.sess.ContextWindow,
		SuppressNarrationProgress: !t.verbose,
		OnSessionID:               learned,
	}, t.del.Progress)
	t.backendFinished = time.Now()
	if fenceErr != nil {
		result.Error = errors.New(turnErrRunStartFailed)
	}
	return result
}

// settle records what the run came to — in the turn's durable record, in the session, in the audit —
// before the answer is released.
func (t *turnRun) settle(result runner.RunResult) {
	sk, id, name := t.msg.sessKey, t.msg.klaxID, t.backend.Name()
	backendID := cmp.Or(result.SessionID, t.sess.BackendID)
	var transcript *history.AuditSession
	var trace *turnaudit.Trace
	if t.audit != nil && backendID != "" {
		var err error
		if transcript, err = history.ReadAuditSession(name, backendID); err != nil {
			log.Printf("audit transcript snapshot (%s/%s): %v", sk, id, err)
			transcript = nil
		}
	}
	if transcript == nil {
		t.d.reconcileBindings(sk, id, name, backendID)
	} else {
		t.d.reconcileBindingsSnapshot(sk, id, name, backendID, transcript.Items, transcript.ToEvent)
		var err error
		if trace, err = auditTrace(t.sr.store, t.msg.turnSeq, name, backendID, transcript); err != nil {
			log.Printf("audit trace (%s/%s): %v", sk, id, err)
		}
	}

	// The context snapshot comes from the SAME source the timeline draws — the transcript's
	// last assistant usage — so the number is identical on the strip, the settings modal and the
	// messenger, never a second parallel count off the stream. The stream's window is kept only as
	// the window (Claude's transcript carries none) and fallback.
	var ctxUsed, ctxWindow int
	if result.Error == nil {
		if transcript != nil {
			ctxUsed, ctxWindow = transcript.ContextUsed, transcript.ContextWindow
		} else {
			ctxUsed, ctxWindow = history.LatestContext(name, backendID)
		}
		ctxWindow = cmp.Or(ctxWindow, result.Usage.ContextWindow)
	}

	// The turn's terminal record lets a future replay skip it; it keeps the context window this turn
	// ran with (for a failed run, the one it was started with). A failed append is logged, not fatal:
	// replay re-classifies the turn.
	var recordErr error
	if result.Error != nil {
		recordErr = t.sr.store.MarkErr(t.msg.turnSeq, turnErrorReason(result.Error), t.sess.ContextWindow)
	} else {
		recordErr = t.sr.store.MarkDone(t.msg.turnSeq, ctxWindow)
	}
	t.saved("terminal mark", recordErr)

	// Persist changes onto the same session record that started the run.
	t.d.store.UpdateSession(sk, id, func(current *session.Session) {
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
		t.d.saveRateLimit(name, result.RateLimit)
	}
	saveErr := t.d.store.Save()
	if saveErr != nil {
		log.Printf("save sessions: %v", saveErr)
	}

	if t.audit == nil {
		return
	}
	if result.SessionID != "" && t.audit.Execution.BackendID != result.SessionID {
		if t.audit.Execution.BackendID != "" {
			log.Printf("audit backend session changed (%s/%s): %s -> %s", sk, id, t.audit.Execution.BackendID, result.SessionID)
			trace = nil
		} else {
			t.audit.Execution.BackendID = result.SessionID
		}
	}
	// The hook sees the answer klax is about to release, not transport-specific
	// chunks or a later reconstruction from the transcript.
	event := finishAuditEvent(*t.audit, result, trace, ctxUsed, ctxWindow, t.started, t.backendStarted, t.backendFinished, time.Now())
	var warnings []apiWarning
	if t.d.invokeAudit(event) != nil {
		warnings = []apiWarning{{Code: turnWarnAuditFinishFailed, Message: turnWarnAuditFinishText}}
		t.saved("audit.turn.finish error", t.sr.store.MarkHookError(t.msg.turnSeq, "audit.turn.finish", turnWarnAuditFinishFailed))
		t.d.broadcastSessions(sk)
		t.del.Warning(turnWarnAuditFinishText)
	}
	if recordErr != nil || saveErr != nil {
		t.msg.completion.fail("result-save-failed")
	} else {
		t.msg.completion.publish(true, boundaryReply{event: &event, warnings: warnings})
	}
}

// buildTurnPrompt materializes the message's durable files into a clean per-turn
// run-view (a /tmp dir holding the ORIGINAL names, never the internal store paths) and
// folds those paths into the prompt. Correlation metadata never enters the prompt.
// tmpDir is that run-view (empty when there are no files); the caller owns removing it.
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
