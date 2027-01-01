package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PiDmitrius/klax/internal/runner"
	"github.com/PiDmitrius/klax/internal/sessfiles"
)

func TestFormatRunFailureUsesAbortMarkerOnCancel(t *testing.T) {
	chunks := formatRunFailureChunks([]runner.ProgressEvent{
		{Kind: runner.ProgressKindTool, Text: "🔧 build"},
	}, "", context.Canceled)
	got := strings.Join(chunks, "\n\n")

	want := "`🔧 build`\n\n❌ Прервано."
	if got != want {
		t.Fatalf("unexpected cancel text:\nwant: %q\ngot:  %q", want, got)
	}
}

func TestFormatRunFailureIsTerminal(t *testing.T) {
	chunks := formatRunFailureChunks([]runner.ProgressEvent{
		{Kind: runner.ProgressKindTool, Text: "⚙️ Exec: `true`"},
		{Kind: runner.ProgressKindTool, Text: "❓ error"},
	}, "", errors.New("codex exited"))
	got := strings.Join(chunks, "\n\n")

	want := "`⚙️ Exec: 'true'`\n`❓ error`\n\n❌ Агент остановился, не закончив ответ: codex exited"
	if got != want {
		t.Fatalf("unexpected failure text:\nwant: %q\ngot:  %q", want, got)
	}
	if strings.Contains(got, "...") {
		t.Fatalf("terminal failure retains a working marker: %q", got)
	}
}

// A messenger says the reason in the words of the page. Only what comes from outside klax follows it.
func TestFormatRunFailureSpeaksLikeThePage(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
		detail string
	}{
		{errors.New(turnErrAttachmentsMissing), turnErrAttachmentsMissing, ""},
		{errors.New(turnErrRunStartFailed), turnErrRunStartFailed, ""},
		{errTranscriptMissing, turnErrTranscriptMissing, ""},
		{errors.New(turnErrInterrupted), turnErrInterrupted, ""},
		{errors.New(turnErrAuditStartFailed), turnErrAuditStartFailed, ""},
		{fmt.Errorf("claude: %w", context.Canceled), turnErrAborted, ""},
		{fmt.Errorf("claude %w. Install: it", runner.ErrNotInstalled), turnErrBackendMissing, "claude not found. Install: it"},
		{fmt.Errorf("/gone: %w", runner.ErrNoWorkDir), turnErrCWDMissing, "/gone: no such directory"},
		{errors.New("claude exited: signal: killed"), turnErrBackendFailed, "claude exited: signal: killed"},
	} {
		if got := turnErrorReason(tc.err); got != tc.reason {
			t.Errorf("reason of %q = %q, want %q", tc.err, got, tc.reason)
		}
		want := "❌ " + errBlock(tc.reason).Text + "."
		if tc.detail != "" {
			want = "❌ " + errBlock(tc.reason).Text + ": " + tc.detail
		}
		if got := strings.Join(formatRunFailureChunks(nil, "", tc.err), "|"); got != want {
			t.Errorf("messenger text = %q, want %q", got, want)
		}
	}
}

func TestFormatRunFailureEscapesErrorTextForMarkup(t *testing.T) {
	err := errors.New("model <x> is at capacity & overloaded")
	for _, format := range []string{"html", "rich"} {
		got := strings.Join(formatRunFailureChunks(nil, format, err), "\n\n")
		if strings.Contains(got, "<x>") || strings.Contains(got, " & ") {
			t.Fatalf("%s failure text keeps raw markup: %q", format, got)
		}
		if !strings.Contains(got, "&lt;x&gt;") || !strings.Contains(got, "&amp;") {
			t.Fatalf("%s failure text is not escaped: %q", format, got)
		}
	}
}

