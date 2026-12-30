package main

import (
	"cmp"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/PiDmitrius/klax/internal/session"
)

// settingsPatch is a partial change of a session's settings: only non-nil fields are applied. The
// page sends one field per request (apply-on-change) and a chat one per command, but any
// combination is accepted.
type settingsPatch struct {
	Name           *string `json:"name"`
	Backend        *string `json:"backend"`
	ModelRequested *string `json:"model_requested"`
	Think          *string `json:"think"`
	CWD            *string `json:"cwd"`
	// Groups is a whole-set replacement (the settings field edits the list as one value), so an
	// empty non-nil slice clears every group.
	Groups *[]string `json:"groups"`

	unlistedModel bool // /model takes a name the catalog does not have
}

func (p settingsPatch) touchesRun() bool {
	return p.Backend != nil || p.ModelRequested != nil || p.Think != nil
}

// resolvedPatch is a patch on its way to a session: resolvePatch reads the disk, checkPatch compares
// it with the session as it is under the store lock, apply only writes. An existing session and a
// new one take the same way, so there is one set of rules.
type resolvedPatch struct {
	p              settingsPatch
	name, cwd      string
	backend        string // in effect after the patch
	backendChanged bool
	groups         []string
}

func resolvePatch(p settingsPatch) (resolvedPatch, error) {
	r := resolvedPatch{p: p}
	if p.CWD != nil {
		cwd, err := resolveWorkingDir(*p.CWD)
		if err != nil {
			return r, &uiErr{status: http.StatusBadRequest, msg: err.Error()}
		}
		r.cwd = cwd
	}
	return r, nil
}

// checkPatch validates a patch against `cur` (`backend` = its effective backend). A run-affecting
// change is refused while the session is busy. Backend and cwd are locked once the first message has
// been sent: a resumed run's transcript belongs to its backend and is looked up by the process's
// working directory.
func (d *daemon) checkPatch(r *resolvedPatch, cur *session.Session, backend string, busy bool) error {
	p := r.p
	r.backend = backend
	if p.Name != nil {
		r.name = strings.TrimSpace(*p.Name)
		if r.name == "" {
			return &uiErr{status: http.StatusBadRequest, msg: "Имя не может быть пустым"}
		}
	}
	if p.CWD != nil && cur.Messages > 0 {
		return &uiErr{status: http.StatusConflict, code: "cwd-locked", msg: "Рабочую директорию нельзя изменить после первого сообщения."}
	}
	if busy && (p.touchesRun() || p.CWD != nil) {
		return &uiErr{status: http.StatusConflict, code: "session-busy", msg: "Сессия занята — параметры запуска нельзя менять до завершения."}
	}
	if p.Backend != nil && *p.Backend != backend {
		if *p.Backend != "claude" && *p.Backend != "codex" {
			return &uiErr{status: http.StatusBadRequest, msg: "Движок: claude или codex"}
		}
		if cur.Messages > 0 {
			return &uiErr{status: http.StatusConflict, code: "backend-locked", msg: "Движок нельзя изменить после первого сообщения."}
		}
		r.backend = *p.Backend
		r.backendChanged = true
	}
	// model/think are validated against the EFFECTIVE (possibly new) backend.
	if p.ModelRequested != nil && *p.ModelRequested != "" && !p.unlistedModel && (r.backendChanged || *p.ModelRequested != cur.ModelRequested) && !validOption(d.modelsForBackend(r.backend), *p.ModelRequested) {
		return &uiErr{status: http.StatusBadRequest, msg: "Неизвестная модель"}
	}
	model := cur.ModelRequested
	if r.backendChanged {
		model = ""
	}
	if p.ModelRequested != nil {
		model = *p.ModelRequested
	}
	efforts := d.effortsForModel(r.backend, model)
	if p.Think != nil && *p.Think != "" && (r.backendChanged || model != cur.ModelRequested || *p.Think != cur.Think) && !validOption(efforts, *p.Think) {
		return &uiErr{status: http.StatusBadRequest, msg: "Неизвестный уровень мышления"}
	}
	if p.Think == nil && p.ModelRequested != nil && model != cur.ModelRequested && !validOption(efforts, cur.Think) {
		r.p.Think = new(string)
	}
	if p.Groups != nil {
		// A group is a view label, not a run parameter: free to change at any time, busy or not.
		groups, err := session.NormalizeGroups(*p.Groups)
		if err != nil {
			return &uiErr{status: http.StatusBadRequest, msg: err.Error()}
		}
		r.groups = groups
	}
	return nil
}

