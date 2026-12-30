package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/session"
)

func TestDeleteInactiveSessions(t *testing.T) {
	const sk = "tg:1"
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	st, err := session.LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	addSession(st, sk, "one", "/tmp", session.ScopeDefaults{})
	addSession(st, sk, "two", "/tmp", session.ScopeDefaults{})
	addSession(st, sk, "three", "/tmp", session.ScopeDefaults{}) // newest is active

	sessions := st.SessionsFor(sk)
	if len(sessions) != 3 {
		t.Fatalf("setup: got %d sessions, want 3", len(sessions))
	}
	// First session is busy (has an in-flight run cancel handle): /nuke must
	// abort and delete it, not spare it.
	busyCreated := sessions[0].KlaxID
	// Second session is idle but has a leftover runner; deleting it must also
	// drop that runner.
	idleCreated := sessions[1].KlaxID
	activeCreated := sessions[2].KlaxID

	_, cancel := context.WithCancel(context.Background())
	cancelled := false
	d := &daemon{store: st, runners: make(map[runnerKey]*sessionRunner)}
	d.getRunner(sk, busyCreated).cancel = func() { cancelled = true; cancel() }
	d.getRunner(sk, idleCreated)

	deleted, aborted, err := d.deleteInactiveSessions(sk)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 2 {
		t.Fatalf("deleted = %d, want 2", deleted)
	}
	if aborted != 1 {
		t.Fatalf("aborted = %d, want 1", aborted)
	}
	if !cancelled {
		t.Fatal("busy session run was not cancelled")
	}

	remaining := st.SessionsFor(sk)
	if len(remaining) != 1 {
		t.Fatalf("remaining = %d sessions, want 1 (only the new active session)", len(remaining))
	}
	if !remaining[0].Active || remaining[0].KlaxID != activeCreated {
		t.Fatalf("surviving session = %+v, want the active one", remaining[0])
	}

	if _, ok := d.runners[runnerKey{sk: sk, klaxID: idleCreated}]; ok {
		t.Fatal("runner for deleted idle session was not dropped")
	}
	if _, ok := d.runners[runnerKey{sk: sk, klaxID: busyCreated}]; ok {
		t.Fatal("runner for nuked busy session was not dropped")
	}
}

// A session whose message was dequeued but whose run has not yet installed its
// cancel handle is "processing" with cancel == nil. /nuke must still recognise
// that as live work, flag the runner closing, and report it as aborted.
func TestAbortSessionDetectsProcessingAndFlagsClosing(t *testing.T) {
	const sk = "tg:1"
	st := &session.Store{
		Chats: make(map[string]*session.ChatSessions),
		Scope: make(map[string]*session.ScopeDefaults),
	}
	addSession(st, sk, "one", "/tmp", session.ScopeDefaults{})
	klaxID := st.SessionsFor(sk)[0].KlaxID

	d := &daemon{store: st, runners: make(map[runnerKey]*sessionRunner)}
	sr := d.getRunner(sk, klaxID)
	sr.processing = true // dequeued, cancel not set yet

	// Plain /abort cannot stop a run with no cancel handle yet, so it must not
	// claim it did — original IsBusy()-only behaviour, no closing side effect.
	if d.abortSession(sk, klaxID, false) {
		t.Fatal("/abort must not report work for a run with no cancel handle yet")
	}
	sr.mu.Lock()
	flaggedByAbort := sr.closing
	sr.mu.Unlock()
	if flaggedByAbort {
		t.Fatal("/abort must not flag the runner closing")
	}

	// /nuke (closing=true) must recognise the processing run, flag it closing so
	// the starting run bails, and report it as aborted.
	if !d.abortSession(sk, klaxID, true) {
		t.Fatal("/nuke must report work for a processing session")
	}
	sr.mu.Lock()
	closing := sr.closing
	sr.mu.Unlock()
	if !closing {
		t.Fatal("closing flag was not set so a starting run would not bail")
	}
}

func TestNewSessionUsesUserDefaultCWD(t *testing.T) {
	userCWD, globalCWD := t.TempDir(), t.TempDir()
	for configured, want := range map[string]string{userCWD: userCWD, "/no/such/klax/cwd": globalCWD} {
		d := newTestDaemon(t)
		d.cfg.DefaultCWD = globalCWD
		d.cfg.Users = []config.UserIdentity{{ID: "alice", CWD: configured}}
		if sess, err := d.createSession("user:alice", "ui:alice", settingsPatch{}); err != nil || sess.CWD != want {
			t.Fatalf("user cwd %q: created %+v, %v; want cwd %q", configured, sess, err, want)
		}
	}
}

