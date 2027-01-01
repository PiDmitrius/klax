package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/PiDmitrius/klax/internal/history"
	"github.com/PiDmitrius/klax/internal/promptcanon"
	"github.com/PiDmitrius/klax/internal/sessfiles"
)

func newReadModelDaemon(t *testing.T) (*daemon, string) {
	t.Helper()
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	d := newTestDeliveryDaemon(&fakeTransport{})
	d.store = newStoreWithChat("user:alice", "one")
	d.runners = make(map[runnerKey]*sessionRunner)
	d.uiHub = newUIHub() // UI on
	klaxID := d.store.SessionsFor("user:alice")[0].KlaxID
	d.getRunner("user:alice", klaxID) // bind the runner-owned durable store
	return d, klaxID
}

func bindReadModelTurn(t *testing.T, st *sessfiles.Store, seq, event int64, text string) history.Item {
	t.Helper()
	const backend, session = "claude", "session-test"
	digest := promptcanon.Digest(text)
	recordDigest := "record-" + digest
	if err := st.MarkRunMeta(seq, backend, session, digest, event); err != nil {
		t.Fatal(err)
	}
	if err := st.Bind(seq, backend, session, event, recordDigest); err != nil {
		t.Fatal(err)
	}
	return history.Item{Role: "user", Text: text, Event: event, RecordDigest: recordDigest, PromptDigest: digest, Backend: backend, Session: session}
}

func testRM(d *daemon, klaxID string, items []history.Item, busy bool) []uiTurn {
	q, _ := d.sessionStore("user:alice", klaxID).InboundLog()
	return d.buildReadModel("user:alice", klaxID, groupTurns(items), q, busy, nil)
}

// A turn still queued (enq, never run) is surfaced on the latest page as state "enq" with
// its durable seq + text, and is NOT appended on an older (paginated) page.
func TestReadModelQueuedSurfaced(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	if _, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	turns := testRM(d, klaxID, nil, false)
	if len(turns) != 1 || turns[0].State != "enq" || turns[0].Seq < 1 {
		t.Fatalf("queued turn not surfaced as enq: %+v", turns)
	}
	if !strings.HasPrefix(turns[0].Text, "hello") {
		t.Fatalf("durable text not used: %q", turns[0].Text)
	}
}

func TestReadModelKeepsDurableUserTimeWhenTranscriptAppears(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n", Text: "screenshot"})
	if err != nil {
		t.Fatal(err)
	}
	queued := testRM(d, klaxID, nil, false)
	if len(queued) != 1 || queued[0].Time == "" {
		t.Fatalf("queue-only turn missing durable time: %+v", queued)
	}
	user := bindReadModelTurn(t, sr.store, seq, 4, "screenshot")
	user.Time = "2099-01-01T00:00:00Z"
	fromTranscript := testRM(d, klaxID, []history.Item{
		user,
		{Role: "assistant", Text: "answer"},
	}, false)
	if len(fromTranscript) != 1 {
		t.Fatalf("transcript-backed turn shape: %+v", fromTranscript)
	}
	if fromTranscript[0].Time != queued[0].Time {
		t.Fatalf("user time changed on queue→transcript transition: %q → %q", queued[0].Time, fromTranscript[0].Time)
	}
}

// A run turn in the transcript renders "run" only while the session is busy and it is the
// newest run; an idle session (a missed MarkDone) resolves it to "done". While running, the
// most-recent (in-progress) block is HELD back — represented by the working dots — so it never
// shows as a settled bubble under the dots; the final block is revealed only at done.
func TestReadModelRunningVsStale(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n", Text: "go"})
	if err != nil {
		t.Fatal(err)
	}
	user := bindReadModelTurn(t, sr.store, seq, 2, "go")
	items := []history.Item{
		user,
		{Role: "assistant", Text: "working"},
		{Role: "assistant", Text: "here is the answer"},
	}

	busy := testRM(d, klaxID, items, true)
	if len(busy) != 1 || busy[0].State != "run" {
		t.Fatalf("busy newest run should be run: %+v", busy)
	}
	// Running: the last (in-progress) block is held, so only the earlier settled block shows. The dots stand in for the block still being generated.
	if len(busy[0].Blocks) != 1 || busy[0].Blocks[0].Role != "assistant" {
		t.Fatalf("running turn should show only settled blocks (last held): %+v", busy[0].Blocks)
	}
	// Idle (a missed MarkDone → resolved done): the turn is settled, so ALL blocks show — nothing
	// is held, and the final message appears exactly here, when the engine knows the turn is over.
	idle := testRM(d, klaxID, items, false)
	if idle[0].State != "done" {
		t.Fatalf("idle run (missed MarkDone) must resolve to done, got %q", idle[0].State)
	}
	if len(idle[0].Blocks) != 2 {
		t.Fatalf("settled turn shows all blocks (no hold): %+v", idle[0].Blocks)
	}
}

