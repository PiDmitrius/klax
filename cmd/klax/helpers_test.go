package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/ids"
	"github.com/PiDmitrius/klax/internal/modelcatalog"
	"github.com/PiDmitrius/klax/internal/pathutil"
	"github.com/PiDmitrius/klax/internal/session"
	"github.com/PiDmitrius/klax/internal/ym"
)

func groupCWD(d *daemon, chatID string) string {
	g, _ := d.group(chatID)
	return g.cwd
}

// turnGroup does what /groups on and off do to the mode of a chat.
func turnGroup(d *daemon, on bool, chatID, cwd string) {
	d.saveGroup(chatID, func(g *groupMode, was *bool) {
		if *was = on; on {
			g.cwd = cwd
		}
	})
}

// addSession adds a session configured by the chat's template and makes it active, without a save.
func addSession(store *session.Store, sk, name, cwd string, fallback session.ScopeDefaults) *session.Session {
	def := store.EnsureScopeDefaults(sk, fallback)
	chat := store.Chats[sk]
	if chat == nil {
		chat = &session.ChatSessions{}
		store.Chats[sk] = chat
	}
	for _, sess := range chat.Sessions {
		sess.Active = false
	}
	sess := &session.Session{KlaxID: ids.New(), Name: name, CWD: cwd, Active: true, RunSettings: def.RunSettings}
	chat.Sessions = append(chat.Sessions, sess)
	return store.Active(sk)
}

// newTestDaemon builds a daemon for unit tests. It ALWAYS isolates its config
// and its data to fresh directories: several code paths reachable from
// commands (e.g. /groups on -> saveGroupChats -> config.Save) write straight
// to config.Dir()/config.json with no injected override, so without this a
// test exercising them clobbers the config of whatever host runs `go test`.
// Every caller must pass its *testing.T so t.Setenv can register the
// restore-on-cleanup.
func newTestDaemon(t *testing.T) *daemon {
	t.Setenv("KLAX_CONFIG_DIR", t.TempDir())
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	store, err := session.LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string][]modelcatalog.Model{"codex": {{Value: "gpt-5.6-sol", Label: "gpt-5.6-sol", Default: true, ThinkLevels: []string{"low", "medium", "high", "xhigh", "max", "ultra"}}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "models.json")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	models, err := modelcatalog.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return &daemon{
		models:     models,
		cfg:        &config.Config{DefaultBackend: "codex", DefaultCWD: "/tmp"},
		store:      store,
		runners:    make(map[runnerKey]*sessionRunner),
		groupChats: map[string]groupMode{},
	}
}

func TestModelTextHighlightsSelectedModelWithoutDefaultSuffix(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:test"
	d.store.UpdateScopeDefaults(chatID, func(def *session.ScopeDefaults) {
		def.Backend = "codex"
		def.ModelRequested = "gpt-5.6-sol"
	})

	text := d.modelText(chatID, &session.Session{RunSettings: session.RunSettings{ModelRequested: "gpt-5.6-sol"}})

	if !strings.Contains(text, fmt.Sprintf("<b>/m_%s gpt-5.6-sol ✅</b>", d.modelsForBackend("codex")[0].alias)) {
		t.Fatalf("selected model is not highlighted: %q", text)
	}
	if strings.Contains(text, "По умолчанию (") {
		t.Fatalf("default model suffix should be removed: %q", text)
	}
	if strings.Contains(text, "/m_default По умолчанию ✅") {
		t.Fatalf("default option should not be marked as selected: %q", text)
	}
}

func TestThinkTextHighlightsSelectedEffortWithoutDefaultSuffix(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:test"
	d.store.UpdateScopeDefaults(chatID, func(def *session.ScopeDefaults) {
		def.Backend = "codex"
		def.Think = "high"
	})

	text := d.thinkText(chatID, &session.Session{RunSettings: session.RunSettings{Think: "high"}})

	if !strings.Contains(text, "<b>/t_high high ✅</b>") {
		t.Fatalf("selected effort is not highlighted: %q", text)
	}
	if strings.Contains(text, "По умолчанию (") {
		t.Fatalf("default effort suffix should be removed: %q", text)
	}
	if strings.Contains(text, "/t_default По умолчанию ✅") {
		t.Fatalf("default option should not be marked as selected: %q", text)
	}
}

