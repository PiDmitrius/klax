package main

import (
	"encoding/base64"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/PiDmitrius/klax/internal/history"
	"github.com/PiDmitrius/klax/internal/sessfiles"
	"github.com/PiDmitrius/klax/internal/session"
)

// rewriteOutboundForUI: an in-root file link/image becomes a capability URL (and is
// snapshotted into the durable store); an out-of-root link degrades to plain text, recorded so it
// stays text (never a dead local path); a remote link is untouched.
func TestRewriteOutboundForUI(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	cwd := t.TempDir()
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAIAAAABCAIAAAB7QOjdAAAAD0lEQVR4nGP8z8DAwMAAAAYIAQHLR3Z1AAAAAElFTkSuQmCC")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "chart.png"), png, 0600); err != nil {
		t.Fatal(err)
	}

	d := newTestDeliveryDaemon(&fakeTransport{})
	d.store = &session.Store{Chats: map[string]*session.ChatSessions{}, Scope: map[string]*session.ScopeDefaults{}}
	addSession(d.store, "tg:1", "one", cwd, session.ScopeDefaults{})
	d.runners = make(map[runnerKey]*sessionRunner)
	d.uiHub = newUIHub() // UI on: the file-link rewrite is enabled
	klaxID := d.store.SessionsFor("tg:1")[0].KlaxID

	md := "img ![c](chart.png) esc [r](../../../etc/passwd) web [w](https://x.com/a)"
	out, links := d.rewriteOutboundForUI("tg:1", klaxID, 1, md)
	if links != linksFinal {
		t.Fatal("a link recorded as text was reported as not final")
	}
	if _, links := d.rewriteOutboundForUI("tg:1", klaxID, 1, "img ![c](chart.png) web [w](https://x.com/a)"); links != linksFinal {
		t.Fatal("published links reported as not final")
	}

	if !strings.Contains(out, "![c](/api/file?ref=") {
		t.Fatalf("in-root image must be rewritten to a capability URL: %q", out)
	}
	if !strings.Contains(out, "&w=2&h=1)") {
		t.Fatalf("rewritten local image must carry dimensions: %q", out)
	}
	if strings.Contains(out, "passwd") {
		t.Fatalf("out-of-root link must degrade to its label: %q", out)
	}
	if !strings.Contains(out, "[w](https://x.com/a)") {
		t.Fatalf("remote link must be untouched: %q", out)
	}
	// The snapshot landed in the durable store as an out-* entry.
	filesDir := filepath.Dir(sessfiles.Open("tg:1", klaxID).Path("x"))
	ents, _ := os.ReadDir(filesDir)
	found := false
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "out-") {
			found = true
		}
	}
	if !found {
		t.Fatalf("outbound file was not snapshotted into %s", filesDir)
	}

	// With the UI off the markdown is returned unchanged.
	d.uiHub = nil
	if got, _ := d.rewriteOutboundForUI("tg:1", klaxID, 1, md); got != md {
		t.Fatalf("UI-off must pass through unchanged: %q", got)
	}
}

// A link keeps rendering after the agent deletes, renames or moves the original.
func TestRewriteOutboundSurvivesADeletedOriginal(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	cwd := t.TempDir()
	src := filepath.Join(cwd, "report.csv")
	if err := os.WriteFile(src, []byte("a,b\n1,2\n"), 0600); err != nil {
		t.Fatal(err)
	}

	d := newTestDeliveryDaemon(&fakeTransport{})
	d.store = &session.Store{Chats: map[string]*session.ChatSessions{}, Scope: map[string]*session.ScopeDefaults{}}
	addSession(d.store, "tg:1", "one", cwd, session.ScopeDefaults{})
	d.runners = make(map[runnerKey]*sessionRunner)
	d.uiHub = newUIHub()
	klaxID := d.store.SessionsFor("tg:1")[0].KlaxID

	md := "see [report](report.csv)"
	first, _ := d.rewriteOutboundForUI("tg:1", klaxID, 1, md)
	if !strings.Contains(first, "[report](/api/file?ref=") {
		t.Fatalf("first render must publish the file: %q", first)
	}

	if err := os.Rename(src, filepath.Join(t.TempDir(), "moved.csv")); err != nil {
		t.Fatal(err)
	}

	second, _ := d.rewriteOutboundForUI("tg:1", klaxID, 1, md)
	if second != first {
		t.Fatalf("a rebuild after the original vanished changed the link:\n first=%q\nsecond=%q", first, second)
	}
	if !strings.Contains(second, "/api/file?ref=") {
		t.Fatalf("link degraded to plain text although the snapshot is in the store: %q", second)
	}
}

