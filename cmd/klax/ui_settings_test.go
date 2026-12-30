package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PiDmitrius/klax/internal/session"
)

// validate checks a patch against cur the way changeSettings and createSession do.
func validate(d *daemon, cur *session.Session, backend string, busy bool, p settingsPatch) (resolvedPatch, error) {
	r, err := resolvePatch(p)
	if err == nil {
		err = d.checkPatch(&r, cur, backend, busy)
	}
	return r, err
}

func TestPatchLocksCWDAfterFirstMessage(t *testing.T) {
	newCWD := t.TempDir()
	cur := &session.Session{CWD: t.TempDir(), Messages: 1}

	_, err := validate(&daemon{}, cur, "claude", false, settingsPatch{CWD: &newCWD})

	uerr, ok := err.(*uiErr)
	if !ok || uerr == nil {
		t.Fatalf("err = %v, want a *uiErr conflict (cwd locked like backend)", err)
	}
	if uerr.status != 409 {
		t.Fatalf("status = %d, want 409 Conflict", uerr.status)
	}
}

func TestPatchAllowsCWDBeforeFirstMessage(t *testing.T) {
	newCWD := t.TempDir()
	cur := &session.Session{CWD: t.TempDir(), Messages: 0}

	r, err := validate(&daemon{}, cur, "claude", false, settingsPatch{CWD: &newCWD})

	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if r.cwd != newCWD {
		t.Fatalf("resolved cwd = %q, want %q", r.cwd, newCWD)
	}
}

// The cwd lock is checked against the stored session at the moment of the change.
func TestChangeSettingsRejectsCWDOnceMessagesStarted(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:test"
	sk := d.sessionKey(chatID)
	sess := addSession(d.store, sk, "default", t.TempDir(), d.fallbackScopeDefaults())
	d.store.UpdateSession(sk, sess.KlaxID, func(s *session.Session) { s.Messages = 1 })

	newCWD := t.TempDir()
	_, err := d.changeSettings(sk, sess.KlaxID, settingsPatch{CWD: &newCWD}, false)

	uerr, ok := err.(*uiErr)
	if !ok || uerr.status != 409 {
		t.Fatalf("err = %v, want a 409 *uiErr conflict", err)
	}
	if got := d.store.Get(sk, sess.KlaxID).CWD; got == newCWD {
		t.Fatal("cwd must not have been applied once Messages > 0")
	}
}

