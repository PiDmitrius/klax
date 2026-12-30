package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveKeepsLinkedConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KLAX_CONFIG_DIR", dir)
	target := filepath.Join(t.TempDir(), "klax.json")
	if err := os.WriteFile(target, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := Save(&Config{DefaultCWD: "/work"}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("link = %q, %v", got, err)
	}
	if c, err := Load(); err != nil || c.DefaultCWD != "/work" {
		t.Fatalf("config = %+v, %v", c, err)
	}
}