func TestModelTextMarksDefaultWhenModelIsEmpty(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:test"
	d.store.UpdateScopeDefaults(chatID, func(def *session.ScopeDefaults) {
		def.Backend = "codex"
		def.ModelRequested = ""
	})

	text := d.modelText(chatID, &session.Session{})

	if !strings.Contains(text, "<b>/m_default По умолчанию ✅</b>") {
		t.Fatalf("default model should be highlighted when override is empty: %q", text)
	}
}

func TestThinkTextMarksDefaultWhenThinkIsEmpty(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:test"
	d.store.UpdateScopeDefaults(chatID, func(def *session.ScopeDefaults) {
		def.Backend = "codex"
		def.Think = ""
	})

	text := d.thinkText(chatID, &session.Session{})

	if !strings.Contains(text, "<b>/t_default По умолчанию ✅</b>") {
		t.Fatalf("default think should be highlighted when override is empty: %q", text)
	}
}

func TestVerboseTextDefaultsOn(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:-1001"
	d.groupChats[chatID] = groupMode{cwd: "/tmp/groups/tg_-1001", verbose: true}

	text := d.verboseText(chatID)

	if !strings.Contains(text, "<b>/verbose_on ✅</b>") {
		t.Fatalf("verbose should default to on: %q", text)
	}
}

func TestVerboseTextMarksOff(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:-1001"
	d.groupChats[chatID] = groupMode{cwd: "/tmp/groups/tg_-1001"}

	text := d.verboseText(chatID)

	if !strings.Contains(text, "<b>/verbose_off ✅</b>") {
		t.Fatalf("verbose off should be highlighted: %q", text)
	}
}

func TestTildePathsInTextHandlesQuotesAndSpaces(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}

	in := `cd "` + home + `/My Project" && cat ` + home + `/notes.txt`
	got := pathutil.TildePathsInText(in)

	for _, want := range []string{`"~/My Project"`, `~/notes.txt`} {
		if !strings.Contains(got, want) {
			t.Fatalf("TildePathsInText missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, home) {
		t.Fatalf("TildePathsInText should replace home path in %q", got)
	}
}

func TestSettingsTextContainsBackendModelAndThinkSections(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:test"
	d.store.UpdateScopeDefaults(chatID, func(def *session.ScopeDefaults) {
		def.Backend = "codex"
		def.ModelRequested = "gpt-5.6-sol"
		def.Think = "high"
	})

	text := d.settingsText(chatID, chatID, &session.Session{RunSettings: session.RunSettings{Backend: "codex", ModelRequested: "gpt-5.6-sol", Think: "high"}})

	for _, want := range []string{
		"⚙️ Движок:",
		"🤖 Модель:",
		"🧠 Мышление:",
		"<b>/backend_codex ✅</b>",
		fmt.Sprintf("<b>/m_%s gpt-5.6-sol ✅</b>", d.modelsForBackend("codex")[0].alias),
		"<b>/t_high high ✅</b>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("settings text missing %q in %q", want, text)
		}
	}
	if strings.Contains(text, "🗣 Verbose:") {
		t.Fatalf("personal settings should not show group verbose: %q", text)
	}
	for _, want := range []string{
		"✅</b>\n\n🤖",
		"gpt-5.6-sol ✅</b>\n\n🧠",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("settings text should contain a single blank line between sections, missing %q in %q", want, text)
		}
	}
	if strings.Contains(text, "\n\n\n") {
		t.Fatalf("settings text should not contain extra blank lines: %q", text)
	}
}

func TestSettingsTextShowsGroupModeSectionInGroupChat(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:-1001"
	d.groupChats[chatID] = groupMode{cwd: "/tmp/groups/tg_-1001", verbose: true}
	d.store.UpdateScopeDefaults(chatID, func(def *session.ScopeDefaults) {
		def.Backend = "codex"
		def.ModelRequested = "gpt-5.6-sol"
		def.Think = "high"
	})

	text := d.settingsText(chatID, chatID, &session.Session{RunSettings: session.RunSettings{Backend: "codex", ModelRequested: "gpt-5.6-sol", Think: "high"}})

	for _, want := range []string{
		"<b>Режим группы</b>",
		"<b>/group_on ✅</b>",
		"/group_off",
		"🗣 Verbose:",
		"<b>/verbose_on ✅</b>",
		"/verbose_off",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("group settings missing %q in %q", want, text)
		}
	}
	if strings.Contains(text, "📂 <code>") {
		t.Fatalf("group settings should not show cwd: %q", text)
	}
}

