package session

import (
	"os"
	"path/filepath"
	"testing"
)

// A position that could not be saved is not taken for a saved one.
func TestPositionIsSavedAfterAFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KLAX_DATA_DIR", dir)
	obstacle := filepath.Join(dir, "state.json")
	if err := os.MkdirAll(filepath.Join(obstacle, "in the way"), 0700); err != nil {
		t.Fatal(err)
	}
	s := LoadState()
	if err := s.SetPosition("vk:7", "12"); err == nil {
		t.Fatal("the failure is not reported")
	}
	if err := os.RemoveAll(obstacle); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPosition("vk:7", "12"); err != nil {
		t.Fatal(err)
	}
	if got := LoadState(); got.Position("vk:7") != "12" || got.Position("vk:8") != "" {
		t.Fatalf("saved positions: %v", got.Positions)
	}
}
