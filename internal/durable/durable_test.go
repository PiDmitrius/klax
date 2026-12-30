package durable

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestWriteFileKeepsOldFileOnFailure(t *testing.T) {
	const env = "KLAX_DURABLE_FAIL_TEST"
	if path := os.Getenv(env); path != "" {
		signal.Ignore(syscall.SIGXFSZ)
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 16, Max: 16}); err != nil {
			t.Fatal(err)
		}
		if err := WriteFile(path, []byte(strings.Repeat("NEW", 32)), 0600); err == nil {
			t.Fatal("write succeeded beyond the file-size limit")
		}
		return
	}
	path := filepath.Join(t.TempDir(), "file")
	check := func(want string, mode os.FileMode) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("file = %q, %v, want %q", data, err, want)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != mode {
			t.Fatalf("mode = %v, %v, want %v", info, err, mode)
		}
		if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
			t.Fatalf("staging files left: %v, %v", entries, err)
		}
	}
	if err := WriteFile(path, []byte("OLD"), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWriteFileKeepsOldFileOnFailure$")
	cmd.Env = append(os.Environ(), env+"="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("write-failure subprocess: %v\n%s", err, out)
	}
	check("OLD", 0755)
	if err := WriteFile(path, []byte("NEW"), 0600); err != nil {
		t.Fatal(err)
	}
	check("NEW", 0600)
}

func TestWriteFileRemovesWhatAKilledWriteLeft(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		t.Helper()
		if err := WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".config.json.tmp-1", ".config.json-mine", ".state.json.tmp-1"} {
		write(name)
	}
	write("config.json")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{".config.json-mine", ".state.json.tmp-1", "config.json"}; !slices.Equal(names, want) {
		t.Fatalf("files = %q, want %q", names, want)
	}
}

func TestWriteFileCreatesDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b", "file")
	if err := WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("directory: %v, %v", info, err)
	}
}
