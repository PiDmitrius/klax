package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/timing"
)

func TestSPARequestPolicy(t *testing.T) {
	s := &uiServer{d: &daemon{cfg: &config.Config{}}}
	w := httptest.NewRecorder()
	s.handleSPA(w, httptest.NewRequest("GET", "/", nil))
	match := regexp.MustCompile(`<script id="request-policy" type="application/json">(.*?)</script>`).FindSubmatch(w.Body.Bytes())
	if len(match) != 2 {
		t.Fatal("missing request policy in the SPA shell")
	}
	var policy map[string]int64
	if err := json.Unmarshal(match[1], &policy); err != nil {
		t.Fatal(err)
	}
	if policy["request_ms"] != timing.RequestTimeout.Milliseconds() ||
		policy["retry_min_ms"] != timing.RetryMin.Milliseconds() ||
		policy["retry_max_ms"] != timing.RetryMax.Milliseconds() ||
		policy["sync_ms"] != uiSyncInterval.Milliseconds() {
		t.Fatalf("browser policy differs from the server: %v", policy)
	}
	if uiPollHold >= timing.PollTimeout {
		t.Fatal("the held poll leaves no time to receive the response")
	}
}

// What only a phone or a browser itself reads in the shell. The links are relative: a proxy may serve the page under a path.
func TestSPAShell(t *testing.T) {
	for _, want := range []string{
		`rel="apple-touch-icon" sizes="180x180" href="./apple-touch-icon-180-v7.png"`,
		`rel="manifest" href="./manifest.webmanifest"`,
		`viewport-fit=cover`,
	} {
		if !strings.Contains(string(spaHTML), want) {
			t.Errorf("the shell has no %s", want)
		}
	}
}

// A browser that has the page asks for its parts again and is sent only what has changed. A proxy
// that compresses them makes the tag weak.
func TestPageIsSentOnce(t *testing.T) {
	cfg := &config.Config{}
	h := (&uiServer{d: &daemon{cfg: cfg}}).routes()
	get := func(path, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	shell := get("/", "").Header().Get("ETag")
	for _, path := range []string{"/", "/app.js", "/app.css", "/manifest.webmanifest"} {
		first := get(path, "")
		tag := first.Header().Get("ETag")
		if first.Code != http.StatusOK || first.Body.Len() == 0 || tag == "" {
			t.Fatalf("%s: code %d, %d bytes, tag %q", path, first.Code, first.Body.Len(), tag)
		}
		for _, known := range []string{tag, "W/" + tag} {
			if again := get(path, known); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
				t.Fatalf("%s with %s: code %d, %d bytes", path, known, again.Code, again.Body.Len())
			}
		}
	}
	cfg.UITitle = "other"
	if renamed := get("/", shell); renamed.Code != http.StatusOK {
		t.Fatalf("a changed page: code %d", renamed.Code)
	}
}

// serveModule serves an embedded ES module with the right MIME and rejects traversal /
// missing files; handleSPA dispatches static assets to it without needing auth or a daemon.
func TestServeModule(t *testing.T) {
	s := &uiServer{}
	for _, path := range []string{"/model.js", "/app.css"} {
		rec := httptest.NewRecorder()
		s.serveModule(rec, httptest.NewRequest("GET", path, nil), path)
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("%s cache-control=%q", path, got)
		}
	}

	rec := httptest.NewRecorder()
	s.serveModule(rec, httptest.NewRequest("GET", "/model.js", nil), "/model.js")
	if rec.Code != 200 {
		t.Fatalf("model.js: code %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("model.js content-type %q", ct)
	}
	if !strings.Contains(rec.Body.String(), "TurnModel") {
		t.Fatal("model.js body missing TurnModel")
	}

	rec = httptest.NewRecorder()
	s.serveModule(rec, httptest.NewRequest("GET", "/apple-touch-icon-180-v7.png", nil), "/apple-touch-icon-180-v7.png")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("app icon: code %d, content-type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if body := rec.Body.Bytes(); len(body) < 24 || !bytes.Equal(body[:8], []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("app icon body is not a PNG")
	}

	rec = httptest.NewRecorder()
	s.serveModule(rec, httptest.NewRequest("GET", "/nope.js", nil), "/nope.js")
	if rec.Code != 404 {
		t.Fatalf("missing module should 404, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	s.serveModule(rec, httptest.NewRequest("GET", "/x", nil), "/sub/x.js")
	if rec.Code != 404 {
		t.Fatalf("path with a slash (traversal) should 404, got %d", rec.Code)
	}

	// handleSPA dispatches a .js path to serveModule (no daemon/auth needed for assets).
	rec = httptest.NewRecorder()
	s.handleSPA(rec, httptest.NewRequest("GET", "/render.js", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "renderModel") {
		t.Fatalf("handleSPA /render.js: code %d", rec.Code)
	}
}