func TestFormatRunFailureReplacesWholeProgressChain(t *testing.T) {
	logItems := []runner.ProgressEvent{
		{Kind: runner.ProgressKindTool, Text: "⚙️ Exec: `first`"},
		{Kind: runner.ProgressKindNarration, Text: strings.Repeat("narration ", 350)},
		{Kind: runner.ProgressKindTool, Text: "⚙️ Exec: `second`"},
		{Kind: runner.ProgressKindTool, Text: "⚙️ Exec: `third`"},
	}
	progress := withProgressEllipsis(formatLogChunks(logItems, "", "", maxMessageLen), "", maxMessageLen)
	final := formatRunFailureChunks(logItems, "", errors.New("terminal"))
	if len(final) < len(progress) {
		t.Fatalf("final chain has %d chunks, progress chain has %d; stale working messages would survive", len(final), len(progress))
	}
	if strings.HasSuffix(final[len(final)-1], "...") {
		t.Fatalf("terminal chain retains working marker: %q", final[len(final)-1])
	}
}

func TestFormatLogChunksKeepsToolEntriesAtomic(t *testing.T) {
	chunks := formatLogChunks([]runner.ProgressEvent{
		{Kind: runner.ProgressKindTool, Text: "🔧 " + strings.Repeat("a", 20)},
		{Kind: runner.ProgressKindTool, Text: "🔧 " + strings.Repeat("b", 20)},
	}, "...", "", 32)

	if len(chunks) != 2 {
		t.Fatalf("expected one chunk per tool entry, got %d: %#v", len(chunks), chunks)
	}
	if strings.Contains(chunks[0], "b") || strings.Contains(chunks[1], "a") {
		t.Fatalf("tool entries were mixed across chunks: %#v", chunks)
	}
	if !strings.HasSuffix(chunks[1], "...") {
		t.Fatalf("expected tail on final chunk, got %#v", chunks)
	}
}

func TestFormatLogChunksKeepsHTMLToolEntriesAtomic(t *testing.T) {
	chunks := formatLogChunks([]runner.ProgressEvent{
		{Kind: runner.ProgressKindTool, Text: "🔧 " + strings.Repeat("a", 20)},
		{Kind: runner.ProgressKindTool, Text: "🔧 " + strings.Repeat("b", 20)},
	}, "...", "html", 46)

	if len(chunks) != 2 {
		t.Fatalf("expected one chunk per tool entry, got %d: %#v", len(chunks), chunks)
	}
	for i, chunk := range chunks {
		if err := validateHTMLNesting(chunk); err != nil {
			t.Fatalf("chunk %d invalid html nesting: %v\n%s", i, err, chunk)
		}
	}
	if strings.Contains(chunks[0], "b") || strings.Contains(chunks[1], "a") {
		t.Fatalf("tool entries were mixed across chunks: %#v", chunks)
	}
	if !strings.HasSuffix(chunks[1], "...") {
		t.Fatalf("expected tail on final chunk, got %#v", chunks)
	}
}

func TestFormatLogChunksSplitsOversizedHTMLSegmentSafely(t *testing.T) {
	text := "🔧 " + strings.Repeat("tool ", 30)
	chunks := formatLogChunks([]runner.ProgressEvent{
		{Kind: runner.ProgressKindTool, Text: text},
	}, "", "html", 64)

	if len(chunks) < 2 {
		t.Fatalf("expected oversized tool entry to split, got %#v", chunks)
	}
	var rebuilt strings.Builder
	for i, chunk := range chunks {
		if len(chunk) > 64 {
			t.Fatalf("chunk %d too large: %d", i, len(chunk))
		}
		if err := validateHTMLNesting(chunk); err != nil {
			t.Fatalf("chunk %d invalid html nesting: %v\n%s", i, err, chunk)
		}
		rebuilt.WriteString(stripHTML(chunk))
	}
	if rebuilt.String() != text {
		t.Fatalf("visible text mismatch after oversized split")
	}
}

func TestFormatLogChunksSplitsOversizedHTMLNarrationSafely(t *testing.T) {
	text := strings.Repeat("**важно** проверить список\n\n", 8)
	chunks := formatLogChunks([]runner.ProgressEvent{
		{Kind: runner.ProgressKindNarration, Text: text},
	}, "", "html", 72)

	if len(chunks) < 2 {
		t.Fatalf("expected oversized narration to split, got %#v", chunks)
	}
	for i, chunk := range chunks {
		if len(chunk) > 72 {
			t.Fatalf("chunk %d too large: %d", i, len(chunk))
		}
		if err := validateHTMLNesting(chunk); err != nil {
			t.Fatalf("chunk %d invalid html nesting: %v\n%s", i, err, chunk)
		}
	}
}

