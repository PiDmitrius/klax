package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/PiDmitrius/klax/internal/inbound"
	"github.com/PiDmitrius/klax/internal/sessfiles"
)

func (d *daemon) enqueueToSession(chatID, msgID, text string, attachments []attachment, targetKlaxID, nonce string) bool {
	return d.enqueueToSessionOrigin(chatID, msgID, text, text, attachments, targetKlaxID, nonce, inbound.Origin{}, nil)
}

func TestBuildTurnPromptContainsNoCorrelationMarker(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	d := newTestDeliveryDaemon(&fakeTransport{})
	d.store = newStoreWithChat("user:alice", "one")
	d.runners = make(map[runnerKey]*sessionRunner)
	klaxID := d.store.SessionsFor("user:alice")[0].KlaxID
	sr := d.getRunner("user:alice", klaxID)
	prompt, tmp, err := d.buildTurnPrompt(sr, queuedMsg{text: "literal text"})
	_ = tmp
	if err != nil {
		t.Fatal(err)
	}
	if prompt != "literal text" || strings.Contains(prompt, "klax-turn") {
		t.Fatalf("prompt polluted: %q", prompt)
	}
}

// removeSessionStore must latch the RUNNER-OWNED store (the instance the in-flight
// run holds), so a late terminal Mark returns ErrRemoved and cannot resurrect the
// dir — a fresh Open() would latch a different object and miss the gap (the F3 bug).
func TestRemoveSessionStoreLatchesRunnerStore(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	d := newTestDeliveryDaemon(&fakeTransport{})
	d.store = newStoreWithChat("tg:1", "one")
	d.runners = make(map[runnerKey]*sessionRunner)
	klaxID := d.store.SessionsFor("tg:1")[0].KlaxID
	sr := d.getRunner("tg:1", klaxID)
	seq, _, _, _, err := sr.store.Enqueue(sessfiles.Incoming{ChatID: "tg:1", Nonce: "n", Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	d.removeSessionStore("tg:1", klaxID) // simulates close/nuke teardown (runner present)
	// The in-flight run's late terminal mark goes through the SAME sr.store instance.
	if err := sr.store.MarkDone(seq, 0); !errors.Is(err, sessfiles.ErrRemoved) {
		t.Fatalf("MarkDone after removeSessionStore = %v, want ErrRemoved", err)
	}
}

// enqueueToSession must durably persist the message (files + enq record) before
// acking, and put a REFERENCE (turnSeq + stored names + marker, not bytes) on the
// in-memory queue. The durable record + file bytes must survive a "restart" (a
// fresh store instance), and an un-run turn must replay as a re-enqueue.
func TestEnqueueToSessionPersistsDurably(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir()) // isolate: this test asserts turnSeq==1

	tp := &fakeTransport{}
	d := newTestDeliveryDaemon(tp)
	d.store = newStoreWithChat("tg:1", "one")
	d.runners = make(map[runnerKey]*sessionRunner)

	klaxID := d.store.SessionsFor("tg:1")[0].KlaxID
	sr := d.getRunner("tg:1", klaxID)
	sr.processing = true // busy → enqueue only queues; no real backend runs

	att := []attachment{{filename: "shot.png", data: []byte("PNG")}}
	if ok := d.enqueueToSession("tg:1", "100", "look", att, klaxID, ""); !ok {
		t.Fatal("enqueueToSession returned false")
	}

	// The in-memory queue holds a reference, not the bytes.
	sr.mu.Lock()
	n := len(sr.queue)
	var qm queuedMsg
	if n == 1 {
		qm = sr.queue[0]
	}
	sr.mu.Unlock()
	if n != 1 {
		t.Fatalf("queue len = %d, want 1", n)
	}
	if qm.turnSeq != 1 || len(qm.files) != 1 {
		t.Fatalf("queued ref wrong: turnSeq=%d files=%v", qm.turnSeq, qm.files)
	}

	// Durable: a fresh store (restart) sees the enq with text + file + marker, and
	// the file bytes are on disk.
	fresh := sessfiles.Open("tg:1", klaxID)
	log, err := fresh.InboundLog()
	if err != nil {
		t.Fatal(err)
	}
	if len(log) != 1 || log[0].Text != "look" || len(log[0].Files) != 1 || log[0].Marker != "" {
		t.Fatalf("durable inbound log mismatch: %+v", log)
	}
	if b, _ := os.ReadFile(fresh.Path(log[0].Files[0])); string(b) != "PNG" {
		t.Fatalf("stored file bytes = %q, want PNG", b)
	}

	// Un-run → replay re-enqueues it (not recover).
	reenq, recovered, err := fresh.Replay()
	if err != nil {
		t.Fatal(err)
	}
	if len(reenq) != 1 || len(recovered) != 0 {
		t.Fatalf("replay: reenq=%d recovered=%d, want 1/0", len(reenq), len(recovered))
	}
}

// A turn cut by the end of klax is closed, never run again, and its messenger hears of it unless the chat has
// gone on since.
func TestReplayClosesInterruptedRuns(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	tp := newStuckTransport(t)
	tp.release()
	d := newTestDeliveryDaemon(tp)
	d.channels[uiPrefix] = channel{Transport: tp}
	d.store = newStoreWithChat("user:alice", "one", "two", "three")
	d.runners = make(map[runnerKey]*sessionRunner)
	sessions := d.store.SessionsFor("user:alice")
	cut := func(i int, chatID string, later bool) {
		st := d.getRunner("user:alice", sessions[i].KlaxID).store
		for n := range map[bool]int{false: 1, true: 2}[later] {
			seq, _, _, _, err := st.Enqueue(sessfiles.Incoming{ChatID: chatID, MsgID: fmt.Sprint(10*i + n), Text: "work"})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.MarkRunMeta(seq, "", "", "", 0); err != nil {
				t.Fatal(err)
			}
			if n == 1 {
				if err := st.MarkDone(seq, 0); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	cut(0, "ui:alice", false)
	cut(1, "tg:1", true)
	cut(2, "tg:1", false)

	d.replayDurableQueues()

	const told = "send ❌ Служба остановилась посреди хода, ответ может быть неполным."
	tp.ops(t, told)
	time.Sleep(50 * time.Millisecond)
	if got := tp.ops(t, told); len(got) != 1 {
		t.Fatalf("messenger was told %q, want the last turn of its chat only", got)
	}
	for _, sess := range sessions {
		log, err := sessfiles.Open("user:alice", sess.KlaxID).InboundLog()
		if err != nil {
			t.Fatal(err)
		}
		if log[0].Last != "err" || log[0].Reason != turnErrInterrupted {
			t.Fatalf("%s: interrupted turn = %+v", sess.Name, log[0])
		}
		if len(log) == 2 && log[1].Last != "done" {
			t.Fatalf("%s: finished turn = %+v", sess.Name, log[1])
		}
	}
}

func TestEnqueueToSessionDuplicateNonceDoesNotRequeue(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	tp := &fakeTransport{}
	d := newTestDeliveryDaemon(tp)
	d.store = newStoreWithChat("user:alice", "one")
	d.runners = make(map[runnerKey]*sessionRunner)
	d.uiHub = newUIHub()

	klaxID := d.store.SessionsFor("user:alice")[0].KlaxID
	sr := d.getRunner("user:alice", klaxID)
	sr.processing = true

	if ok := d.enqueueToSession("user:alice", "100", "one", nil, klaxID, "nonce-1"); !ok {
		t.Fatal("first enqueueToSession returned false")
	}
	if ok := d.enqueueToSession("user:alice", "101", "retry", nil, klaxID, "nonce-1"); !ok {
		t.Fatal("duplicate enqueueToSession returned false")
	}

	// The duplicate is dropped: it neither requeues nor writes a second durable turn. Because the
	// UI now renders the durable inbound log (no separate echo event), one log entry == one user
	// bubble, so this also proves the duplicate never double-surfaces to the tab.
	sr.mu.Lock()
	n := len(sr.queue)
	sr.mu.Unlock()
	if n != 1 {
		t.Fatalf("queue len after duplicate nonce = %d, want 1", n)
	}
	log, err := sr.store.InboundLog()
	if err != nil {
		t.Fatal(err)
	}
	if len(log) != 1 || log[0].Text != "one" {
		t.Fatalf("inbound log after duplicate nonce = %+v, want one original turn", log)
	}
}