func TestBackendTextDoesNotShowPinnedHint(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "tg:test"
	d.store.UpdateScopeDefaults(chatID, func(def *session.ScopeDefaults) {
		def.Backend = "codex"
	})

	text := d.backendText(chatID, &session.Session{Messages: 3, RunSettings: session.RunSettings{Backend: "codex"}})

	if !strings.Contains(text, "<b>/backend_codex ✅</b>") {
		t.Fatalf("active backend should be highlighted: %q", text)
	}
	if strings.Contains(text, "зафиксирован") {
		t.Fatalf("backend text should not show pinned hint: %q", text)
	}
}

func TestSessionCreatedTextIncludesSettingsHint(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	d := newTestDaemon(t)
	text := d.sessionCard("✅ Новая сессия", "tg:test", "tg:test", &session.Session{Name: "session", CWD: home + "/work",
		RunSettings: session.RunSettings{Backend: "codex", ModelRequested: "gpt-5.6-sol", Think: "high"}}, "Настроить: /settings")

	if !strings.Contains(text, "Настроить: /settings") {
		t.Fatalf("klaxID text should include settings hint: %q", text)
	}
	if strings.Contains(text, "📂 <code>") {
		t.Fatalf("klaxID text should not include cwd: %q", text)
	}
}

func TestHtmlToYMMarkdownConvertsKnownTags(t *testing.T) {
	in := "<b>/s6 KLAX-Yandex</b> (активна)\n<code>x</code>\n<pre>func x() {}</pre>\n<a href=\"https://ya.ru\">ya</a>\n<p>next</p>"
	out := htmlToYMMarkdown(in)
	for _, want := range []string{"**/s6 KLAX-Yandex**", "`x`", "```\nfunc x() {}\n```", "[ya](https://ya.ru)"} {
		if !strings.Contains(out, want) {
			t.Errorf("htmlToYMMarkdown(%q) = %q, missing %q", in, out, want)
		}
	}
	if strings.ContainsAny(out, "<>") {
		t.Errorf("htmlToYMMarkdown left raw HTML in %q", out)
	}
}

func TestPlainRenderForChatDivergesYMFromVK(t *testing.T) {
	in := "<b>bold</b>"
	if got := plainRenderForChat("ym:vasya@example.org", in); got != "**bold**" {
		t.Errorf("plainRenderForChat(ym) = %q, want **bold**", got)
	}
	if got := plainRenderForChat("vk:123", in); got != "bold" {
		t.Errorf("plainRenderForChat(vk) = %q, want bold (VK has no formatting)", got)
	}
}

func TestSanitizeDirNameReplacesUnsafeChars(t *testing.T) {
	got := sanitizeDirName("ym:0/0/1ebc83a5-08e2-466e-ab2f-af7b22161adf")
	want := "ym_0_0_1ebc83a5-08e2-466e-ab2f-af7b22161adf"
	if got != want {
		t.Errorf("sanitizeDirName = %q, want %q", got, want)
	}
}

func TestSessionCWDFlattensYmGroupChatID(t *testing.T) {
	d := newTestDaemon(t)
	d.cfg.DefaultCWD = t.TempDir()
	chatID := "ym:0/0/1ebc83a5-08e2-466e-ab2f-af7b22161adf"

	cwd := d.sessionCWD(chatID)

	want := filepath.Join(d.cfg.DefaultCWD, "groups", "ym_0_0_1ebc83a5-08e2-466e-ab2f-af7b22161adf")
	if cwd != want {
		t.Fatalf("sessionCWD = %q, want %q (a single flat directory, not nested by the embedded /)", cwd, want)
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		t.Fatalf("expected sessionCWD to have klaxID %q: %v", cwd, err)
	}
}