// A later turn linking the same path serves that turn's content; the earlier turn keeps its own.
func TestRewriteOutboundCapturesEachTurnsVersion(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	cwd := t.TempDir()
	src := filepath.Join(cwd, "summary.md")
	if err := os.WriteFile(src, []byte("# v1\n"), 0600); err != nil {
		t.Fatal(err)
	}

	d := newTestDeliveryDaemon(&fakeTransport{})
	d.store = &session.Store{Chats: map[string]*session.ChatSessions{}, Scope: map[string]*session.ScopeDefaults{}}
	addSession(d.store, "tg:1", "one", cwd, session.ScopeDefaults{})
	d.runners = make(map[runnerKey]*sessionRunner)
	d.uiHub = newUIHub()
	klaxID := d.store.SessionsFor("tg:1")[0].KlaxID

	md := "готово [summary](summary.md)"
	turn1, _ := d.rewriteOutboundForUI("tg:1", klaxID, 1, md)

	if err := os.WriteFile(src, []byte("# v2 corrected\n"), 0600); err != nil {
		t.Fatal(err)
	}
	turn2, _ := d.rewriteOutboundForUI("tg:1", klaxID, 2, md)

	if turn2 == turn1 {
		t.Fatalf("the corrected file was served as the old snapshot — the fix is invisible: %q", turn2)
	}
	if again, _ := d.rewriteOutboundForUI("tg:1", klaxID, 1, md); again != turn1 {
		t.Fatalf("re-rendering turn 1 changed its link:\n was=%q\nnow=%q", turn1, again)
	}
	body1, body2 := servedBody(t, d, turn1), servedBody(t, d, turn2)
	if body1 != "# v1\n" {
		t.Fatalf("turn 1 serves %q, want the version it delivered", body1)
	}
	if body2 != "# v2 corrected\n" {
		t.Fatalf("turn 2 serves %q, want the corrected version", body2)
	}
}