func TestReadModelRunningKeepsToolProgressVisible(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n", Text: "go"})
	if err != nil {
		t.Fatal(err)
	}
	user := bindReadModelTurn(t, sr.store, seq, 2, "go")
	items := []history.Item{
		user,
		{Role: "assistant", Text: "settled"},
		{Role: "tool", Text: "🗜 Compaction: context compacted"},
	}

	turns := testRM(d, klaxID, items, true)
	if len(turns) != 1 || turns[0].State != "run" {
		t.Fatalf("busy newest run should be run: %+v", turns)
	}
	if len(turns[0].Blocks) != 2 {
		t.Fatalf("running turn must keep tool progress visible: %+v", turns[0].Blocks)
	}
	if turns[0].Blocks[1].Role != "tool" || turns[0].Blocks[1].Text != "🗜 Compaction: context compacted" {
		t.Fatalf("last tool block was not preserved: %+v", turns[0].Blocks)
	}
}

// A markerless transcript turn (legacy, pre-durable-queue) renders done with a stable
// negative synthetic id that can never collide with a real durable seq (>= 1).
func TestReadModelLegacyMarkerless(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	items := []history.Item{{Role: "user", Text: "old"}, {Role: "assistant", Text: "reply"}}
	turns := testRM(d, klaxID, items, false)
	if len(turns) != 1 || turns[0].Seq >= 0 || turns[0].State != "done" {
		t.Fatalf("legacy markerless turn: %+v", turns)
	}
}

func TestReadModelUnboundRecordPresentIsOneUnknownRow(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n", Text: "go"})
	if err != nil {
		t.Fatal(err)
	}
	digest := promptcanon.Digest("go")
	if err := sr.store.MarkRunMeta(seq, "claude", "S", digest, 2); err != nil {
		t.Fatal(err)
	}
	if err := sr.store.MarkDone(seq, 0); err != nil {
		t.Fatal(err)
	}
	items := []history.Item{
		{Role: "user", Text: "go", Event: 3, RecordDigest: "record", PromptDigest: digest, Backend: "claude", Session: "S"},
		{Role: "assistant", Text: "answer"},
	}
	turns := testRM(d, klaxID, items, false)
	if len(turns) != 1 || turns[0].Seq != seq || turns[0].State != "unknown" {
		t.Fatalf("unbound record rendered ambiguously: %+v", turns)
	}
}

func TestReadModelLegacyMarkerWithoutTranscriptIsUnknown(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	for _, last := range []string{"run", "done"} {
		q := []sessfiles.Turn{{Seq: 1, Text: "legacy", Marker: "0123456789abcdef", TS: time.Now().UnixNano(), Last: last}}
		turns := d.buildReadModel("user:alice", klaxID, nil, q, false, nil)
		if len(turns) != 1 || turns[0].State != "unknown" {
			t.Fatalf("legacy %s without match: %+v", last, turns)
		}
	}
}