func TestYMThreadChatIDInheritsParentGroupModeOnce(t *testing.T) {
	t.Setenv("KLAX_CONFIG_DIR", t.TempDir())
	d := newTestDaemon(t)
	d.cfg.DefaultCWD = t.TempDir()
	parent := "ym:0/0/1ebc83a5-08e2-466e-ab2f-af7b22161adf"
	parentCWD := d.sessionCWD(parent)
	turnGroup(d, true, parent, parentCWD)
	// The parent's own settings, as if set via /backend, /model, /think on
	// the group before the thread was ever touched.
	d.store.UpdateScopeDefaults(parent, func(def *session.ScopeDefaults) {
		def.Backend = "codex"
		def.ModelRequested = "gpt-5.6-sol"
		def.Think = "xhigh"
		def.GroupAttachmentMode = "any"
	})

	threadChatID := d.ymThreadChatID(parent, 1784109957039064)

	if !strings.HasSuffix(threadChatID, "#1784109957039064") {
		t.Fatalf("ymThreadChatID = %q, want a #<thread_id> suffix", threadChatID)
	}
	if !d.isGroupChat(threadChatID) {
		t.Fatalf("thread should inherit group mode from parent, chatID=%q", threadChatID)
	}
	if _, ok := d.groupChats[threadChatID]; ok {
		t.Fatal("inherited thread must not be added to the explicit config-backed group registry")
	}
	for _, gc := range d.cfg.GroupChats {
		if gc.ID == threadChatID {
			t.Fatal("inherited thread must not be serialized into config.json")
		}
	}
	// A thread continues its parent group — same working directory, not a
	// fresh groups/<...> sibling.
	threadCWD := groupCWD(d, threadChatID)
	if threadCWD != parentCWD {
		t.Fatalf("thread should reuse the parent's CWD, got %q (parent %q)", threadCWD, parentCWD)
	}
	threadDef := d.scopeDefaults(threadChatID)
	if threadDef.GroupMode == nil || !*threadDef.GroupMode {
		t.Fatalf("thread group mode must be persisted with its session scope, got %+v", threadDef)
	}
	if threadDef.GroupAttachmentMode != "any" {
		t.Fatalf("thread must inherit the parent's attachment trigger setting, got %+v", threadDef)
	}
	if threadDef.Backend != "codex" || threadDef.ModelRequested != "gpt-5.6-sol" || threadDef.Think != "xhigh" {
		t.Fatalf("thread should inherit the parent's scope defaults, got %+v", threadDef)
	}

	// Even before the thread creates its first session, the durable marker must
	// make inheritance one-shot and preserve an explicit off toggle.
	turnGroup(d, false, threadChatID, "")
	if d.isGroupChat(d.ymThreadChatID(parent, 1784109957039064)) {
		t.Fatal("thread without a session must not re-inherit after an explicit off")
	}
	turnGroup(d, true, threadChatID, threadCWD)

	// Simulate the thread having actually received its first message.
	d.ensureSession(threadChatID, threadChatID)

	// From here on the thread is fully independent: turning its group mode
	// off must not affect the parent, and re-encountering it must not
	// re-inherit (no bouncing back to "on").
	turnGroup(d, false, threadChatID, "")
	if def := d.scopeDefaults(threadChatID); def.GroupMode == nil || *def.GroupMode {
		t.Fatalf("disabled thread state must persist independently in session scope, got %+v", def)
	}
	if !d.isGroupChat(parent) {
		t.Fatal("disabling the thread's group mode must not affect the parent")
	}
	delete(d.store.Chats, threadChatID) // its last session is gone
	again := d.ymThreadChatID(parent, 1784109957039064)
	if d.isGroupChat(again) {
		t.Fatal("re-encountering an already-independent thread must not re-inherit parent state")
	}
	// Changing the parent's settings AFTER the thread became independent
	// must not leak into the thread either.
	d.store.UpdateScopeDefaults(parent, func(def *session.ScopeDefaults) { def.Backend = "claude" })
	if d.scopeDefaults(threadChatID).Backend != "codex" {
		t.Fatal("thread scope defaults must not track later changes to the parent")
	}
}

