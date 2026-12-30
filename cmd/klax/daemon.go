package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/inbound"
	"github.com/PiDmitrius/klax/internal/modelcatalog"
	"github.com/PiDmitrius/klax/internal/runner"
	"github.com/PiDmitrius/klax/internal/sessfiles"
	"github.com/PiDmitrius/klax/internal/session"
)

// sessionRunner holds a per-session runner and message queue.
// Different sessions run Claude in parallel; within a session, messages are serialized.
type sessionRunner struct {
	runner    *runner.Runner
	acceptMu  sync.Mutex          // serializes acceptance, boundary registration, dequeue and queue clearing/cancellation
	noticesMu sync.Mutex          // held for a pass of syncQueueNotices, so never taken under the other locks
	results   map[int64]*turnWait // guarded by mu
	// store is the per-session durable store (files + queue.jsonl). One instance
	// per (sessionKey, klaxID), owned here so its lock is a true per-session
	// singleton — distinct from sr.mu and never held across a runner wait.
	store      *sessfiles.Store
	mu         sync.Mutex
	queue      []queuedMsg
	processing bool
	cancel     context.CancelFunc // cancels current run (claude process + retry loops)
	// closing is set by /nuke when this session is being torn down. A run that
	// is starting (dequeued but cancel not yet installed) observes it under mu
	// in runBackend and bails before launching the backend, so /nuke's guarantee
	// "no old session keeps running" holds even in the dequeue→cancel window.
	closing bool
}

// runnerKey identifies a per-session runner by klaxID, the stable session identifier —
// the backend id may change mid-life when a backend returns a new session, while klaxID is
// assigned at /new and never moves.
type runnerKey struct {
	sk     string
	klaxID string
}

type daemon struct {
	models       *modelcatalog.Store
	cfg          *config.Config
	state        *session.State
	channels     map[string]channel            // by name: tg, mx, vk, ym, ui
	disabled     map[string]bool               // channels turned off
	pollCtx      map[string]context.CancelFunc // cancel functions for poll goroutines
	connecting   map[string]bool               // handshakes in flight, so connect stays single-flight
	store        *session.Store
	runners      map[runnerKey]*sessionRunner // (sessionKey, klaxID) -> runner+queue
	runnersMu    sync.Mutex
	mu           sync.Mutex
	draining     bool           // stop accepting new tasks, wait for current to finish
	drainWg      sync.WaitGroup // tracks active sessionRunners and catalog refreshes for drain
	sendPause    map[string]time.Time
	sendFails    map[string]int
	chatEvents   map[string]uint64
	identities   map[string]string              // direct chat in lower case ("tg:1", "ym:a@b.c") -> canonical user ID
	groupChats   map[string]groupMode           // chatID -> group mode, while it is on
	tgRich       atomic.Bool                    // global: render Telegram replies as Rich Messages (/rich)
	uiHub        *uiHub                         // web UI event hub; nil when the UI is not configured (also the "UI on" gate)
	warmer       transcriptWarmer               // indexes transcripts in the background
	system       *systemState                   // process/update status shared by all authenticated UI users
	startupKind  string                         // installed|started — derived once from the startup marker
	fileTokens   map[string]tokenRef            // durable per-file access token -> its (session, stored file)
	fileTokensMu sync.Mutex                     // rebuilt from each session's links.json at startup
	sessStores   map[runnerKey]*sessfiles.Store // ONE canonical durable Store per (sk,klaxID)
	sessStoresMu sync.Mutex                     // shared by runner/read-model/file-links/delete
}

// tokenRef locates the file a durable access token addresses. The token itself lives in the session's
// links.json (stable across rebuilds/restarts); this in-memory index resolves it at serve time.
type tokenRef struct {
	sk     string
	klaxID string
	stored string
}

// secretRes match credentials a transport error can quote back: Go's http client puts the full
// request URL in its error text, and a token may sit in the path or in a query parameter. The bot
// ID before the colon is public identity, not a credential, so it is kept.
var secretRes = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)(bot\d{5,}):[A-Za-z0-9_-]{10,}`), "$1:<redacted>"},                      // /bot<id>:<secret>/
	{regexp.MustCompile(`(?i)\b((?:access_|api_)?(?:token|key|secret))=[^&\s"']+`), "$1=<redacted>"}, // ?access_token=<secret>
}