// The first session of a chat is configured like any other; one that is there is left alone.
func TestEnsureSessionConfiguresOnlyANewOne(t *testing.T) {
	d := newTestDaemon(t)
	userCWD, chosen := t.TempDir(), t.TempDir()
	d.cfg.Users = []config.UserIdentity{{ID: "alice", CWD: userCWD}}
	d.store.UpdateScopeDefaults("user:bob", func(def *session.ScopeDefaults) { def.CWD = chosen })
	for sk, want := range map[string]string{"user:alice": userCWD, "user:bob": chosen} {
		d.ensureSession("ui:"+strings.TrimPrefix(sk, "user:"), sk)
		sess := d.store.Active(sk)
		if sess == nil || sess.CWD != want {
			t.Fatalf("%s: first session = %+v, want cwd %q", sk, sess, want)
		}
	}
	first := d.store.Active("user:alice")
	d.store.UpdateSession("user:alice", first.KlaxID, func(sess *session.Session) { sess.CWD = "/tmp/custom-session" })
	d.ensureSession("ui:alice", "user:alice")
	if sess := d.store.Active("user:alice"); sess.KlaxID != first.KlaxID || sess.CWD != "/tmp/custom-session" {
		t.Fatalf("existing session changed: %+v", sess)
	}
}

// What only a menu shortcut stands for cannot be typed, with or without arguments.
func TestShortcutNamesCannotBeTyped(t *testing.T) {
	for _, shortcut := range []string{"/m_x", "/t_high", "/v_1_2_3", "/s1", "/d1"} {
		name, args := parseCommand(shortcut)
		if len(args) != 1 || !strings.Contains(name, " ") {
			t.Fatalf("%s = %q %q, want a name with a space and one argument", shortcut, name, args)
		}
		if typed, _ := parseCommand("/" + name); typed == name {
			t.Fatalf("%q can be typed", name)
		}
	}
}

func TestNormalizeCommandGroupAliases(t *testing.T) {
	tests := []struct {
		inCmd   string
		wantCmd string
		wantArg string
	}{
		{inCmd: "/group_on", wantCmd: "/groups", wantArg: "on"},
		{inCmd: "/group_off", wantCmd: "/groups", wantArg: "off"},
		{inCmd: "/groups_on", wantCmd: "/groups", wantArg: "on"},
		{inCmd: "/groups_off", wantCmd: "/groups", wantArg: "off"},
	}

	for _, tt := range tests {
		gotCmd, gotArgs := normalizeCommand(tt.inCmd, nil)
		if gotCmd != tt.wantCmd {
			t.Fatalf("%s normalized cmd = %q, want %q", tt.inCmd, gotCmd, tt.wantCmd)
		}
		if len(gotArgs) != 1 || gotArgs[0] != tt.wantArg {
			t.Fatalf("%s normalized args = %v, want [%q]", tt.inCmd, gotArgs, tt.wantArg)
		}
	}
}

func TestNormalizeCommandVerboseAliases(t *testing.T) {
	tests := []struct {
		inCmd   string
		wantCmd string
		wantArg string
	}{
		{inCmd: "/verbose_on", wantCmd: "/verbose", wantArg: "on"},
		{inCmd: "/verbose_off", wantCmd: "/verbose", wantArg: "off"},
	}

	for _, tt := range tests {
		gotCmd, gotArgs := normalizeCommand(tt.inCmd, nil)
		if gotCmd != tt.wantCmd {
			t.Fatalf("%s normalized cmd = %q, want %q", tt.inCmd, gotCmd, tt.wantCmd)
		}
		if len(gotArgs) != 1 || gotArgs[0] != tt.wantArg {
			t.Fatalf("%s normalized args = %v, want [%q]", tt.inCmd, gotArgs, tt.wantArg)
		}
	}
}

func TestNormalizeCommandAttachmentsAliases(t *testing.T) {
	for _, tt := range []struct {
		inCmd, wantArg string
	}{
		{inCmd: "/attachments_on", wantArg: "on"},
		{inCmd: "/attachments_off", wantArg: "off"},
		{inCmd: "/attachments_any", wantArg: "any"},
	} {
		gotCmd, gotArgs := normalizeCommand(tt.inCmd, nil)
		if gotCmd != "/attachments" || len(gotArgs) != 1 || gotArgs[0] != tt.wantArg {
			t.Fatalf("%s normalized to %q %v, want /attachments %s", tt.inCmd, gotCmd, gotArgs, tt.wantArg)
		}
	}
}