func TestYMThreadChatIDKeepsPreMarkerThreadIndependent(t *testing.T) {
	t.Setenv("KLAX_CONFIG_DIR", t.TempDir())
	d := newTestDaemon(t)
	d.cfg.DefaultCWD = t.TempDir()
	parent := "ym:0/0/1ebc83a5-08e2-466e-ab2f-af7b22161adf"
	parentCWD := d.sessionCWD(parent)
	turnGroup(d, true, parent, parentCWD)

	threadChatID := ym.EncodeThreadChatID(parent, 77)
	d.store.UpdateScopeDefaults(threadChatID, func(def *session.ScopeDefaults) {
		def.Backend = "claude"
		def.CWD = parentCWD
	})
	d.ensureSession(threadChatID, threadChatID)

	d.ymThreadChatID(parent, 77)
	def := d.scopeDefaults(threadChatID)
	if def.GroupMode != nil {
		t.Fatalf("existing pre-marker thread must not be treated as new, got %+v", def)
	}
	if def.Backend != "claude" {
		t.Fatalf("existing pre-marker thread defaults were overwritten: %+v", def)
	}
}

// TestYMThreadChatIDUsesLiveCWDNotStaleGroupRegistry reproduces a real bug:
// /cwd only ever updates the active session's own CWD (commands.go), never
// groupChats[chatID] — so after an explicit /cwd override the registry still
// holds the group's original auto-assigned directory. A new thread must
// continue the group's ACTUAL current workspace, not that stale default.
func TestYMThreadChatIDUsesLiveCWDNotStaleGroupRegistry(t *testing.T) {
	t.Setenv("KLAX_CONFIG_DIR", t.TempDir())
	d := newTestDaemon(t)
	d.cfg.DefaultCWD = t.TempDir()
	parent := "ym:0/0/1ebc83a5-08e2-466e-ab2f-af7b22161adf"
	originalCWD := d.sessionCWD(parent)
	turnGroup(d, true, parent, originalCWD) // registers groupChats[parent] = originalCWD
	d.ensureSession(parent, d.sessionKey(parent))

	// Simulate /cwd <newdir>: Session.CWD and ScopeDefaults.CWD change, groupChats is untouched.
	newCWD := t.TempDir()
	d.store.UpdateSession(d.sessionKey(parent), d.store.Active(d.sessionKey(parent)).KlaxID, func(sess *session.Session) { sess.CWD = newCWD })
	d.store.UpdateScopeDefaults(d.sessionKey(parent), func(def *session.ScopeDefaults) { def.CWD = newCWD })
	if groupCWD(d, parent) == newCWD {
		t.Fatal("test setup invalid: groupChats registry should NOT track /cwd")
	}

	threadChatID := d.ymThreadChatID(parent, 999)

	if got := groupCWD(d, threadChatID); got != newCWD {
		t.Fatalf("thread CWD = %q, want the parent's live /cwd override %q (not the stale registry %q)",
			got, newCWD, originalCWD)
	}
	if got := d.scopeDefaults(threadChatID).CWD; got != newCWD {
		t.Fatalf("thread ScopeDefaults.CWD = %q, want the parent's override %q copied over", got, newCWD)
	}

	// The thread's own first session (created once its first message arrives) must
	// also land on the override, not the stale registry value.
	d.ensureSession(threadChatID, d.sessionKey(threadChatID))
	if got := d.store.Active(d.sessionKey(threadChatID)).CWD; got != newCWD {
		t.Fatalf("thread session CWD = %q, want the parent's override %q", got, newCWD)
	}
}

func TestCWDOverrideSurvivesNextInboundMessageInGroup(t *testing.T) {
	t.Setenv("KLAX_CONFIG_DIR", t.TempDir())
	d := newTestDaemon(t)
	d.cfg.DefaultCWD = t.TempDir()
	group := "ym:0/0/1ebc83a5-08e2-466e-ab2f-af7b22161adf"
	sk := d.sessionKey(group)
	originalCWD := d.sessionCWD(group)
	turnGroup(d, true, group, originalCWD) // "/groups on": registers groupChats[group] = originalCWD
	d.ensureSession(group, sk)

	// Simulate "/cwd <newdir>": only Session.CWD changes, groupChats registry is untouched.
	newCWD := t.TempDir()
	d.store.UpdateSession(sk, d.store.Active(sk).KlaxID, func(sess *session.Session) { sess.CWD = newCWD })

	d.ensureSession(group, sk) // the next inbound message

	if got := d.store.Active(sk).CWD; got != newCWD {
		t.Fatalf("session CWD = %q after next inbound message, want the /cwd override %q to survive (stale registry was %q)",
			got, newCWD, originalCWD)
	}
}