func (r *resolvedPatch) apply(cur *session.Session) {
	if r.p.Name != nil {
		cur.Name = r.name
	}
	if r.backendChanged {
		cur.RunSettings = session.RunSettings{Backend: r.backend} // model and think are backend-specific
	}
	if r.p.ModelRequested != nil {
		cur.ModelRequested = *r.p.ModelRequested
	}
	if r.p.Think != nil {
		cur.Think = *r.p.Think
	}
	if r.p.CWD != nil {
		cur.CWD = r.cwd
	}
	if r.p.Groups != nil {
		cur.Groups = r.groups
	}
}

// leave makes the settings of a session the template of the chat's next ones.
func (r *resolvedPatch) leave(sess *session.Session, def *session.ScopeDefaults) {
	if r.p.touchesRun() {
		def.RunSettings = sess.RunSettings
		def.Backend = r.backend
	}
	if r.p.CWD != nil {
		def.CWD = sess.CWD
	}
}

// changeSettings applies a patch to one session, saves it and pushes the updated strip. With `next` the
// chat's next session starts the same way; on the page each tab is configured by itself.
func (d *daemon) changeSettings(sk, klaxID string, p settingsPatch, next bool) (*session.Session, error) {
	r, err := resolvePatch(p)
	if err != nil {
		return nil, err
	}
	if d.store.Get(sk, klaxID) == nil {
		return nil, session.ErrSessionNotFound
	}
	sr := d.getRunner(sk, klaxID)
	sr.acceptMu.Lock() // a session at rest stays so: it can accept no message
	defer sr.acceptMu.Unlock()
	busy := d.isSessionBusy(sk, klaxID)
	sess, err := d.store.UpdateSessionPersisted(sk, klaxID, func(cur *session.Session, def *session.ScopeDefaults) error {
		if err := d.checkPatch(&r, cur, resolveSessionBackend(cur, def, d.cfg.GetDefaultBackend()), busy); err != nil {
			return err
		}
		r.apply(cur)
		if next {
			r.leave(cur, def)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	d.broadcastSessions(sk)
	return sess, nil
}

// createSession adds a session configured by the chat's template and the patch and makes what came
// out the template of the next one. A refused patch or a failed save creates nothing.
func (d *daemon) createSession(sk, chatID string, p settingsPatch) (*session.Session, error) {
	r, err := resolvePatch(p)
	if err != nil {
		return nil, err
	}
	cwd := d.defaultSessionCWD(chatID, sk)
	sess, err := d.store.AddPersisted(sk, func(def *session.ScopeDefaults) (*session.Session, error) {
		sess := &session.Session{Name: "session", CWD: cmp.Or(def.CWD, cwd), RunSettings: def.RunSettings}
		sess.Backend = resolveSessionBackend(nil, def, d.cfg.GetDefaultBackend())
		if err := d.checkPatch(&r, sess, sess.Backend, false); err != nil { // a new session is never busy or locked
			return nil, err
		}
		r.apply(sess)
		r.leave(sess, def)
		return sess, nil
	})
	var refused *uiErr
	switch {
	case errors.As(err, &refused):
		return nil, err
	case err != nil:
		log.Printf("save new session (%s): %v", sk, err)
		return nil, &uiErr{status: http.StatusInternalServerError, msg: "Не удалось сохранить сессию"}
	}
	d.broadcastSessions(sk)
	return sess, nil
}

// ensureSession gives a chat its first session. When it cannot be saved the chat goes without one, and
// what needs it says so.
func (d *daemon) ensureSession(chatID, sk string) {
	if d.store.Active(sk) != nil {
		return
	}
	if err := d.store.Ensure(sk, "default", d.defaultSessionCWD(chatID, sk), d.fallbackScopeDefaults()); err != nil {
		log.Printf("save first session (%s): %v", sk, err)
	}
}

// defaultSessionCWD resolves the working directory a fresh session would inherit
// (explicit /cwd default → chat cwd → user default → config default → home).
func (d *daemon) defaultSessionCWD(chatID, sk string) string {
	if cwd := d.scopeDefaults(sk).CWD; cwd != "" {
		return cwd
	}
	cwd := d.sessionCWD(chatID)
	if cwd == "" {
		cwd = d.userDefaultCWD(sk)
	}
	if cwd == "" {
		cwd = d.cfg.DefaultCWD
	}
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	return cwd
}

func (d *daemon) userDefaultCWD(sk string) string {
	if d.cfg == nil {
		return ""
	}
	const prefix = "user:"
	if !strings.HasPrefix(sk, prefix) {
		return ""
	}
	id := strings.TrimPrefix(sk, prefix)
	for _, u := range d.cfg.Users {
		if u.ID == id {
			cwd := strings.TrimSpace(u.CWD)
			if cwd == "" {
				return ""
			}
			resolved, err := resolveWorkingDir(cwd)
			if err != nil {
				log.Printf("user cwd ignored for %s: %v", sk, err)
				return ""
			}
			return resolved
		}
	}
	return ""
}