func TestAttachmentsAnyCommandPersistsMode(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "ym:0/0/group"
	sk := d.sessionKey(chatID)
	d.groupChats[chatID] = groupMode{cwd: t.TempDir(), verbose: true}
	d.store.Ensure(sk, "group", t.TempDir(), d.fallbackScopeDefaults())

	d.handleCommand(chatID, "m1", "/attachments any")

	if got := d.groupAttachmentMode(chatID); got != "any" {
		t.Fatalf("/attachments any left mode %q, want any", got)
	}
}

func TestAttachmentsCommandsRequireAllowListedGroupUser(t *testing.T) {
	for _, command := range []string{"/attachments", "/attachments any", "/attachments_any"} {
		if isGroupCommand(command) {
			t.Fatalf("%q must not be available to a non-allow-listed group member", command)
		}
	}
}

func TestAbortReplyText(t *testing.T) {
	if abortReplyText != "❌ Прерваны все сообщения в сессии." {
		t.Fatalf("abortReplyText = %q", abortReplyText)
	}
}

func TestCWDCommandBecomesNewSessionDefault(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:test"
	sk := d.sessionKey(chatID)
	d.store.Ensure(sk, "default", t.TempDir(), d.fallbackScopeDefaults())

	newCWD := t.TempDir()
	d.handleCommand(chatID, "m1", "/cwd "+newCWD)

	if got := d.store.Active(sk).CWD; got != newCWD {
		t.Fatalf("active session CWD = %q, want %q", got, newCWD)
	}
	if got := d.scopeDefaults(sk).CWD; got != newCWD {
		t.Fatalf("scope defaults CWD = %q, want %q — /cwd should become the default for the next session, like /backend", got, newCWD)
	}

	// /new should pick up the /cwd override, not some other stale default.
	sess, err := d.createSession(sk, chatID, settingsPatch{})
	if err != nil {
		t.Fatal(err)
	}
	if sess.CWD != newCWD {
		t.Fatalf("new session CWD = %q, want the /cwd override %q", sess.CWD, newCWD)
	}
}

// /groups on must resolve cwd the same way createSession does (ScopeDefaults.CWD first) —
// otherwise it resurrects the group's stale original registry cwd over a /cwd override made
// before the group was ever toggled on, desyncing Session.CWD from ScopeDefaults.CWD again.
func TestGroupsOnUsesScopeDefaultsCWDNotStaleRegistry(t *testing.T) {
	d := newTestDaemon(t)
	d.cfg.DefaultCWD = t.TempDir()
	chatID := "tg:-1001"
	sk := d.sessionKey(chatID)

	originalCWD := d.sessionCWD(chatID)
	turnGroup(d, true, chatID, originalCWD)
	d.store.Ensure(sk, "default", originalCWD, d.fallbackScopeDefaults())

	// Simulate /cwd <newdir> before the first message: Session.CWD and ScopeDefaults.CWD change,
	// the groupChats registry (only ever seeded once) is left holding the stale original.
	newCWD := t.TempDir()
	d.store.UpdateSession(sk, d.store.Active(sk).KlaxID, func(sess *session.Session) { sess.CWD = newCWD })
	d.store.UpdateScopeDefaults(sk, func(def *session.ScopeDefaults) { def.CWD = newCWD })

	d.handleCommand(chatID, "m1", "/groups on")

	if got := groupCWD(d, chatID); got != newCWD {
		t.Fatalf("group registry CWD = %q after /groups on, want the /cwd override %q (not stale %q)", got, newCWD, originalCWD)
	}
	if got := d.store.Active(sk).CWD; got != newCWD {
		t.Fatalf("active session CWD = %q after /groups on, want %q — must not resurrect the stale registry cwd", got, newCWD)
	}
}

// /groups on must judge "is there already a session with the group's cwd" by the
// CURRENTLY ACTIVE session, not any historical (now inactive) one — otherwise it can
// leave an unrelated active session in place while the group registry points
// elsewhere, a divergence nothing reconciles afterward since Store no longer
// re-derives an active session's CWD on its own.
func TestGroupsOnReplacesActiveSessionWhenItDoesNotMatchGroupCWD(t *testing.T) {
	d := newTestDaemon(t)
	d.cfg.DefaultCWD = t.TempDir()
	chatID := "tg:-1002"
	sk := d.sessionKey(chatID)

	groupCWD := d.sessionCWD(chatID)
	turnGroup(d, true, chatID, groupCWD)
	addSession(d.store, sk, "group", groupCWD, d.fallbackScopeDefaults())

	// A second session (e.g. from the Web UI) takes over as active with an unrelated
	// cwd, leaving the first (matching the group's cwd) inactive but not deleted.
	otherCWD := t.TempDir()
	addSession(d.store, sk, "other", otherCWD, d.fallbackScopeDefaults())

	d.handleCommand(chatID, "m1", "/groups on")

	active := d.store.Active(sk)
	if active == nil || active.CWD != groupCWD {
		t.Fatalf("active session after /groups on = %+v, want CWD=%q (the group's), not left on the unrelated %q",
			active, groupCWD, otherCWD)
	}
}