func TestYMThreadChatIDNoInheritWhenParentGroupModeOff(t *testing.T) {
	t.Setenv("KLAX_CONFIG_DIR", t.TempDir())
	d := newTestDaemon(t)
	d.cfg.DefaultCWD = t.TempDir()
	parent := "ym:0/0/1ebc83a5-08e2-466e-ab2f-af7b22161adf" // /groups on never ran here

	threadChatID := d.ymThreadChatID(parent, 42)

	if d.isGroupChat(threadChatID) {
		t.Fatalf("thread must not get group mode when the parent doesn't have it, chatID=%q", threadChatID)
	}
}

// registerSelfMentionTrigger makes an @mention of the bot behave exactly like typing
// "Клакс": both YM and Telegram render a mention as literal "@<bot login/username> "
// text (confirmed against a real raw YM update; Telegram entities are offsets into a
// text that already contains the literal "@username" the same way), so registering
// "@<login>" as one more groupTriggerPrefixes entry is enough for either transport — no
// separate structured-entity parsing needed.
func TestRegisterSelfMentionTriggerMakesMentionAGroupTrigger(t *testing.T) {
	original := triggerPrefixes()
	defer func() { groupTriggerPrefixes.Store(original) }()

	registerSelfMentionTrigger("Yndx-Mssngr-jB6XY8NfmC-Bot")

	if !hasGroupTrigger("@yndx-mssngr-jb6xy8nfmc-bot TEST123") {
		t.Fatal("a YM mention of the bot's own login must be recognized as a group trigger")
	}
}

func TestRegisterSelfMentionTriggerWorksForTelegramUsername(t *testing.T) {
	original := triggerPrefixes()
	defer func() { groupTriggerPrefixes.Store(original) }()

	registerSelfMentionTrigger("klax_dev_bot")

	for _, text := range []string{"@klax_dev_bot TEST123", "**@KLAX_DEV_BOT** TEST123", "[@klax_dev_bot](https://example.com) TEST123"} {
		if !hasGroupTrigger(text) {
			t.Fatalf("bot mention must be recognized: %q", text)
		}
	}
}

func TestRegisterSelfMentionTriggerIgnoresEmptyLogin(t *testing.T) {
	original := triggerPrefixes()
	defer func() { groupTriggerPrefixes.Store(original) }()

	registerSelfMentionTrigger("")

	if len(triggerPrefixes()) != len(original) {
		t.Fatalf("an empty login must not add a trigger, prefixes = %v", triggerPrefixes())
	}
}

// A mention of some OTHER, unrelated user/bot whose name happens to start with the same
// letters must not false-trigger — hasGroupTrigger's separator requirement
// (punctuation or whitespace right after the matched prefix) already guards this; this
// just locks that guarantee in for the mention case specifically.
func TestRegisterSelfMentionTriggerDoesNotMatchUnrelatedNameWithSamePrefix(t *testing.T) {
	original := triggerPrefixes()
	defer func() { groupTriggerPrefixes.Store(original) }()

	registerSelfMentionTrigger("klax_dev_bot")

	for _, text := range []string{"@klax_dev_bot_2 TEST123", "**@klax_dev_bot_2** TEST123"} {
		if hasGroupTrigger(text) {
			t.Fatalf("unrelated bot mention accepted: %q", text)
		}
	}
}