// The per-turn "cut line" context comes from the last assistant block's usage; when the
// transcript carries no window (Claude) it is the window the turn's done record kept. A turn
// without either never borrows the session's current window.
func TestReadModelCarriesContextOnTurn(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n", Text: "u"})
	if err != nil {
		t.Fatal(err)
	}
	items := []history.Item{
		bindReadModelTurn(t, sr.store, seq, 1, "u"),
		{Role: "assistant", Text: "a", CtxUsed: 144_000, ModelUsed: "alpha", Event: 2},
		{Role: "user", Text: "native", Event: 3},
		{Role: "assistant", Text: "b", CtxUsed: 150_000, Event: 4},
	}
	if err := sr.store.MarkDone(seq, 200_000); err != nil {
		t.Fatal(err)
	}
	turns := testRM(d, klaxID, items, false)
	if len(turns) != 2 {
		t.Fatalf("context test model shape: %+v", turns)
	}
	if turns[0].CtxUsed != 144_000 || turns[0].CtxWindow != 200_000 {
		t.Fatalf("turn context = %d/%d, want 144000/200000", turns[0].CtxUsed, turns[0].CtxWindow)
	}
	if turns[1].CtxUsed != 150_000 || turns[1].CtxWindow != 0 {
		t.Fatalf("unrecorded turn context = %d/%d, want 150000/0", turns[1].CtxUsed, turns[1].CtxWindow)
	}
	if turns[0].ModelUsed != "alpha" || turns[1].ModelUsed != "" {
		t.Fatalf("turn models = %q, %q", turns[0].ModelUsed, turns[1].ModelUsed)
	}
}

// A codex turn whose final token_count lands on a trailing tool-only assistant item must
// still carry its context to the turn on reload — guards the tool-only branch of
// buildReadModel (the ctx capture lives outside the text-block `if`).
func TestReadModelContextFromToolOnlyBlock(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	items := []history.Item{
		{Role: "user", Text: "u"},
		{Role: "assistant", Tools: []history.ToolCall{{Name: "Exec", Label: "$ echo hi"}}, CtxUsed: 142_000, CtxWindow: 258_400, ModelUsed: "tool-model"},
	}
	turns := testRM(d, klaxID, items, false)
	if len(turns) != 1 {
		t.Fatalf("want 1 turn, got %+v", turns)
	}
	if turns[0].CtxUsed != 142_000 || turns[0].CtxWindow != 258_400 || turns[0].ModelUsed != "tool-model" {
		t.Fatalf("tool-only turn context = %+v", turns[0])
	}
}

