package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/PiDmitrius/klax/internal/modelcatalog"
	"github.com/PiDmitrius/klax/internal/session"
)

// uiSettingsOption is one selectable value (backend, model, effort) plus its
// human label, as rendered in the session-settings dialog's dropdowns.
type uiSettingsOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// uiSettings is the full per-session settings view the dialog renders from. It
// carries the current values, the option lists for the session's current
// backend, and the guards (busy/backend-locked). Context usage is NOT here — it
// lives inline in the chat, so the dialog no longer duplicates it.
type uiSettings struct {
	KlaxID         string `json:"klax_id,omitempty"` // absent for the new-session draft
	Name           string `json:"name"`
	Backend        string `json:"backend"`
	ModelRequested string `json:"model_requested"` // "" = backend default
	Think          string `json:"think"`           // "" = backend default
	// Facts shown as "additional parameters": the model the backend last answered with (may differ
	// from the requested default) and the backend session id. Both empty until the first response.
	ModelUsed     string               `json:"model_used,omitempty"`
	BackendID     string               `json:"backend_id,omitempty"`
	CWD           string               `json:"cwd"` // absolute; the UI abbreviates it with home
	Busy          bool                 `json:"busy"`
	BackendLocked bool                 `json:"backend_locked"` // first message already sent
	CWDLocked     bool                 `json:"cwd_locked"`     // first message already sent
	Backends      []uiSettingsOption   `json:"backends"`
	Models        []modelcatalog.Model `json:"models"`
	// Groups this session belongs to. The set of EXISTING names is deliberately not sent: the client
	// already derives it from the sessions snapshot for the scope menu, and a second derivation here
	// would order Cyrillic differently (Go lowercases and compares bytes; the browser uses
	// localeCompare), so the two surfaces would disagree.
	Groups []string `json:"groups"`
}

// uiErr carries an HTTP status alongside a user-facing message so the settings
// handler can surface a precise reason (busy, locked, bad value) to the dialog.
type uiErr struct {
	status int
	msg    string
	code   string
}

func (e *uiErr) Error() string { return e.msg }

// settingsFail reports a rejected settings change (invalid-settings) or a failed save.
func settingsFail(w http.ResponseWriter, err error) {
	ue, ok := err.(*uiErr)
	switch {
	case errors.Is(err, session.ErrSessionNotFound):
		writeAPIError(w, apiFailure("session-not-found"))
	case ok && ue.status < http.StatusInternalServerError:
		code := ue.code
		if code == "" {
			code = "invalid-settings"
		}
		apiFail(w, ue.status, code, ue.msg)
	case ok:
		apiFail(w, ue.status, "settings-save-failed", ue.msg)
	default:
		log.Printf("save UI settings: %v", err)
		writeAPIError(w, apiFailure("settings-save-failed"))
	}
}

func validOption(entries []modelEntry, value string) bool {
	for _, e := range entries {
		if e.model == value {
			return true
		}
	}
	return false
}

// uiSessionSettings builds the settings view for one session (by klax_id).
func (d *daemon) uiSessionSettings(sk string, klaxID string) (*uiSettings, bool) {
	sess := d.store.Get(sk, klaxID)
	if sess == nil {
		return nil, false
	}
	backend := d.backendName(sk, sess)
	return &uiSettings{
		KlaxID:         sess.KlaxID,
		Name:           sess.Name,
		Backend:        backend,
		ModelRequested: sess.ModelRequested,
		Think:          sess.Think,
		ModelUsed:      sess.ModelUsed,
		BackendID:      sess.BackendID,
		CWD:            sess.CWD,
		Busy:           d.isSessionBusy(sk, klaxID),
		BackendLocked:  sess.Messages > 0,
		CWDLocked:      sess.Messages > 0,
		Backends:       []uiSettingsOption{{Value: "claude", Label: "Claude"}, {Value: "codex", Label: "Codex"}},
		Models:         d.models.Models(backend),
		Groups:         append([]string{}, sess.Groups...),
	}, true
}

// uiDraftSettings builds the settings view for the "new session" draft dialog — a
// session that does not exist yet (no klax_id). It mirrors exactly what createSession
// would seed (scope-default backend/model/think + the default cwd).
// backendOverride previews a different backend's option lists while the draft is open;
// switching backends resets the model/think choices (they are backend-specific).
func (d *daemon) uiDraftSettings(sk, chatID, backendOverride string) *uiSettings {
	// Seed the draft from the SCOPE DEFAULTS — the durable per-chat "new session template" that the
	// messenger also uses (createSession reads and writes it, and so do /backend, /model, …).
	// This is what makes a draft inherit the last-configured session GENERALLY: the template survives
	// deleting that session, so a new draft never falls back to some other surviving tab's settings.
	def := d.scopeDefaults(sk)
	backend := d.backendName(sk, nil)
	model, think := def.ModelRequested, def.Think
	if backendOverride == "claude" || backendOverride == "codex" {
		if backendOverride != backend {
			// A previewed backend that differs: its model/think lists don't apply, so reset
			// those (mirrors the server's backend-switch reset for a real session).
			model, think = "", ""
		}
		backend = backendOverride
	}
	return &uiSettings{
		Name:           "",
		Backend:        backend,
		ModelRequested: model,
		Think:          think,
		CWD:            d.defaultSessionCWD(chatID, sk),
		Backends:       []uiSettingsOption{{Value: "claude", Label: "Claude"}, {Value: "codex", Label: "Codex"}},
		Models:         d.models.Models(backend),
		Groups:         []string{},
	}
}

// handleSettings serves the per-session settings dialog: GET returns the view
// for ?klax_id=<klax_id> (no klax_id: the new-session draft); POST applies a settingsPatch and returns the
// refreshed view (so the dialog re-renders from the authoritative state — e.g.
// the new backend's model list after a backend switch).
func (s *uiServer) handleSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := s.auth(r)
	if !ok {
		apiFail(w, http.StatusUnauthorized, "unauthorized", "Требуется авторизация")
		return
	}
	sk := s.d.sessionKey(s.chatID(user))
	switch r.Method {
	case http.MethodGet:
		if !r.URL.Query().Has("klax_id") { // the "new session" draft view: no session exists yet
			w.Header().Set("Content-Type", "application/json")
			settings := s.d.uiDraftSettings(sk, s.chatID(user), r.URL.Query().Get("backend"))
			_ = json.NewEncoder(w).Encode(settings)
			return
		}
		settings, ok := s.d.uiSessionSettings(sk, r.URL.Query().Get("klax_id"))
		if !ok {
			writeAPIError(w, apiFailure("session-not-found"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(settings)
	case http.MethodPost:
		var body struct {
			KlaxID string `json:"klax_id"`
			settingsPatch
		}
		if err := decodeAPIRequest(r.Body, &body, false); err != nil {
			apiFail(w, http.StatusBadRequest, "bad-request", "Некорректный запрос")
			return
		}
		if body.KlaxID == "" {
			writeAPIError(w, apiFailure("session-not-found"))
			return
		}
		if !s.requireSession(w, sk, body.KlaxID) {
			return
		}
		if _, err := s.d.changeSettings(sk, body.KlaxID, body.settingsPatch); err != nil {
			settingsFail(w, err)
			return
		}
		settings, ok := s.d.uiSessionSettings(sk, body.KlaxID)
		if !ok {
			writeAPIError(w, apiFailure("session-not-found"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(settings)
	default:
		apiFail(w, http.StatusMethodNotAllowed, "method-not-allowed", "Метод не поддерживается")
	}
}