func TestWithProgressEllipsisAppendsWhenItFits(t *testing.T) {
	chunks := withProgressEllipsis([]string{"progress"}, "", maxMessageLen)
	if len(chunks) != 1 {
		t.Fatalf("expected one chunk, got %#v", chunks)
	}
	if chunks[0] != "progress\n\n..." {
		t.Fatalf("unexpected chunk: %q", chunks[0])
	}
}

func TestWithProgressEllipsisAppendsToFullChunk(t *testing.T) {
	chunks := withProgressEllipsis([]string{strings.Repeat("x", 30)}, "", maxMessageLen)
	if len(chunks) != 1 {
		t.Fatalf("expected ellipsis on existing chunk, got %#v", chunks)
	}
	if !strings.HasSuffix(chunks[0], "\n\n...") {
		t.Fatalf("expected ellipsis on existing chunk, got %#v", chunks)
	}
}

func TestProgressLogChunksAlwaysEndWithEllipsis(t *testing.T) {
	chunks := withProgressEllipsis(formatLogChunks([]runner.ProgressEvent{
		{Kind: runner.ProgressKindTool, Text: "🔧 " + strings.Repeat("a", 20)},
		{Kind: runner.ProgressKindTool, Text: "🔧 " + strings.Repeat("b", 20)},
	}, "", "html", 46), "", maxMessageLen)
	if len(chunks) != 2 {
		t.Fatalf("expected split progress chunks, got %#v", chunks)
	}
	if !strings.HasSuffix(chunks[len(chunks)-1], "\n\n...") {
		t.Fatalf("expected progress ellipsis on final chunk, got %#v", chunks)
	}
}

func TestSyncFinalMessageChainChunksUsesFreshDeliveryContext(t *testing.T) {
	tp := &fakeTransport{}
	d := newTestDeliveryDaemon(tp)
	chain := newMessageChain("progress-1")
	chain.msgs["progress-1"] = "...\x00html"

	runCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.syncMessageChainChunks(runCtx, "tg:1", "user-msg", chain, []string{"❌ Прервано."}, "html"); err == nil {
		t.Fatal("expected syncMessageChainChunks to fail with canceled run context")
	}

	if _, err := d.syncFinalMessageChainChunks("tg:1", "user-msg", chain, []string{"❌ Прервано."}, "html"); err != nil {
		t.Fatalf("syncFinalMessageChainChunks failed: %v", err)
	}
	if tp.editCalls != 1 {
		t.Fatalf("expected one final edit, got %d", tp.editCalls)
	}
	if tp.lastEdit.text != "❌ Прервано." {
		t.Fatalf("unexpected final edit text: %q", tp.lastEdit.text)
	}
}

func sentNotice(id, text string, activity uint64) *queueNotice {
	n := newQueueNotice()
	n.id, n.text, n.activity = id, text, activity
	return n
}

func TestAbortQueuedMessagesMarksAllQueueProgressAsAborted(t *testing.T) {
	tp := &fakeTransport{}
	d := newTestDeliveryDaemon(tp)

	d.abortQueuedMessages([]queuedMsg{
		{chatID: "tg:1", msgID: "user-1", notice: sentNotice("q1", "", 0)},
		{chatID: "tg:1", msgID: "user-2", notice: sentNotice("q2", "", 0)},
		{chatID: "tg:1", notice: newQueueNotice()}, // could not be sent
		{chatID: "tg:1"},
	})

	if tp.editCalls != 2 {
		t.Fatalf("expected 2 queued progress edits, got %d", tp.editCalls)
	}
	wantReply := map[string]string{"q1": "user-1", "q2": "user-2"}
	for i, call := range tp.editLog {
		if call.text != "❌ Прервано." {
			t.Fatalf("edit %d text = %q, want %q", i, call.text, "❌ Прервано.")
		}
		want, ok := wantReply[call.message]
		if !ok {
			t.Fatalf("unexpected message id in edit %d: %q", i, call.message)
		}
		// The placeholder was created as a reply to its own message — the
		// abort edit must resend that same replyTo (ym drops it otherwise).
		if call.replyTo != want {
			t.Fatalf("edit %d (message %q) replyTo = %q, want %q", i, call.message, call.replyTo, want)
		}
	}
}