// What a command could not save stays as it was, and the chat is told. A group goes on only with a
// session of its own.
func TestCommandsChangeOnlyWhatIsSaved(t *testing.T) {
	d := newTestDaemon(t)
	d.cfg.DefaultCWD, d.cfg.AllowedUsers = t.TempDir(), []int64{1}
	tp := &fakeTransport{}
	delivery := newTestDeliveryDaemon(tp)
	d.channels, d.sendPause, d.sendFails, d.chatEvents = delivery.channels, delivery.sendPause, delivery.sendFails, delivery.chatEvents
	const chatID = "tg:-1001"
	state := func() string {
		g, on := d.group(chatID)
		sessions := d.store.SessionsFor(chatID)
		active := slices.IndexFunc(sessions, func(sess *session.Session) bool { return sess.Active }) + 1
		return fmt.Sprintf("on %v, verbose %v, attachments %s, session %d of %d", on, g.verbose, d.groupAttachmentMode(chatID), active, len(sessions))
	}
	sessions, cfg := filepath.Join(session.StoreDir(), "sessions.json"), filepath.Join(config.Dir(), "config.json")
	for _, step := range []struct{ command, broken, told, want string }{
		{"/groups on", sessions, "Не удалось сохранить новую сессию", "on false, verbose true, attachments on, session 0 of 0"},
		{"/groups on", cfg, saveFailedText, "on false, verbose true, attachments on, session 1 of 1"},
		{"/groups on", "", "/group_on ✅", "on true, verbose true, attachments on, session 1 of 1"},
		{"/verbose off", cfg, saveFailedText, "on true, verbose true, attachments on, session 1 of 1"},
		{"/attachments any", sessions, saveFailedText, "on true, verbose true, attachments on, session 1 of 1"},
		{"/new", sessions, "Не удалось сохранить новую сессию", "on true, verbose true, attachments on, session 1 of 1"},
		{"/new", "", "Новая сессия", "on true, verbose true, attachments on, session 2 of 2"},
		{"/s1", sessions, "Не удалось сохранить выбор сессии", "on true, verbose true, attachments on, session 2 of 2"},
		{"/s1", "", "📌 Сессия", "on true, verbose true, attachments on, session 1 of 2"},
		{"/s3", "", "Нет сессии #3", "on true, verbose true, attachments on, session 1 of 2"},
		{"/groups off", cfg, saveFailedText, "on true, verbose true, attachments on, session 1 of 2"},
		{"/groups off", "", "/group_off ✅", "on false, verbose true, attachments on, session 1 of 2"},
	} {
		if step.broken != "" { // a directory in its place
			if err := errors.Join(os.RemoveAll(step.broken), os.Mkdir(step.broken, 0700)); err != nil {
				t.Fatal(err)
			}
		}
		tp.sendLog = nil
		d.handlePosting(posting{chatID: chatID, sender: "tg:1", text: step.command})
		if got := state(); got != step.want || len(tp.sendLog) != 1 || !strings.Contains(tp.sendLog[0].text, step.told) {
			t.Fatalf("%s without %q: %s, told %+v; want %s, %q", step.command, step.broken, got, tp.sendLog, step.want, step.told)
		}
		if step.broken != "" {
			if err := os.Remove(step.broken); err != nil {
				t.Fatal(err)
			}
		}
	}
	before := state()
	if err := d.saveGroup(chatID, func(g *groupMode, _ *bool) { g.verbose = false }); err != nil || state() != before {
		t.Fatalf("a setting of a group that is off: %s, %v; want %s", state(), err, before)
	}
}