// redactSecrets strips credentials from a string before it is logged. Patterns are deliberately
// narrow so ordinary text ("bottlenecks", "token bucket") is left intact.
func redactSecrets(s string) string {
	for _, p := range secretRes {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

// redactingWriter is the single chokepoint every log line passes through, so no call site has to
// remember to redact.
type redactingWriter struct{ w io.Writer }

func (rw redactingWriter) Write(p []byte) (int, error) {
	clean := redactSecrets(string(p))
	if clean == string(p) {
		return rw.w.Write(p)
	}
	// Report the caller's length: a short count reads as a write error to log.Output.
	if _, err := rw.w.Write([]byte(clean)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func resolveSessionBackend(sess *session.Session, def *session.ScopeDefaults, globalDefault string) string {
	if sess != nil && sess.Backend != "" {
		return sess.Backend
	}
	if sess != nil && sess.Messages > 0 {
		return "claude"
	}
	if def != nil && def.Backend != "" {
		return def.Backend
	}
	if globalDefault != "" {
		return globalDefault
	}
	return "claude"
}

func (d *daemon) fallbackScopeDefaults() session.ScopeDefaults {
	return session.ScopeDefaults{RunSettings: session.RunSettings{Backend: d.cfg.GetDefaultBackend()}}
}

func (d *daemon) scopeDefaults(chatID string) *session.ScopeDefaults {
	return d.store.EnsureScopeDefaults(chatID, d.fallbackScopeDefaults())
}

// backendName is the backend in effect for a session of the chat; nil is one not created yet.
func (d *daemon) backendName(sk string, sess *session.Session) string {
	return resolveSessionBackend(sess, d.scopeDefaults(sk), d.cfg.GetDefaultBackend())
}

// backendFor returns the Backend for a given session.
func (d *daemon) backendFor(sk string, sess *session.Session) runner.Backend {
	switch d.backendName(sk, sess) {
	case "codex":
		return &runner.CodexBackend{}
	default:
		return &runner.ClaudeBackend{}
	}
}

// getRunner returns the sessionRunner for the given session, creating one if needed.
func (d *daemon) getRunner(sk string, klaxID string) *sessionRunner {
	key := runnerKey{sk: sk, klaxID: klaxID}
	d.runnersMu.Lock()
	defer d.runnersMu.Unlock()
	sr, ok := d.runners[key]
	if !ok {
		sr = &sessionRunner{runner: runner.New(), store: d.sessionStore(sk, klaxID)}
		d.runners[key] = sr
	} else if sr.store == nil {
		// A runner injected without a store (only happens in tests that pre-populate
		// d.runners directly) gets the CANONICAL one, so the durable-queue path never nils.
		sr.store = d.sessionStore(sk, klaxID)
	}
	return sr
}

// lookupRunner returns the sessionRunner for the given session if one exists,
// or nil otherwise. Unlike getRunner it never allocates.
func (d *daemon) lookupRunner(sk string, klaxID string) *sessionRunner {
	d.runnersMu.Lock()
	defer d.runnersMu.Unlock()
	return d.runners[runnerKey{sk: sk, klaxID: klaxID}]
}

// dropRunner removes the runner record for a session. Caller must ensure the
// runner has finished (queue empty, no in-flight run). Used when the session
// itself is deleted so the map does not grow without bound.
func (d *daemon) dropRunner(sk string, klaxID string) {
	d.runnersMu.Lock()
	delete(d.runners, runnerKey{sk: sk, klaxID: klaxID})
	d.runnersMu.Unlock()
}

// sessionStore returns the ONE canonical durable Store for a session — the SAME *sessfiles.Store
// instance for every caller (runner, read model, file links, delete). This is essential: a Store's
// mutex and its `removed` latch are per-instance, so if different callers used separate Open()'d
// instances, a late EnsureLink/Enqueue on one could re-create a directory another had just RemoveAll'd
// (resurrection). Kept even after Remove — the removed instance's latch is what makes any late call
// return ErrRemoved instead of resurrecting; a fresh Open would have a clean latch. The registry is
// keyed by (sk,klaxID), which is unique, so it grows only with distinct sessions.
func (d *daemon) sessionStore(sk string, klaxID string) *sessfiles.Store {
	key := runnerKey{sk: sk, klaxID: klaxID}
	d.sessStoresMu.Lock()
	defer d.sessStoresMu.Unlock()
	if d.sessStores == nil {
		d.sessStores = make(map[runnerKey]*sessfiles.Store)
	}
	st, ok := d.sessStores[key]
	if !ok {
		st = sessfiles.Open(sk, klaxID)
		d.sessStores[key] = st
	}
	return st
}

// removeSessionStore deletes a session's durable dir (files/ + queue.jsonl + links.json). It removes
// via the CANONICAL store (sessionStore), so the `removed` latch lands on the one instance every other
// caller shares — a late Enqueue/Mark*/EnsureLink then returns ErrRemoved instead of resurrecting the
// dir. The instance stays in the registry so that latch keeps protecting it.
func (d *daemon) removeSessionStore(sk string, klaxID string) {
	_ = d.sessionStore(sk, klaxID).Remove()
	d.dropFileTokens(sk, klaxID) // the session dir (files/ + links.json) is gone — forget its tokens
}

// isSessionBusy reports whether the session has work in flight or queued.
// Settings that feed into RunOptions (backend, model, think, cwd) are frozen
// while this returns true so messages already committed to the session run
// with the configuration the user expected.
func (d *daemon) isSessionBusy(sk string, klaxID string) bool {
	sr := d.lookupRunner(sk, klaxID)
	if sr == nil {
		return false
	}
	sr.mu.Lock()
	defer sr.mu.Unlock()
	return sr.processing || len(sr.queue) > 0 || sr.runner.IsBusy()
}

// sessionKey resolves a chatID to the key used for session storage. A direct chat of a known user
// maps to the canonical user ID, so sessions are shared cross-platform; the UI authenticates as one.
func (d *daemon) sessionKey(chatID string) string {
	if user, ok := strings.CutPrefix(chatID, uiPrefix+":"); ok && user != "" {
		return "user:" + user
	}
	if user, ok := d.identities[strings.ToLower(chatID)]; ok {
		return "user:" + user
	}
	return chatID
}

// attachment is a file downloaded from a messenger, to be saved to a temp dir before running Claude.
type attachment struct {
	filename string // original filename (e.g. "photo.jpg")
	data     []byte
}

type queuedMsg struct {
	completion   *turnWait
	chatID       string
	msgID        string // user's message ID (for replyTo)
	text         string
	originalText string
	notice       *queueNotice // nil when the message came from the web UI or did not have to wait
	// Durable-queue references (the bytes live in the session's durable store, not
	// here): turnSeq is the queue/turn id, files are stored names under files/, and
	turnSeq int64
	files   []string
	// sessKey + klaxID identify the session this message is bound to.
	// Captured at enqueue time so subsequent /switch or /new cannot redirect
	// it to a different session.
	sessKey    string
	klaxID     string
	acceptedAt int64
	origin     inbound.Origin
}

// ensurePath makes sure PATH includes the directory of the running binary.
// This is needed when klax runs as a systemd service where PATH is minimal.
func ensurePath() {
	current := os.Getenv("PATH")
	dirs := make(map[string]bool)
	for _, d := range filepath.SplitList(current) {
		dirs[d] = true
	}

	if exe, err := os.Executable(); err == nil {
		if d := filepath.Dir(exe); d != "" && !dirs[d] {
			if current == "" {
				_ = os.Setenv("PATH", d)
			} else {
				_ = os.Setenv("PATH", d+string(os.PathListSeparator)+current)
			}
		}
	}
}

func runDaemon() {
	ensurePath()
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("cannot load config: %v\nRun 'klax setup' first.", err)
	}
	if !hasConfiguredTransport(cfg) {
		log.Fatal("no tokens configured. Run 'klax setup'.")
	}
	d, err := openDaemon(cfg)
	if err != nil {
		log.Fatal(err)
	}
	writePID()
	log.Printf("klax %s started (pid %d)", version, os.Getpid())

	// The marker distinguishes a completed install from every other kind of process start.
	// Keep that fact in the new process after removing the marker so every UI tab reads the same
	// canonical startup outcome from /api/state instead of inferring it from browser-local state.
	m := readMarker()
	startupKind, text := startupNotice(m)
	d.startupKind = startupKind
	if m != nil {
		removeMarker()
	}
	// Handle SIGTERM/SIGINT for graceful shutdown.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		sig := <-sigCh
		log.Printf("received %v, draining...", sig)
		d.startDrain("signal")
	}()

	// Watch for restart marker (runs after startup marker is cleared).
	go d.watchMarker()

	// Re-enqueue durably-accepted messages left by a previous run (a crash or an
	// accept-during-drain restart) before any transport starts taking new traffic:
	// a message recovered from a previous run must run before newly accepted ones.
	d.replayDurableQueues()

	if _, ok := d.channels[uiPrefix]; ok {
		d.startPoll(uiPrefix) // first: it depends on no remote platform
	}
	d.announceStartup(text)
	for _, name := range messengers {
		d.connect(name)
	}

	// Block forever (goroutines do the work).
	select {}
}

// openDaemon opens the stores, brings what is stored under older keys to the current ones and
// prepares the channels. Nothing runs yet.
func openDaemon(cfg *config.Config) (*daemon, error) {
	if err := sessfiles.MigrateStore(); err != nil {
		return nil, fmt.Errorf("cannot migrate the session store: %w", err)
	}
	store, err := session.LoadStore()
	if err != nil {
		return nil, fmt.Errorf("cannot load sessions: %w", err)
	}
	models, err := modelcatalog.Open(filepath.Join(session.StoreDir(), "models.json"))
	if err != nil {
		return nil, fmt.Errorf("cannot load model catalog: %w", err)
	}
	d := &daemon{
		system:     newSystemState(time.Now()),
		models:     models,
		cfg:        cfg,
		state:      session.LoadState(),
		disabled:   make(map[string]bool),
		pollCtx:    make(map[string]context.CancelFunc),
		connecting: make(map[string]bool),
		store:      store,
		runners:    make(map[runnerKey]*sessionRunner),
		sendPause:  make(map[string]time.Time),
		sendFails:  make(map[string]int),
		chatEvents: make(map[string]uint64),
		identities: make(map[string]string),
		groupChats: make(map[string]groupMode),
	}
	d.tgRich.Store(cfg.TelegramRich)
	for _, name := range cfg.DisabledTransports {
		d.disabled[name] = true
	}
	for _, u := range cfg.Users {
		for _, chatID := range u.DirectChats() {
			d.identities[strings.ToLower(chatID)] = u.ID
		}
	}
	if err := d.migrateSessionKeys(); err != nil {
		return nil, err
	}
	d.loadGroups()
	return d, d.openChannels()
}

// migrateSessionKeys brings sessions stored under a messenger's chat id to their canonical user.
func (d *daemon) migrateSessionKeys() error {
	// A flat store belongs to the first allowed Telegram user.
	if len(d.cfg.AllowedUsers) > 0 {
		key := d.sessionKey(fmt.Sprintf("tg:%d", d.cfg.AllowedUsers[0]))
		if migrated, err := d.store.MigrateTo(key); err != nil {
			return fmt.Errorf("migrate session key: %w", err)
		} else if migrated {
			log.Printf("migrated legacy sessions to %s", key)
		}
	}
	for _, u := range d.cfg.Users {
		keys := u.DirectChats()
		if u.TelegramID != 0 {
			keys = append(keys, strconv.FormatInt(u.TelegramID, 10)) // legacy, without a prefix
		}
		if u.MaxID != 0 {
			keys = append(keys, fmt.Sprintf("max:%d", u.MaxID)) // legacy prefix
		}
		if merged, err := d.store.MergeKeys("user:"+u.ID, keys); err != nil {
			return fmt.Errorf("merge session keys: %w", err)
		} else if merged {
			log.Printf("merged sessions into user:%s", u.ID)
		}
	}
	return nil
}

// loadGroups reads the group modes of the config. A YM thread listed there moves to its sessions.
func (d *daemon) loadGroups() {
	threads := false
	groups := d.cfg.GroupChats[:0]
	for _, gc := range d.cfg.GroupChats {
		g := groupMode{cwd: gc.CWD, verbose: gc.Verbose == nil || *gc.Verbose}
		if !isYMThreadChatID(gc.ID) {
			groups = append(groups, gc)
			d.groupChats[gc.ID] = g
			continue
		}
		threads = true
		if def := d.store.ScopeDefaults(gc.ID); def.CWD != "" {
			g.cwd = def.CWD
		}
		d.setGroup(gc.ID, g, true)
	}
	if !threads {
		return
	}
	d.cfg.GroupChats = groups
	if err := config.Save(d.cfg); err != nil {
		log.Printf("remove migrated YM threads from config: %v", err)
	}
}

func startupNotice(marker *restartMarker) (kind, text string) {
	if marker != nil && marker.Reason == "update" {
		return "installed", fmt.Sprintf("✅ Установлен klax v%s", version)
	}
	return "started", fmt.Sprintf("✅ Запущен klax v%s", version)
}

// startDrain puts the daemon into draining mode.
// Waits for the current task AND queued tasks to finish before shutting down.
func (d *daemon) startDrain(reason string) {
	d.mu.Lock()
	if d.draining {
		d.mu.Unlock()
		return
	}
	d.draining = true
	d.mu.Unlock()

	log.Printf("drain started (reason: %s)", reason)
	if readMarker() == nil {
		writeMarker(reason)
	}
	uiNotice := d.notifyAllUsers("🔄 Сервис перезапускается...")

	// Kick processing on all session runners that have queued messages.
	d.runnersMu.Lock()
	for _, sr := range d.runners {
		sr.mu.Lock()
		hasItems := len(sr.queue) > 0 && !sr.processing
		sr.mu.Unlock()
		if hasItems {
			go d.processSessionQueue(sr)
		}
	}
	d.runnersMu.Unlock()

	// KLAX UPDATE INVARIANT — set the marker and WAIT FOREVER. We NEVER force a restart out from under
	// a live run: an active session (notably a long-lived agent conversation running THROUGH this
	// daemon — its turn IS the run we are draining) is waited on unconditionally, never cut mid-turn.
	// The canonical `klax update` flow is: write the marker, report, and END THE TURN — the run then
	// frees on its own and the drain completes, so systemd picks up the new binary. A bounded/forced
	// restart would sever a turn "на ровном месте"; that is exactly the behaviour this invariant bans.
	log.Println("waiting for all sessions to drain...")
	// The wait is unbounded (invariant above), but NOT silent: while a run is still active, log a
	// periodic heartbeat naming the busy chats so an operator watching `klax update` hang can see WHY
	// and which session to `/abort` if one has genuinely wedged. This forces nothing — it only makes
	// the wait diagnosable instead of a single line printed once at drain start.
	done := make(chan struct{})
	go func() { d.drainWg.Wait(); close(done) }()
	waitStart := time.Now()
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-done:
			log.Println("all sessions drained")
			if d.uiHub != nil {
				d.uiHub.waitPollsPast(uiNotice, 2*time.Second)
			}
			d.shutdown()
			return
		case <-tick.C:
			busy := d.busyChats()
			log.Printf("still draining after %s — %d session(s) active%s; /abort a wedged chat to unstick",
				time.Since(waitStart).Round(time.Second), len(busy), formatBusyChats(busy))
		}
	}
}

