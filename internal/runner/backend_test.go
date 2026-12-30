package runner

import (
	"os"
	"path/filepath"
	"testing"
)

// A session's file is found by its id alone, wherever the backend put it, and found again when it
// is moved, removed or written later.
func TestSessionFileIsFoundByID(t *testing.T) {
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	for _, tc := range []struct{ backend, first, second string }{
		{"claude", ".claude/projects/-work-a/" + id + ".jsonl", ".claude/projects/-work-b/" + id + ".jsonl"},
		{"codex", ".codex/sessions/2026/09/30/rollout-2026-09-30T10-00-00-" + id + ".jsonl", ".codex/sessions/2026/10/01/rollout-2026-10-01T10-00-00-" + id + ".jsonl"},
	} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		first, second := filepath.Join(home, tc.first), filepath.Join(home, tc.second)
		for _, p := range []string{first, second} {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		want := func(step, path string) {
			t.Helper()
			if got := SessionFile(tc.backend, id); got != path {
				t.Fatalf("%s, %s: file %q, want %q", tc.backend, step, got, path)
			}
		}
		want("not written yet", "")
		if err := os.WriteFile(first, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		want("written", first)
		if err := os.Rename(first, second); err != nil {
			t.Fatal(err)
		}
		want("moved", second)
		if err := os.Remove(second); err != nil {
			t.Fatal(err)
		}
		want("removed", "")
	}
	if got := SessionFile("claude", ""); got != "" {
		t.Fatalf("a session without an id has file %q", got)
	}
}
