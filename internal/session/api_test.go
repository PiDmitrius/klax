package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

func TestMutationsThatCannotBeSavedAreUndone(t *testing.T) {
	s := openStore(t)
	s.New("user:test", "first", "/work", ScopeDefaults{RunSettings: RunSettings{Backend: "codex"}})
	s.New("user:test", "second", "/work", ScopeDefaults{})
	if err := errors.Join(s.Save(), os.Remove(s.path), os.Mkdir(s.path, 0700)); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(s)
	for name, change := range map[string]func() error{
		"add": func() error {
			_, err := s.AddPersisted("user:test", func(def *ScopeDefaults) (*Session, error) {
				def.Backend = "claude"
				return &Session{Name: "uncommitted"}, nil
			})
			return err
		},
		"ensure": func() error { return s.Ensure("user:new", "uncommitted", "/work", ScopeDefaults{}) },
		"switch": func() error { _, err := s.Switch("user:test", 0); return err },
		"template": func() error {
			return s.UpdateScopeDefaults("user:test", func(def *ScopeDefaults) { def.CWD = "/other" })
		},
	} {
		if err := change(); err == nil {
			t.Fatalf("%s: expected save failure", name)
		}
		if after, _ := json.Marshal(s); !bytes.Equal(before, after) {
			t.Fatalf("%s: failed save changed the store: %s -> %s", name, before, after)
		}
	}
}

func TestClosePersistedUsesIdentityAfterOrderChanges(t *testing.T) {
	s := openStore(t)
	first := s.New("user:test", "first", "/work", ScopeDefaults{})
	second := s.New("user:test", "second", "/work", ScopeDefaults{})
	if _, err := s.ReorderPersisted("user:test", []string{second.KlaxID, first.KlaxID}); err != nil {
		t.Fatal(err)
	}
	if err := s.ClosePersisted("user:test", first.KlaxID); err != nil {
		t.Fatal(err)
	}
	if s.Get("user:test", second.KlaxID) == nil || s.Get("user:test", first.KlaxID) != nil {
		t.Fatal("wrong identity deleted")
	}
}