func TestGroupPromptAttachmentModes(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "ym:0/0/group"
	d.groupChats[chatID] = groupMode{cwd: "/tmp/group", verbose: true}

	if d.groupAttachmentMode(chatID) != "on" {
		t.Fatal("attachments must default to on")
	}
	if _, _, ok := d.groupPrompt(chatID, "", true); ok {
		t.Fatal("on must still require the explicit group trigger")
	}
	d.store.UpdateScopeDefaults(chatID, func(def *session.ScopeDefaults) { def.GroupAttachmentMode = "any" })
	if prompt, _, ok := d.groupPrompt(chatID, "", true); !ok || prompt != "" {
		t.Fatalf("attachment-only prompt = %q, %v; want empty accepted prompt", prompt, ok)
	}
	if prompt, _, ok := d.groupPrompt(chatID, "describe this", true); !ok || prompt != "describe this" {
		t.Fatalf("attachment caption = %q, %v; want preserved caption", prompt, ok)
	}
	if _, _, ok := d.groupPrompt(chatID, "ordinary group chatter", false); ok {
		t.Fatal("text without attachment must still require the explicit trigger")
	}
	if prompt, _, ok := d.groupPrompt(chatID, "Клакс explicit", false); !ok || prompt != "Клакс explicit" {
		t.Fatalf("explicit trigger = %q, %v; want source text", prompt, ok)
	}
	d.store.UpdateScopeDefaults(chatID, func(def *session.ScopeDefaults) { def.GroupAttachmentMode = "off" })
	if d.groupAttachmentMode(chatID) != "off" {
		t.Fatal("attachment mode must persist off")
	}
	if blocked, addressed := d.groupAttachmentsBlocked(chatID, "ordinary group chatter", true); !blocked || addressed {
		t.Fatalf("ambient off-mode attachment = blocked %v, addressed %v; want true, false", blocked, addressed)
	}
	if blocked, addressed := d.groupAttachmentsBlocked(chatID, "Клакс analyze", true); !blocked || !addressed {
		t.Fatalf("addressed off-mode attachment = blocked %v, addressed %v; want true, true", blocked, addressed)
	}
}

func TestAttachmentsTextHasNoRedundantDescriptions(t *testing.T) {
	d := newTestDaemon(t)
	chatID := "ym:0/0/group"
	d.groupChats[chatID] = groupMode{cwd: "/tmp/group", verbose: true}
	d.store.UpdateScopeDefaults(chatID, func(def *session.ScopeDefaults) { def.GroupAttachmentMode = "any" })

	want := "/attachments_on\n<b>/attachments_any ✅</b>\n/attachments_off"
	if got := d.attachmentsText(chatID); got != want {
		t.Fatalf("attachmentsText = %q, want %q", got, want)
	}
}

func TestModelCommandCharactersAndMenuOrder(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{"claude-opus-5-5[1m]", "claude_opus_5_5_1m_"},
		{"Model.A/B+1_тест", "Model_A_B_1_____"},
	} {
		if got := modelCommandUnsafe.ReplaceAllString(tc.value, "_"); got != tc.want {
			t.Fatalf("%q: %q", tc.value, got)
		}
	}
	d := newTestDaemon(t)
	for _, model := range []string{"", "gpt-5.6-sol"} {
		text := stripHTML(d.modelText("user:test", &session.Session{RunSettings: session.RunSettings{Backend: "codex", ModelRequested: model}}))
		lines := strings.Split(strings.TrimSpace(text), "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "/m_default ") || lines[1] != "/m_update Обновить список" || !strings.HasPrefix(lines[2], "/m_gpt_5_6_sol ") {
			t.Fatal(text)
		}
	}
}

func TestSettingsShowOverridesMissingFromCatalog(t *testing.T) {
	for _, empty := range []bool{false, true} {
		d := newTestDaemon(t)
		if empty {
			d.models = nil
		}
		sess := &session.Session{RunSettings: session.RunSettings{Backend: "codex", ModelRequested: "custom<model>", Think: "custom<effort>"}}
		text := d.settingsText("ui:test", "user:test", sess)
		for _, want := range []string{"<b>custom&lt;model&gt; ✅</b>", "<b>custom&lt;effort&gt; ✅</b>"} {
			if !strings.Contains(text, want) {
				t.Fatal(text)
			}
		}
		if strings.Contains(text, "По умолчанию ✅") {
			t.Fatal("default incorrectly marked", text)
		}
	}
}