// A message on its way into the queue makes the session busy, so a change of settings waits for it.
func TestSettingsWaitForAMessageBeingAccepted(t *testing.T) {
	d := newTestDaemon(t)
	const sk = "tg:1"
	d.ensureSession(sk, sk)
	sess := d.store.Active(sk)
	sr := d.getRunner(sk, sess.KlaxID)
	sr.acceptMu.Lock()
	changed := make(chan error, 1)
	go func() {
		_, err := d.changeSettings(sk, sess.KlaxID, settingsPatch{Think: str2("high")}, true)
		changed <- err
	}()
	select {
	case err := <-changed:
		t.Fatalf("changed under a message being accepted: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	sr.mu.Lock()
	sr.queue = []queuedMsg{{turnSeq: 1}}
	sr.mu.Unlock()
	sr.acceptMu.Unlock()
	var refused *uiErr
	if err := <-changed; !errors.As(err, &refused) || refused.code != "session-busy" {
		t.Fatalf("err = %v, want session-busy", err)
	}
	if sess, def := d.store.Active(sk), d.scopeDefaults(sk); sess.Think != "" || def.Think != "" {
		t.Fatalf("a refused change is applied: session %+v, template %+v", sess, def)
	}
}

func TestSettingsOfAnUnknownSessionAreNotFound(t *testing.T) {
	d := newTestDaemon(t)
	cwd := t.TempDir()
	if _, err := d.changeSettings("tg:test", "unknown", settingsPatch{CWD: &cwd}, false); err != session.ErrSessionNotFound {
		t.Fatalf("err = %v, want session.ErrSessionNotFound (reported as session-not-found)", err)
	}
}

// A session that vanishes during a settings change is reported as session-not-found, like any
// other request for an unknown session.
func TestSettingsFailReportsVanishedSession(t *testing.T) {
	w := httptest.NewRecorder()
	settingsFail(w, session.ErrSessionNotFound)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `"code":"session-not-found"`) {
		t.Fatalf("settingsFail = %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	settingsFail(w, &uiErr{status: http.StatusConflict, code: "session-busy", msg: "busy"})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"session-busy"`) {
		t.Fatalf("settingsFail = %d %s", w.Code, w.Body.String())
	}
}

// createSession replaces the whole template of the chat: a /cwd default already there must survive
// a new session that names no cwd.
func TestCreateSessionPreservesExistingCWDDefault(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:test"
	sk := d.sessionKey(chatID)
	existingCWD := t.TempDir()
	d.store.UpdateScopeDefaults(sk, func(def *session.ScopeDefaults) { def.CWD = existingCWD })

	sess, err := d.createSession(sk, chatID, settingsPatch{})
	if err != nil {
		t.Fatalf("createSession: %v", err)
	}
	if sess.CWD != existingCWD {
		t.Fatalf("new session CWD = %q, want the existing /cwd default %q", sess.CWD, existingCWD)
	}
	if got := d.scopeDefaults(sk).CWD; got != existingCWD {
		t.Fatalf("scope defaults CWD after atomic create = %q, want it preserved as %q", got, existingCWD)
	}
}

func TestCreateSessionKeepsCWDFromConfigDynamic(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:test"
	sk := d.sessionKey(chatID)
	for range 2 {
		d.cfg.DefaultCWD = t.TempDir()
		sess, err := d.createSession(sk, chatID, settingsPatch{})
		if err != nil || sess.CWD != d.cfg.DefaultCWD || d.scopeDefaults(sk).CWD != "" {
			t.Fatalf("create = %+v, defaults = %+v, err = %v", sess, d.scopeDefaults(sk), err)
		}
	}
	explicit := t.TempDir()
	sess, err := d.createSession(sk, chatID, settingsPatch{CWD: &explicit})
	if err != nil || sess.CWD != explicit || d.scopeDefaults(sk).CWD != explicit {
		t.Fatalf("explicit cwd create = %+v, defaults = %+v, err = %v", sess, d.scopeDefaults(sk), err)
	}
}

// A group is a view label, not a run parameter: it may be changed at any time, including while the
// session is answering. Every field that DOES affect the run must stay refused meanwhile — the two
// halves of that rule are asserted together so neither can drift.
func TestPatchTreatsGroupsAsFreeWhileBusy(t *testing.T) {
	cur := &session.Session{CWD: t.TempDir(), Messages: 1, Groups: []string{"work"}}
	groups := []string{"work", "klax"}

	r, err := validate(&daemon{}, cur, "claude", true, settingsPatch{Groups: &groups})
	if err != nil {
		t.Fatalf("groups rejected while busy: %v", err)
	}
	if len(r.groups) != 2 || r.groups[0] != "work" || r.groups[1] != "klax" {
		t.Fatalf("resolved groups = %v, want [work klax]", r.groups)
	}

	str := func(s string) *string { return &s }
	runAffecting := map[string]settingsPatch{
		"backend": {Backend: str("codex")},
		"model":   {ModelRequested: str("")},
		"think":   {Think: str("")},
		"cwd":     {CWD: str(t.TempDir())},
	}
	cur.Messages = 0 // otherwise the cwd is refused for being locked
	for name, patch := range runAffecting {
		if _, err := validate(&daemon{}, cur, "claude", true, patch); err == nil {
			t.Fatalf("%s was accepted while busy — only groups and name are free", name)
		}
	}
}

// The field is a whole-set replacement, so an explicit empty slice CLEARS every group. A nil pointer
// (the field absent from the patch) must leave the stored set alone.
func TestPatchClearsGroupsOnExplicitEmptySet(t *testing.T) {
	cur := &session.Session{CWD: t.TempDir(), Groups: []string{"work", "klax"}}
	empty := []string{}

	r, err := validate(&daemon{}, cur, "claude", false, settingsPatch{Groups: &empty})
	if err != nil {
		t.Fatalf("empty group set rejected: %v", err)
	}
	r.apply(cur)
	if len(cur.Groups) != 0 {
		t.Fatalf("groups = %v, want cleared", cur.Groups)
	}

	cur.Groups = []string{"work"}
	r, err = validate(&daemon{}, cur, "claude", false, settingsPatch{Name: str2("renamed")})
	if err != nil {
		t.Fatalf("name patch rejected: %v", err)
	}
	r.apply(cur)
	if len(cur.Groups) != 1 || cur.Groups[0] != "work" {
		t.Fatalf("groups = %v, want untouched by an unrelated patch", cur.Groups)
	}
}

// A name that would make `#<group>` ambiguous against a session address or a computed view is a client
// error, not a silently ignored value.
func TestPatchRejectsAmbiguousGroupName(t *testing.T) {
	cur := &session.Session{CWD: t.TempDir()}
	for _, bad := range []string{"is:unread", "a/b", "a#b", "*"} {
		groups := []string{bad}
		_, err := validate(&daemon{}, cur, "claude", false, settingsPatch{Groups: &groups})
		uerr, ok := err.(*uiErr)
		if !ok || uerr == nil {
			t.Fatalf("group %q: err = %v, want a *uiErr", bad, err)
		}
		if uerr.status != http.StatusBadRequest {
			t.Fatalf("group %q: status = %d, want 400", bad, uerr.status)
		}
	}
}

func str2(s string) *string { return &s }