// Background task notifications arrive as role=user transcript rows inside a running turn;
// they must stay blocks of that turn rather than start a new one.
func TestGroupTurnsKeepsTaskNotificationsInTurn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".claude", "projects", "-tmp-proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := strings.Join([]string{
		`{"type":"user","message":{"role":"user","content":"check <!-- klax-turn:1111111111111111 -->"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"waiting"}]}}`,
		`{"type":"user","message":{"role":"user","content":"<task-notification>\n<task-id>a</task-id>\n<summary>Monitor event: \"review\"</summary>\n<event>done</event>\n</task-notification>"},"origin":{"kind":"task-notification"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"one done"}]}}`,
		`{"type":"user","message":{"role":"user","content":"<task-notification>\n<task-id>a</task-id>\n<status>completed</status>\n<summary>Monitor \"review\" stream ended</summary>\n</task-notification>"},"origin":{"kind":"task-notification","producer":"session-task"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"all done"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	items, err := history.Load("claude", "s1")
	if err != nil {
		t.Fatal(err)
	}
	g := groupTurns(items)
	if len(g) != 1 || g[0].lead.Marker != "1111111111111111" || len(g[0].blocks) != 5 {
		t.Fatalf("want one turn with 5 blocks, got %+v", g)
	}
}

// groupTurns nests answer/tool blocks under their user turn and keeps non-answer
// system notices as their own top-level unit.
func TestGroupTurns(t *testing.T) {
	g := groupTurns([]history.Item{
		{Role: "user", Text: "u1"},
		{Role: "assistant", Text: "a1"},
		{Role: "tool", Text: "t1"},
		{Role: "tool", Text: "compact"},
		{Role: "system", Kind: "error", Text: "API Error: 500"},
		{Role: "system", Text: "notice"},
		{Role: "user", Text: "u2"},
	})
	if len(g) != 3 {
		t.Fatalf("want 3 units (turn, notice, turn), got %d", len(g))
	}
	if g[0].lead.Role != "user" || len(g[0].blocks) != 4 {
		t.Fatalf("an error row belongs to the turn it happened in: %+v", g[0])
	}
	if g[0].blocks[3].Kind != "error" {
		t.Fatalf("error row is not the turn's last block: %+v", g[0].blocks)
	}
	if g[1].lead.Role != "system" || g[1].lead.Kind != "" || len(g[1].blocks) != 0 {
		t.Fatalf("second unit should be a standalone notice: %+v", g[1])
	}
	if g[2].lead.Role != "user" || len(g[2].blocks) != 0 {
		t.Fatalf("third unit should be a user turn with no blocks yet: %+v", g[2])
	}
}

// An aborted queued turn (Last==err, never ran) is surfaced on reload with an error
// block — shown as stopped, not silently dropped or frozen.
func TestReadModelAbortedSurfaced(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n", Text: "doomed"})
	if err != nil {
		t.Fatal(err)
	}
	if err := sr.store.MarkErr(seq, "aborted", 0); err != nil {
		t.Fatal(err)
	}
	turns := testRM(d, klaxID, nil, false)
	if len(turns) != 1 || turns[0].State != "err" {
		t.Fatalf("aborted turn not surfaced as err: %+v", turns)
	}
	if len(turns[0].Blocks) != 1 || turns[0].Blocks[0].Role != "error" {
		t.Fatalf("aborted turn missing its error block: %+v", turns[0].Blocks)
	}
	if turns[0].Blocks[0].Text != "Прервано" {
		t.Fatalf("aborted turn text = %q, want localized text", turns[0].Blocks[0].Text)
	}
}

func TestErrBlockCanonicalReasons(t *testing.T) {
	tests := []struct {
		reason string
		want   string
	}{
		{turnErrAborted, "Прервано"},
		{turnErrAttachmentsMissing, "Вложения недоступны, сообщение не обработано"},
		{turnErrRunStartFailed, "Не удалось зафиксировать запуск, сообщение не обработано"},
		{turnErrAuditStartFailed, "Ошибка инфраструктуры аудита: запрос не был запущен"},
		{turnErrInterrupted, "Служба остановилась посреди хода, ответ может быть неполным"},
		{turnErrTranscriptMissing, "Журнал этой сессии у агента не найден, продолжить её нельзя. Создайте новую"},
		{turnErrBackendMissing, "Агент не установлен, сообщение не обработано"},
		{turnErrCWDMissing, "Рабочий каталог сессии не найден, сообщение не обработано"},
		{turnErrBackendFailed, "Агент остановился, не закончив ответ"},
		{"backend failed", "backend failed"},
	}
	for _, tt := range tests {
		got := errBlock(tt.reason)
		if got.Text != tt.want {
			t.Fatalf("errBlock(%q).Text = %q, want %q", tt.reason, got.Text, tt.want)
		}
	}
}

func TestAppendHookWarningsOnlyAddsFinishFailure(t *testing.T) {
	failures := []sessfiles.HookFailure{
		{Hook: "audit.turn.start", Status: "error", Reason: turnErrAuditStartFailed},
		{Hook: "audit.turn.finish", Status: "error", Reason: turnWarnAuditFinishFailed, TS: time.Now().UnixNano()},
	}
	blocks := appendHookWarnings(nil, failures)
	if len(blocks) != 1 || blocks[0].Role != "system" || blocks[0].Kind != "error" {
		t.Fatalf("hook warnings = %+v", blocks)
	}
}

func TestReadModelAbortedKeepsTurnOrder(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	seq1, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n1", Text: "first"})
	if err != nil {
		t.Fatal(err)
	}
	seq2, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n2", Text: "aborted"})
	if err != nil {
		t.Fatal(err)
	}
	seq3, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n3", Text: "third"})
	if err != nil {
		t.Fatal(err)
	}
	user1 := bindReadModelTurn(t, sr.store, seq1, 1, "first")
	user3 := bindReadModelTurn(t, sr.store, seq3, 3, "third")
	for _, seq := range []int64{seq1, seq3} {
		if err := sr.store.MarkDone(seq, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := sr.store.MarkErr(seq2, "aborted", 0); err != nil {
		t.Fatal(err)
	}
	turns := testRM(d, klaxID, []history.Item{
		user1,
		{Role: "assistant", Text: "one"},
		user3,
		{Role: "assistant", Text: "three"},
	}, false)
	if len(turns) != 3 {
		t.Fatalf("turn count = %d, want 3: %+v", len(turns), turns)
	}
	if turns[0].Seq != seq1 || turns[1].Seq != seq2 || turns[2].Seq != seq3 {
		t.Fatalf("turn order = [%d %d %d], want [%d %d %d]: %+v", turns[0].Seq, turns[1].Seq, turns[2].Seq, seq1, seq2, seq3, turns)
	}
	if turns[1].State != "err" {
		t.Fatalf("middle turn state = %q, want err: %+v", turns[1].State, turns[1])
	}
}

func TestReadModelUsesTranscriptTerminalError(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n1", Text: "work"})
	if err != nil {
		t.Fatal(err)
	}
	user := bindReadModelTurn(t, sr.store, seq, 1, "work")
	if err := sr.store.MarkErr(seq, turnErrBackendFailed, 0); err != nil {
		t.Fatal(err)
	}
	const detail = "Selected model is at capacity. (server_overloaded)"
	turns := testRM(d, klaxID, []history.Item{
		user,
		{Role: "system", Kind: "error", Text: detail},
	}, false)
	if len(turns) != 1 || len(turns[0].Blocks) != 1 {
		t.Fatalf("terminal error duplicated: %+v", turns)
	}
	if turns[0].Blocks[0].Kind != "error" || turns[0].Blocks[0].Text != detail {
		t.Fatalf("wrong terminal error: %+v", turns[0].Blocks)
	}
}

// A session whose transcript is gone still shows what was asked in it, and once why there are no answers.
func TestReadModelWithoutItsTranscript(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	st := d.getRunner("user:alice", klaxID).store
	for i, text := range []string{"first", "failed", "last", "refused"} {
		seq, _, _, _, err := st.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Text: text})
		if err != nil {
			t.Fatal(err)
		}
		if text != "refused" {
			bindReadModelTurn(t, st, seq, int64(10*i), text)
		}
		switch text {
		case "failed":
			err = st.MarkErr(seq, turnErrBackendFailed, 0)
		case "refused":
			err = st.MarkErr(seq, turnErrTranscriptMissing, 0)
		default:
			err = st.MarkDone(seq, 0)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	got := ""
	for _, turn := range testRM(d, klaxID, nil, false) {
		got += turn.Text + "(" + turn.State + ")"
		for _, b := range turn.Blocks {
			got += " " + b.Text
		}
		got += "\n"
	}
	missing := turnErrText(turnErrTranscriptMissing)
	if want := "first(done)\nfailed(err) Агент остановился, не закончив ответ\nlast(done) " + missing + "\nrefused(err) " + missing + "\n"; got != want {
		t.Fatalf("page shows\n%swant\n%s", got, want)
	}
}

// An error row the turn recovered from is not its outcome: the durable reason decides, and an
// abort keeps its own marker no matter what the transcript carries.
func TestReadModelRecoveredErrorIsNotTheOutcome(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reason    string
		recovered bool
		want      string
	}{
		{"aborted with the error row last", turnErrAborted, false, "Прервано"},
		{"backend failed after recovery", turnErrBackendFailed, true, "Агент остановился, не закончив ответ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, klaxID := newReadModelDaemon(t)
			sr := d.getRunner("user:alice", klaxID)
			seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n1", Text: "work"})
			if err != nil {
				t.Fatal(err)
			}
			user := bindReadModelTurn(t, sr.store, seq, 1, "work")
			if err := sr.store.MarkErr(seq, tc.reason, 0); err != nil {
				t.Fatal(err)
			}
			items := []history.Item{
				user,
				{Role: "system", Kind: "error", Text: "API Error: 500"},
			}
			if tc.recovered {
				items = append(items, history.Item{Role: "assistant", Text: "recovered, continuing"})
			}
			turns := testRM(d, klaxID, items, false)
			last := turns[0].Blocks[len(turns[0].Blocks)-1]
			if last.Text != tc.want {
				t.Fatalf("terminal block = %q, want %q: %+v", last.Text, tc.want, turns[0].Blocks)
			}
		})
	}
}

// A turn that never reached the transcript is placed right before the next recorded turn —
// never glued to the end once newer turns exist.
func TestReadModelQueueOnlyTurnStaysOnItsPage(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	var seqs []int64
	for _, text := range []string{"first", "cancelled", "third", "fourth"} {
		seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n" + text, Text: text})
		if err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, seq)
	}
	var items []history.Item
	for i, seq := range []int64{seqs[0], seqs[2], seqs[3]} {
		items = append(items, bindReadModelTurn(t, sr.store, seq, int64(2*i+1), []string{"first", "third", "fourth"}[i]),
			history.Item{Role: "assistant", Text: "ok", Event: int64(2*i + 2)})
		if err := sr.store.MarkDone(seq, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := sr.store.MarkErr(seqs[1], turnErrCancelled, 0); err != nil {
		t.Fatal(err)
	}
	q, _ := sr.store.InboundLog()
	all := d.buildReadModel("user:alice", klaxID, groupTurns(items), q, false, nil)
	if len(all) != 4 || all[1].Seq != seqs[1] || all[1].State != "err" || all[1].Blocks[0].Kind != "cancelled" || all[1].Blocks[0].Text != "Отменено" {
		t.Fatalf("cancelled turn = %+v", all)
	}
}

// A memoized build equals a from-scratch build at every step of a session's life — queued,
// running with growing blocks and amended usage, finished, errored — and reuses the rows of turns
// the step did not touch.
func TestReadModelMemoMatchesFullBuild(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	var items []history.Item
	memo := &rowMemo{}
	check := func(step string, busy bool) []uiTurn {
		t.Helper()
		q, _ := sr.store.InboundLog()
		memo = &rowMemo{prev: memo.next}
		got := d.buildReadModel("user:alice", klaxID, groupTurns(items), q, busy, memo)
		want := d.buildReadModel("user:alice", klaxID, groupTurns(items), q, busy, nil)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: memoized rows differ\n got %+v\nwant %+v", step, got, want)
		}
		return got
	}
	for i, text := range []string{"one", "two"} {
		seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n" + text, Text: text})
		if err != nil {
			t.Fatal(err)
		}
		check(text+" queued", i == 1)
		items = append(items, bindReadModelTurn(t, sr.store, seq, int64(len(items)), text))
		check(text+" running", true)
		for b := 0; b < 3; b++ {
			items = append(items, history.Item{Role: "assistant", Tools: []history.ToolCall{{Name: "Exec", Label: fmt.Sprint(text, b)}}})
			check(fmt.Sprint(text, " block ", b), true)
			items[len(items)-1].CtxUsed = 100 * (b + 1)
			check(fmt.Sprint(text, " usage ", b), true)
		}
		items = append(items, history.Item{Role: "assistant", Text: "answer " + text})
		check(text+" answer while running", true)
		if i == 0 {
			if err := sr.store.MarkDone(seq, 0); err != nil {
				t.Fatal(err)
			}
		} else if err := sr.store.MarkErr(seq, turnErrBackendFailed, 0); err != nil {
			t.Fatal(err)
		}
		check(text+" finished", false)
	}
	prev := check("unchanged", false)
	items = append(items, history.Item{Role: "system", Text: "notice"})
	rows := check("appended notice", false)
	if &rows[0].Blocks[0] != &prev[0].Blocks[0] {
		t.Fatal("an untouched turn was rebuilt")
	}
}

// A file link that could not be published stays text: neither a memoized nor a from-scratch build
// publishes it once the file exists.
func TestReadModelUnpublishedLinkStaysText(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n", Text: "q"})
	if err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(t.TempDir(), "report.txt") // under the session cwd /tmp
	items := []history.Item{
		bindReadModelTurn(t, sr.store, seq, 0, "q"),
		{Role: "assistant", Text: "see [r](" + report + ")"},
	}
	if err := sr.store.MarkDone(seq, 0); err != nil {
		t.Fatal(err)
	}
	q, _ := sr.store.InboundLog()
	build := func(memo *rowMemo) string {
		return d.buildReadModel("user:alice", klaxID, groupTurns(items), q, false, memo)[0].Blocks[0].Text
	}
	first := &rowMemo{}
	if got := build(first); got != "see r" || len(first.next) != 1 || first.degraded {
		t.Fatalf("missing file: text %q, memoized %d rows, degraded %v", got, len(first.next), first.degraded)
	}
	if err := os.WriteFile(report, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := build(nil); got != "see r" {
		t.Fatalf("link published after the file appeared: %q", got)
	}
}

// An attachment whose link could not be written is retried by the next build, not memoized.
func TestReadModelMemoRetriesUnpublishedAttachment(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	d, klaxID := newReadModelDaemon(t)
	sr := d.getRunner("user:alice", klaxID)
	seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Nonce: "n", Text: "q", Files: []sessfiles.NamedReader{{Name: "a.txt", R: strings.NewReader("x")}}})
	if err != nil {
		t.Fatal(err)
	}
	items := []history.Item{bindReadModelTurn(t, sr.store, seq, 0, "q")}
	if err := sr.store.MarkDone(seq, 0); err != nil {
		t.Fatal(err)
	}
	q, _ := sr.store.InboundLog()
	build := func(memo *rowMemo) string {
		return d.buildReadModel("user:alice", klaxID, groupTurns(items), q, false, memo)[0].Text
	}
	dir := filepath.Dir(filepath.Dir(sr.store.Path("x"))) // the session dir holding links.json
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	first := &rowMemo{}
	got := build(first)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "/api/file") || len(first.next) != 0 {
		t.Fatalf("unwritable links: text %q, memoized %d rows", got, len(first.next))
	}
	if got := build(&rowMemo{prev: first.next}); !strings.Contains(got, "/api/file?ref=") {
		t.Fatalf("attachment not linked once links were writable: %q", got)
	}
}

// An idle session without a transcript is not searched for one on every pass, only after its queue
// has changed or when the build is repeated.
func TestReadModelLooksForMissingTranscript(t *testing.T) {
	f := newSyncFixture(t)
	key := uiUnreadKey{sk: "user:alice", klaxID: f.klaxID}
	rows := func(step string, want int) {
		t.Helper()
		model, ok := f.d.readModelBuild(key.sk, f.d.store.Get(key.sk, key.klaxID))
		if !ok || len(model.rows) != want {
			t.Fatalf("%s: %d rows (%v), want %d", step, len(model.rows), ok, want)
		}
	}
	lose := func() {
		t.Helper()
		if err := os.Remove(filepath.Join(f.dir, "s1.jsonl")); err != nil {
			t.Fatal(err)
		}
		rows("transcript removed", 0)
		f.write("s1", "answer")
		rows("transcript back, nothing ran", 0)
	}
	f.write("s1", "answer")
	if _, err := history.Load("claude", "s1"); err != nil {
		t.Fatal(err)
	}
	rows("transcript there", 1)
	lose()
	e := f.d.uiHub.rm[key]
	e.builtAt = e.builtAt.Add(-uiDegradedRetry)
	f.d.uiHub.rm[key] = e
	if _, err := history.Load("claude", "s1"); err != nil {
		t.Fatal(err)
	}
	rows("build repeated", 1)
	lose()
	st := f.d.getRunner(key.sk, key.klaxID).store
	seq, _, _, _, err := st.Enqueue(sessfiles.Incoming{ChatID: "ui:alice", Text: "question"})
	if err == nil {
		err = st.MarkDone(seq, 0)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := history.Load("claude", "s1"); err != nil {
		t.Fatal(err)
	}
	rows("queue changed", 2)
}