func TestSyncQueueNoticesShowsPlaces(t *testing.T) {
	tp := &fakeTransport{sendIDs: []string{"q3"}}
	d := newTestDeliveryDaemon(tp)
	left := queuedMsg{turnSeq: 1, chatID: "tg:1", msgID: "user-1", notice: sentNotice("q1", "⏳ В очереди: 1", 0)}
	sr := &sessionRunner{queue: []queuedMsg{
		{turnSeq: 2, chatID: "tg:1", msgID: "user-2", notice: sentNotice("q2", "⏳ В очереди: 2", 0)},
		{turnSeq: 3, chatID: "ui:alice"}, // the web UI needs no notice
		{turnSeq: 4, chatID: "tg:1", msgID: "user-4", notice: newQueueNotice()},
	}}

	d.syncQueueNotice(sr, left)
	for range 2 { // a place that has not changed is not sent again
		d.syncQueueNotices(sr)
	}

	// The notice is a reply to its own message — its edit must resend that same replyTo.
	if want := []fakeEditCall{{chatID: "1", message: "q2", text: "⏳ В очереди: 1", replyTo: "user-2"}}; !slices.Equal(tp.editLog, want) {
		t.Fatalf("edits = %+v, want %+v", tp.editLog, want)
	}
	if want := []fakeSendCall{{chatID: "1", text: "⏳ В очереди: 3", replyTo: "user-4"}}; !slices.Equal(tp.sendLog, want) {
		t.Fatalf("sent = %+v, want %+v", tp.sendLog, want)
	}
	if id, activity := sr.queue[2].notice.take(); id != "q3" || activity != d.chatActivity("tg:1") {
		t.Fatalf("notice = %q at activity %d", id, activity)
	}
}

// stuckTransport is a messenger whose first send gets an answer only when released.
type stuckTransport struct {
	mu       sync.Mutex
	log      []string
	enter    func()
	entered  chan struct{}
	released chan struct{}
	release  func()
}

func newStuckTransport(t *testing.T) *stuckTransport {
	s := &stuckTransport{entered: make(chan struct{}), released: make(chan struct{})}
	s.enter = sync.OnceFunc(func() { close(s.entered) })
	s.release = sync.OnceFunc(func() { close(s.released) })
	t.Cleanup(s.release)
	return s
}

func (s *stuckTransport) record(op string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = append(s.log, op)
}

func (s *stuckTransport) SendMessage(_, text, _, _ string) error {
	s.record("send " + text)
	return nil
}

func (s *stuckTransport) SendMessageReturnID(_, text, _, _ string) (string, error) {
	s.record("send " + text)
	s.enter()
	<-s.released
	return "notice", nil
}

func (s *stuckTransport) EditMessage(_, id, text, _, _ string) error {
	s.record("edit " + id + " " + text)
	return nil
}

// ops waits until the messenger has been told want and returns everything it was told.
func (s *stuckTransport) ops(t *testing.T, want string) []string {
	t.Helper()
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		s.mu.Lock()
		log := slices.Clone(s.log)
		s.mu.Unlock()
		if slices.Contains(log, want) {
			return log
		}
		if time.Now().After(until) {
			t.Fatalf("messenger was not told %q: %q", want, log)
		}
	}
}

// soon runs what must not wait for a messenger.
func soon(t *testing.T, run func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		run()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("it waits for the messenger")
	}
}