// servedBody resolves a rewritten link back to the bytes it serves.
func servedBody(t *testing.T, d *daemon, rewritten string) string {
	t.Helper()
	i := strings.Index(rewritten, "ref=")
	if i < 0 {
		t.Fatalf("no capability ref in %q", rewritten)
	}
	tok := rewritten[i+len("ref="):]
	if j := strings.IndexAny(tok, "&)"); j >= 0 {
		tok = tok[:j]
	}
	d.fileTokensMu.Lock()
	ref, ok := d.fileTokens[tok]
	d.fileTokensMu.Unlock()
	if !ok {
		t.Fatalf("token %q not in the index", tok)
	}
	data, err := os.ReadFile(sessfiles.Open(ref.sk, ref.klaxID).Path(ref.stored))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A fresh Store (a restart) resolves the same link.
func TestRewriteOutboundResolvesAfterRestart(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	cwd := t.TempDir()
	src := filepath.Join(cwd, "report.csv")
	if err := os.WriteFile(src, []byte("a,b\n1,2\n"), 0600); err != nil {
		t.Fatal(err)
	}

	newDaemon := func(klaxID string) *daemon {
		d := newTestDeliveryDaemon(&fakeTransport{})
		one := &session.Session{KlaxID: klaxID, Name: "one", CWD: cwd, Active: true}
		d.store = &session.Store{Chats: map[string]*session.ChatSessions{"tg:1": {Sessions: []*session.Session{one}}}, Scope: map[string]*session.ScopeDefaults{}}
		d.runners = make(map[runnerKey]*sessionRunner)
		d.uiHub = newUIHub()
		return d
	}

	md := "see [report](report.csv)"
	first, _ := newDaemon("lOGezVsS").rewriteOutboundForUI("tg:1", "lOGezVsS", 1, md)
	if !strings.Contains(first, "/api/file?ref=") {
		t.Fatalf("first render must publish the file: %q", first)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}

	second, _ := newDaemon("lOGezVsS").rewriteOutboundForUI("tg:1", "lOGezVsS", 1, md)
	if second != first {
		t.Fatalf("after restart the link changed:\n first=%q\nsecond=%q", first, second)
	}
}

// A link to what is not a file stays text and is not read: a pipe would hold the build forever.
func TestLinkToPipeStaysText(t *testing.T) {
	d, klaxID := newReadModelDaemon(t)
	cwd := t.TempDir()
	d.store.UpdateSession("user:alice", klaxID, func(s *session.Session) { s.CWD = cwd })
	if err := syscall.Mkfifo(filepath.Join(cwd, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan string)
	go func() {
		out, _ := d.rewriteOutboundForUI("user:alice", klaxID, 1, "see [pipe](pipe) in [dir](.)")
		done <- out
	}()
	select {
	case out := <-done:
		if out != "see pipe in dir" {
			t.Fatalf("text = %q", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the build waits for the pipe")
	}
}

// A large linked file is stored aside: the build does not wait, the answer stops before the link and
// goes on in the build after the file is stored.
func TestLargeLinkedFileIsStoredAside(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores file modes")
	}
	f := newSyncFixture(t)
	key := uiUnreadKey{sk: "user:alice", klaxID: f.klaxID}
	cwd := t.TempDir()
	f.d.store.UpdateSession(key.sk, key.klaxID, func(s *session.Session) { s.CWD = cwd })
	large := func(name string, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(cwd, name)
		if err := errors.Join(os.WriteFile(path, nil, 0600), os.Truncate(path, maxInlineFile+1), os.Chmod(path, mode)); err != nil {
			t.Fatal(err)
		}
	}
	build := func() uiTurn {
		t.Helper()
		if _, err := history.Load("claude", "s1"); err != nil {
			t.Fatal(err)
		}
		model, ok := f.d.readModelBuild(key.sk, f.d.store.Get(key.sk, key.klaxID))
		if !ok || len(model.rows) == 0 {
			t.Fatalf("rows = %+v, %v", model.rows, ok)
		}
		return model.rows[len(model.rows)-1]
	}
	stored := func() uiTurn {
		t.Helper()
		for until := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			f.d.uiHub.rmMu.Lock()
			storing := slices.Contains(slices.Collect(maps.Values(f.d.uiHub.aside)), linksStoring)
			f.d.uiHub.rmMu.Unlock()
			if !storing {
				return build()
			}
			if time.Now().After(until) {
				t.Fatal("the file is still being stored")
			}
		}
	}

	large("big.bin", 0600)
	f.write("s1", "u:question", "first", "see [big](big.bin)", "last")
	f.d.uiHub.asideMu.Lock() // the file waits for another one
	for range 2 {
		// The turn is over: it goes on without anything to stop.
		if row := build(); row.State != "run" || !row.Storing || len(row.Blocks) != 1 || row.Blocks[0].Text != "first" {
			t.Fatalf("while the file is stored: %+v", row)
		}
		// Meanwhile a pipe takes the path of the original.
		path := filepath.Join(cwd, "big.bin")
		os.Remove(path)
		if err := syscall.Mkfifo(path, 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.d.uiHub.asideMu.Unlock()
	if row := stored(); row.State != "done" || row.Storing || len(row.Blocks) != 3 || !strings.Contains(row.Blocks[1].Text, "[big](/api/file?ref=") || row.Blocks[2].Text != "last" {
		t.Fatalf("once it is stored: %+v", row)
	}
	blobs, err := filepath.Glob(f.d.sessionStore(key.sk, key.klaxID).Path("out-*-big.bin"))
	if err != nil || len(blobs) != 1 {
		t.Fatalf("stored files = %q, %v", blobs, err)
	}
	if fi, err := os.Stat(blobs[0]); err != nil || fi.Size() != maxInlineFile+1 {
		t.Fatalf("stored file: %v, %v", fi, err)
	}

	large("closed.bin", 0)
	f.write("s1", "u:question", "see [closed](closed.bin)")
	build()
	if row := stored(); row.State != "done" || len(row.Blocks) != 1 || row.Blocks[0].Text != "see closed" {
		t.Fatalf("a file that cannot be read: %+v", row)
	}

	// Not even the failure can be recorded: the answer is still shown.
	large("unrecorded.bin", 0)
	dir := filepath.Dir(filepath.Dir(f.d.sessionStore(key.sk, key.klaxID).Path("x")))
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0700) })
	f.write("s1", "u:question", "see [unrecorded](unrecorded.bin)")
	build()
	if row := stored(); row.State != "done" || len(row.Blocks) != 1 || row.Blocks[0].Text != "see unrecorded" {
		t.Fatalf("a failure that cannot be recorded: %+v", row)
	}
}
