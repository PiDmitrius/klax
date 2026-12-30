package sessfiles

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/PiDmitrius/klax/internal/session"
)

// writeTwice gives a turn two files of one name, holding "1" and "2".
func writeTwice(t *testing.T, s *Store, turn int64, name string) (stored []string) {
	t.Helper()
	for i, data := range []string{"1", "2"} {
		blob, err := s.WriteFile(turn, i+1, name, strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		stored = append(stored, blob)
	}
	return stored
}

// A turn's files are named <turnSeq>-<NN>-name; duplicate names within one turn
// get distinct indices (no collision), and the bytes land.
func TestTurnFileNamesAndBytes(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	s := Open("user:alice", "s1719500000")
	names := writeTwice(t, s, 42, "image.png")
	want := []string{"000042-01-image.png", "000042-02-image.png"}
	if len(names) != 2 || names[0] != want[0] || names[1] != want[1] {
		t.Fatalf("names = %v, want %v", names, want)
	}
	if b, _ := os.ReadFile(s.Path(want[1])); string(b) != "2" {
		t.Fatalf("content = %q, want 2", b)
	}
}

// Re-writing the same (turnSeq, idx, name) slot is a no-op (idempotent replay):
// same stored name, no error, original bytes intact.
func TestWriteFileIdempotentReplay(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	s := Open("user:alice", "s7")
	n1, err := s.WriteFile(3, 1, "doc.pdf", bytes.NewReader([]byte("orig")))
	if err != nil {
		t.Fatal(err)
	}
	n2, err := s.WriteFile(3, 1, "doc.pdf", bytes.NewReader([]byte("REPLAY")))
	if err != nil || n2 != n1 {
		t.Fatalf("replay name = %q (err %v), want %q", n2, err, n1)
	}
	if b, _ := os.ReadFile(s.Path(n1)); string(b) != "orig" {
		t.Fatalf("idempotent write clobbered bytes: %q", b)
	}
}

// Materialize gives the agent clean names (prefix stripped), disambiguates a
// within-turn clash, resolves to the durable bytes, and is a real copy (the
// run-view realpath stays in the run dir, not the internal store).
func TestMaterializeCleanNamesAndCollision(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	s := Open("user:alice", "s42")
	names := writeTwice(t, s, 5, "shot.png")
	run := filepath.Join(t.TempDir(), "klax-attach-x")
	paths, err := s.Materialize(names, run)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || filepath.Base(paths[0]) != "shot.png" || filepath.Base(paths[1]) != "shot-2.png" {
		t.Fatalf("clean view = %v, want [shot.png shot-2.png]", paths)
	}
	if c, _ := os.ReadFile(paths[1]); string(c) != "2" {
		t.Fatalf("clean view content = %q, want 2", c)
	}
	if fi, err := os.Lstat(paths[0]); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("run-view must be a real file, not a symlink (mode %v, err %v)", fi.Mode(), err)
	}
}

// keyDir is filesystem-safe and injective: keys that a char-replacement sanitizer
// would collide ("a:b" vs "a/b") map to distinct dirs, and none leaks a separator.
func TestKeyDirSafeAndInjective(t *testing.T) {
	for _, k := range []string{"user:alice", "tg:123/x", `mx:\weird`, "a:b", "a/b"} {
		if strings.ContainsAny(session.KeyDir(k), "/:\\") {
			t.Fatalf("keyDir(%q)=%q leaked a path separator", k, session.KeyDir(k))
		}
	}
	if session.KeyDir("a:b") == session.KeyDir("a/b") {
		t.Fatalf("keyDir not injective: a:b and a/b collide")
	}
	if !strings.HasSuffix(session.KeyDir("user:alice"), base64.RawURLEncoding.EncodeToString([]byte("user:alice"))) {
		t.Fatalf("keyDir should end with the lossless base64url of the key")
	}
}

func TestRemove(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	s := Open("user:alice", "s7")
	if _, err := s.WriteFile(1, 1, "a.txt", bytes.NewReader([]byte("x"))); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.dir); err != nil {
		t.Fatalf("work dir should exist after a write: %v", err)
	}
	if err := s.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
		t.Fatalf("work dir should be gone after Remove")
	}
}

func TestSanitizeTraversalAndControl(t *testing.T) {
	for in, want := range map[string]string{
		"../../etc/passwd": "passwd",
		`a\b\c.png`:        "c.png",
		"  spaced.txt  ":   "spaced.txt",
		"":                 "attachment",
		"..":               "attachment",
		"ok\x07bell.png":   "okbell.png",
	} {
		if got := Sanitize(in); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

// A file system takes 255 bytes for a name, and the prefix of a stored one is a part of them.
func TestLongNamesAreStored(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	s := Open("user:alice", "long")
	for name, ext := range map[string]string{
		strings.Repeat("я", 300) + ".pdf":   ".pdf",
		"№. " + strings.Repeat("a", 300):    "a",
		strings.Repeat("я", 109):            "я",
		strings.Repeat("文", 100) + ".jsonl": ".jsonl",
	} {
		_, files, _, _, err := s.Enqueue(Incoming{ChatID: "tg:1", Text: "hi", Files: []NamedReader{nr(name, "data")}})
		if err != nil {
			t.Fatalf("%d bytes: %v", len(name), err)
		}
		if got := DisplayName(files[0]); len(got) > maxNameBytes || len(got) < maxNameBytes-3 || !utf8.ValidString(got) || !strings.HasSuffix(got, ext) {
			t.Fatalf("%d bytes are stored as %q, %d bytes", len(name), got, len(got))
		}
	}
	sent, err := os.Create(filepath.Join(t.TempDir(), strings.Repeat("a", 255)))
	if err != nil {
		t.Fatal(err)
	}
	defer sent.Close()
	if _, _, err := s.Adopt(sent); err != nil {
		t.Fatalf("a file of the agent: %v", err)
	}
}

func TestDisplayNameStripsDurablePrefixes(t *testing.T) {
	for in, want := range map[string]string{
		"000042-01-photo.png":                          "photo.png",
		"out-c4b7c07d01f151fbfc0e52d9bedbf2c8-plan.md": "plan.md",
		"plain.txt": "plain.txt",
	} {
		if got := DisplayName(in); got != want {
			t.Errorf("DisplayName(%q) = %q, want %q", in, got, want)
		}
	}
}