// newStuckQueue has one message from the web UI running and one from a messenger waiting behind it
// while that messenger does not answer the notice.
func newStuckQueue(t *testing.T) (*apiFixture, *stuckTransport) {
	t.Helper()
	f := newAPIFixture(t, "", "", "block")
	d := f.d
	d.uiHub = newUIHub()
	d.sendFails, d.sendPause, d.chatEvents = map[string]int{}, map[string]time.Time{}, map[string]uint64{}
	d.identities = map[string]string{"tg:1": "test"}
	tp := newStuckTransport(t)
	d.channels = map[string]channel{"tg": {Transport: tp}}
	if w := f.send("queued", "running"); w.Code != http.StatusNoContent {
		t.Fatalf("send: %d %s", w.Code, w.Body)
	}
	f.entered(t, "backend")
	soon(t, func() { d.handleInbound(Inbound{ChatID: "tg:1", MsgID: "7", Text: "next"}) })
	<-tp.entered
	return f, tp
}

func TestStuckMessengerDoesNotHoldSession(t *testing.T) {
	f, tp := newStuckQueue(t)
	soon(t, func() {
		f.d.uiSync("test", "user:test", roleRW, nil)
		f.d.handleInbound(Inbound{ChatID: "tg:1", MsgID: "8", Text: "/abort"})
	})
	tp.release()
	if got, want := tp.ops(t, "edit notice ❌ Прервано."), []string{"send ⏳ В очереди: 1", "send " + abortReplyText, "edit notice ❌ Прервано."}; !slices.Equal(got, want) {
		t.Fatalf("messenger was told %q, want %q", got, want)
	}
}

func TestRunTakesOverNoticeBeingSent(t *testing.T) {
	f, tp := newStuckQueue(t)
	f.release(t, "backend")
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if runs, _ := os.ReadFile(filepath.Join(f.dir, "runs")); string(runs) == "x\nx\n" {
			break
		}
		if time.Now().After(until) {
			t.Fatal("the waiting message does not run until the messenger answers")
		}
	}
	tp.release()
	if got, want := tp.ops(t, "edit notice done"), []string{"send ⏳ В очереди: 1", "edit notice ...", "edit notice done"}; !slices.Equal(got, want) {
		t.Fatalf("messenger was told %q, want %q", got, want)
	}
}

func TestAbortedRunTakesOverNoticeBeingSent(t *testing.T) {
	tp := newStuckTransport(t)
	d := newTestDeliveryDaemon(tp)
	msg := queuedMsg{turnSeq: 1, chatID: "tg:1", msgID: "7", notice: newQueueNotice()}
	go d.syncQueueNotice(&sessionRunner{queue: []queuedMsg{msg}}, msg)
	<-tp.entered

	ctx, abort := context.WithCancel(context.Background())
	del := d.newMessengerDelivery(ctx, msg, true)
	abort()
	tp.release()
	del.Final(runner.RunResult{Error: ctx.Err()})
	if got, want := tp.ops(t, "edit notice ❌ Прервано."), []string{"send ⏳ В очереди: 1", "edit notice ❌ Прервано."}; !slices.Equal(got, want) {
		t.Fatalf("messenger was told %q, want %q", got, want)
	}
}

