package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBumpPatchPreservesSourceAndMode(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "cmd", "klax", "main.go")
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source.go")
	const source = "package main\n\nconst version = \"1.2.9\"\nconst local = true\n"
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	version, err := bumpPatchTo(dir, io.Discard)
	if err != nil || version != "1.2.10" {
		t.Fatalf("bump = %q, %v", version, err)
	}
	if got, err := os.Readlink(link); err != nil || got != path {
		t.Fatalf("link = %q, %v", got, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != strings.Replace(source, "1.2.9", version, 1) {
		t.Fatalf("source = %q, %v", got, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("source mode: %v, %v", info, err)
	}
}

// A release older than the data format would drop session ids on its first save.
func TestOlderReleasesDoNotReadCurrentData(t *testing.T) {
	for tag, want := range map[string]bool{"v0.8.10": false, "v0.7.453": false, "v0.9.0": true, "v0.9.12": true, "v1.0.0": true} {
		if got := readsCurrentData(tag); got != want {
			t.Fatalf("readsCurrentData(%s) = %v, want %v", tag, got, want)
		}
	}
}

// The web UI and the messengers show only the message of a failed update.
func TestFailedInstallSaysWhy(t *testing.T) {
	for script, want := range map[string]string{
		"echo installing; echo 'disk full' >&2; exit 1": "install failed: exit status 1: disk full",
		"exit 1": "install failed: exit status 1",
	} {
		bin := filepath.Join(t.TempDir(), "klax")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
		if res := performArtifactInstall(context.Background(), bin, "9.9.9", io.Discard); res.OK || res.Message != want {
			t.Errorf("%s: %+v, want %q", script, res, want)
		}
	}
}

type releaseDownloadProbe struct{ calls int }

func (p *releaseDownloadProbe) RoundTrip(*http.Request) (*http.Response, error) {
	p.calls++
	return nil, errors.New("download probe")
}

func TestReleaseUpdateRejectsOlderDataFormatBeforeDownload(t *testing.T) {
	probe := &releaseDownloadProbe{}
	prior := downloadClient
	downloadClient = &http.Client{Transport: probe}
	t.Cleanup(func() { downloadClient = prior })
	for _, tag := range []string{"v0.8.10", "v0.7.453"} {
		res := performReleaseUpdate(context.Background(), tag, io.Discard)
		if res.OK || !strings.Contains(res.Message, "cannot read the current data") {
			t.Fatalf("performReleaseUpdate(%q) = %+v", tag, res)
		}
	}
	if probe.calls != 0 {
		t.Fatalf("older releases reached the download path: %d requests", probe.calls)
	}
	res := performReleaseUpdate(context.Background(), "v0.9.0", io.Discard)
	if probe.calls != 1 || !strings.Contains(res.Message, "download probe") {
		t.Fatalf("a supported release did not reach the download path: %+v, requests=%d", res, probe.calls)
	}
}