// A command changes the active session and the template of the next one alike; a refused one
// changes neither.
func TestRunCommandsConfigureTheTemplateToo(t *testing.T) {
	d := newTestDaemon(t)
	const sk = "tg:1"
	d.ensureSession(sk, sk)
	// The page has configured this session by itself, past the template.
	if _, err := d.changeSettings(sk, d.store.Active(sk).KlaxID, settingsPatch{Backend: str2("claude")}, false); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		command string
		want    session.RunSettings
	}{
		{"/backend codex", session.RunSettings{Backend: "codex"}},
		{"/model gpt-5.6-sol", session.RunSettings{Backend: "codex", ModelRequested: "gpt-5.6-sol"}},
		{"/t_ultra", session.RunSettings{Backend: "codex", ModelRequested: "gpt-5.6-sol", Think: "ultra"}},
		{"/t_absent", session.RunSettings{Backend: "codex", ModelRequested: "gpt-5.6-sol", Think: "ultra"}},
		{"/backend absent", session.RunSettings{Backend: "codex", ModelRequested: "gpt-5.6-sol", Think: "ultra"}},
		{"/model unlisted", session.RunSettings{Backend: "codex", ModelRequested: "unlisted"}},
		{"/backend claude", session.RunSettings{Backend: "claude"}},
	} {
		d.handleCommand(sk, "", step.command)
		if sess, def := d.store.Active(sk).RunSettings, d.scopeDefaults(sk).RunSettings; sess != step.want || def != step.want {
			t.Fatalf("%s: session %+v, template %+v, want both %+v", step.command, sess, def, step.want)
		}
	}
	d.handleCommand(sk, "", "/new")
	if sess := d.store.Active(sk); len(d.store.SessionsFor(sk)) != 2 || sess.RunSettings != (session.RunSettings{Backend: "claude"}) {
		t.Fatalf("new session = %+v, want the template's settings", sess)
	}
}

func TestCWDCommandLocksAfterFirstMessage(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:test"
	sk := d.sessionKey(chatID)
	originalCWD := t.TempDir()
	d.store.Ensure(sk, "default", originalCWD, d.fallbackScopeDefaults())
	d.store.UpdateSession(sk, d.store.Active(sk).KlaxID, func(sess *session.Session) { sess.Messages = 1 })

	d.handleCommand(chatID, "m1", "/cwd "+t.TempDir())

	if got := d.store.Active(sk).CWD; got != originalCWD {
		t.Fatalf("session CWD = %q after /cwd on a started session, want it to stay %q (locked, like /backend)", got, originalCWD)
	}
}

func TestModelCommandsResolveCatalog(t *testing.T) {
	f := newAPIFixture(t, "", "", "")
	chatID := "ui:test"
	token := f.d.modelsForBackend("codex")[0].alias
	if token != "gpt_5_6_sol" {
		t.Fatal(token)
	}
	for _, tc := range []struct{ command, model string }{
		{"/m_" + token, "gpt-5.6-sol"},
		{"/m_777q", "gpt-5.6-sol"},
		{"/m_default", ""},
		{"/model claude-sonnet-5", "claude-sonnet-5"},
	} {
		f.d.handleCommand(chatID, "", tc.command)
		if got := f.d.store.Get("user:test", f.klaxID).ModelRequested; got != tc.model {
			t.Fatalf("%s: selected %q, want %q", tc.command, got, tc.model)
		}
		store, err := session.LoadStore()
		if err != nil {
			t.Fatal(err)
		}
		if got := store.Get("user:test", f.klaxID).ModelRequested; got != tc.model {
			t.Fatalf("%s: persisted %q, want %q", tc.command, got, tc.model)
		}
	}
}

func TestModelCommandRejectsAmbiguousOrMissing(t *testing.T) {
	entries := []modelEntry{{alias: "same", model: "first"}, {alias: "same", model: "second"}}
	for _, token := range []string{"same", "absent"} {
		if model, ok := resolveModelCommand(entries, token); ok || model != "" {
			t.Fatal(model, ok)
		}
	}
	f := newAPIFixture(t, "", "", "")
	token := f.d.modelsForBackend("codex")[0].alias
	f.d.handleCommand("ui:test", "", "/model custom-model")
	f.d.models = nil
	f.d.handleCommand("ui:test", "", "/m_"+token)
	if got := f.d.store.Get("user:test", f.klaxID).ModelRequested; got != "custom-model" {
		t.Fatal(got)
	}
}

// Settings changed at the same time by different chats all reach the config file.
func TestConcurrentConfigSavesKeepEachOther(t *testing.T) {
	d := newTestDaemon(t)
	d.disabled = map[string]bool{"vk": true}
	const groups = 8
	var wg sync.WaitGroup
	for i := range groups {
		wg.Go(func() { turnGroup(d, true, fmt.Sprintf("tg:-%d", i+1), "/tmp") })
	}
	wg.Go(d.saveDisabled)
	wg.Go(func() { d.setRich(true) })
	wg.Wait()
	c, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.GroupChats) != groups || !slices.Equal(c.DisabledTransports, []string{"vk"}) || !c.TelegramRich {
		t.Fatalf("groups %d of %d, disabled %v, rich %v", len(c.GroupChats), groups, c.DisabledTransports, c.TelegramRich)
	}
}