func TestNoticesFollowTheQueue(t *testing.T) {
	tp := newStuckTransport(t)
	d := newTestDeliveryDaemon(tp)
	message := func(seq int64) queuedMsg {
		return queuedMsg{turnSeq: seq, chatID: "tg:1", notice: newQueueNotice()}
	}
	sr := &sessionRunner{queue: []queuedMsg{message(1)}}
	go d.syncQueueNotices(sr)
	<-tp.entered

	// The first message is taken to run while its notice is being sent, and another one waits.
	sr.mu.Lock()
	sr.queue = []queuedMsg{message(2)}
	sr.mu.Unlock()
	done := make(chan struct{})
	go func() {
		d.syncQueueNotices(sr)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	if got := tp.ops(t, "send ⏳ В очереди: 1"); len(got) != 1 {
		t.Fatalf("the second notice does not wait for the first one: %q", got)
	}
	tp.release()
	<-done
	if got := tp.ops(t, "send ⏳ В очереди: 1"); len(got) != 2 {
		t.Fatalf("messenger was told %q", got)
	}
}

func TestNoticeOfTakenMessageIsNotRetried(t *testing.T) {
	asked := make(chan struct{}, 1)
	tp := &fakeTransport{sendErrFn: func(fakeSendCall) error {
		asked <- struct{}{}
		return errors.New("no connection")
	}}
	d := newTestDeliveryDaemon(tp)
	msg := queuedMsg{turnSeq: 1, chatID: "tg:1", notice: newQueueNotice()}
	go d.syncQueueNotice(&sessionRunner{queue: []queuedMsg{msg}}, msg)
	<-asked

	soon(t, func() { msg.notice.take() })
	if msg.notice.id != "" || tp.sendCalls != 1 {
		t.Fatalf("notice %q after %d requests", msg.notice.id, tp.sendCalls)
	}
}

func TestCancelQueuedDropsOnlyThatMessage(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	var queue []queuedMsg
	for _, text := range []string{"first", "second", "third"} {
		seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "tg:1", Nonce: "n" + text, Text: text})
		if err != nil {
			t.Fatal(err)
		}
		queue = append(queue, queuedMsg{completion: newTurnWait(), chatID: "tg:1", msgID: text, turnSeq: seq})
	}
	sr.queue = append([]queuedMsg(nil), queue...)

	journal := filepath.Join(sessfiles.WorkDir("user:alice", klaxID), "queue.jsonl")
	if err := os.Chmod(journal, 0o400); err != nil {
		t.Fatal(err)
	}
	if found, err := d.cancelQueued("user:alice", klaxID, queue[1].turnSeq); !found || err == nil {
		t.Fatalf("cancel with an unwritable journal = (%v, %v), want a durable-write error", found, err)
	}
	if len(sr.queue) != 3 {
		t.Fatalf("a non-durable cancel dropped the message: %+v", sr.queue)
	}
	if err := os.Chmod(journal, 0o600); err != nil {
		t.Fatal(err)
	}

	if found, err := d.cancelQueued("user:alice", klaxID, queue[1].turnSeq); !found || err != nil {
		t.Fatalf("queued message not cancelled: (%v, %v)", found, err)
	}
	if len(sr.queue) != 2 || sr.queue[0].turnSeq != queue[0].turnSeq || sr.queue[1].turnSeq != queue[2].turnSeq {
		t.Fatalf("queue after cancel = %+v", sr.queue)
	}
	select {
	case <-queue[1].completion.finish.done:
		if e := queue[1].completion.finish.reply.err; e == nil || e.Code != turnErrCancelled {
			t.Fatalf("completion error = %+v", e)
		}
	default:
		t.Fatal("cancelled completion still pending")
	}
	turns, _ := sr.store.InboundLog()
	if turns[1].Last != "err" || turns[1].Reason != turnErrCancelled || turns[0].Last != "enq" || turns[2].Last != "enq" {
		t.Fatalf("durable states = %+v", turns)
	}
	if reenq, _, _ := sr.store.Replay(); len(reenq) != 2 {
		t.Fatalf("replay re-enqueues %d, want 2", len(reenq))
	}
	if found, _ := d.cancelQueued("user:alice", klaxID, queue[1].turnSeq); found {
		t.Fatal("already cancelled message cancelled again")
	}
}

// A stop on a signal gives klax a limited time: what is queued is not begun, the next start runs it.
func TestStopLeavesTheQueueToTheNextStart(t *testing.T) {
	d := newTestDaemon(t)
	sr := &sessionRunner{queue: []queuedMsg{{chatID: "tg:1", sessKey: "tg:1", klaxID: "none", text: "a"}}}
	d.draining, d.stopping = true, true
	d.processSessionQueue(sr)
	if len(sr.queue) != 1 || sr.processing {
		t.Fatalf("%d messages are left, processing %v; want the one untouched", len(sr.queue), sr.processing)
	}
}