// busyChats lists the chat ids with an active (running or queued) runner — used only for the drain
// heartbeat log so an operator can see which session is holding up a restart.
func (d *daemon) busyChats() []string {
	d.runnersMu.Lock()
	defer d.runnersMu.Unlock()
	var out []string
	for key, sr := range d.runners {
		sr.mu.Lock()
		active := sr.processing || len(sr.queue) > 0 || sr.runner.IsBusy()
		sr.mu.Unlock()
		if active {
			out = append(out, key.sk)
		}
	}
	return out
}

func formatBusyChats(chats []string) string {
	if len(chats) == 0 {
		return ""
	}
	return " [" + strings.Join(chats, ", ") + "]"
}

func (d *daemon) saveStore() {
	if err := d.store.Save(); err != nil {
		log.Printf("save sessions: %v", err)
	}
}

func (d *daemon) saveState() {
	if err := d.state.Save(); err != nil {
		log.Printf("save state: %v", err)
	}
}

func (d *daemon) shutdown() {
	log.Println("shutting down")
	removePID()
	os.Exit(0)
}

func (d *daemon) isDraining() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.draining
}

func (d *daemon) bumpChatActivity(chatID string) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.chatEvents[chatID]++
	return d.chatEvents[chatID]
}

func (d *daemon) chatActivity(chatID string) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.chatEvents[chatID]
}

func (d *daemon) watchMarker() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if d.isDraining() {
			return
		}
		if m := readMarker(); m != nil {
			// A UI-triggered install writes the marker before its goroutine records and broadcasts
			// the result. Let that ONE owner finish first; the next tick starts the normal drain.
			if d.systemUpdateRunning() {
				continue
			}
			log.Printf("restart marker found (reason: %s)", m.Reason)
			d.startDrain(m.Reason)
			return
		}
	}
}
