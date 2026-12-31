package main

import (
	"os"
	"strings"
	"testing"
)

// TestMain isolates every cmd/klax test from the real klax data dir. The durable
// session store (sessfiles) resolves its root from KLAX_DATA_DIR, so without this a
// test that enqueues would write under the user's real ~/.local/share/klax and
// could collide with a running daemon.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "klax-test-data-*")
	if err != nil {
		panic(err)
	}
	os.Setenv("KLAX_DATA_DIR", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestCommandDoesNotRunWithAWordItWouldIgnore(t *testing.T) {
	for line, want := range map[string]bool{
		"": false, "update": true, "update --help": false, "uninstall --help": false, "stop now": false,
		"start": true, "start --foreground": true, "start --help": false, "start --foreground --help": false,
		"fallback": true, "fallback v0.9.30": true, "fallback --help": false, "fallback v0.9.30 --help": false,
	} {
		if got := understood(strings.Fields(line)); got != want {
			t.Errorf("klax %s: understood %v, want %v", line, got, want)
		}
	}
}
