// Package session manages coding sessions. A mutation holds the store lock through saving and restores
// the prior value on failure; an unchanged one does not write. UpdateSession leaves saving to its caller.
package session

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/PiDmitrius/klax/internal/durable"
	"github.com/PiDmitrius/klax/internal/ids"
)

// RunSettings is what a session runs with, as the user chose it: "" is the default.
type RunSettings struct {
	Backend        string `json:"backend,omitempty"`
	ModelRequested string `json:"model_requested,omitempty"`
	Think          string `json:"think,omitempty"`
}

// ScopeDefaults is a chat's template for its next session, and the state of its group mode.
type ScopeDefaults struct {
	RunSettings
	CWD string `json:"cwd,omitempty"`
	// YM threads inherit group mode once, then evolve independently. Keep that
	// per-thread state with the thread's sessions instead of materializing every
	// discovered thread in config.json's explicit group_chats registry.
	GroupMode           *bool  `json:"group_mode,omitempty"`
	GroupVerbose        *bool  `json:"group_verbose,omitempty"`
	GroupAttachmentMode string `json:"group_attachment_mode,omitempty"` // "off" | "on" (default) | "any"
}

type Session struct {
	KlaxID    string `json:"klax_id"`              // opaque session id (internal/ids), unique across the store
	BackendID string `json:"backend_id,omitempty"` // backend session identity (claude session / codex thread)
	Name      string `json:"name"`
	CWD       string `json:"cwd"`
	LastUsed  int64  `json:"last_used"` // unix timestamp
	Active    bool   `json:"active"`    // the chat's selected session
	RunSettings
	ModelUsed     string `json:"model_used,omitempty"` // model the backend last reported
	ContextWindow int    `json:"ctx_window,omitempty"`
	ContextUsed   int    `json:"ctx_used,omitempty"`
	Messages      int    `json:"messages"` // user message count
	// Groups label a session for the UI's filtered views (one browser tab per group). A pure view
	// filter: never a second source of order or session state, and never a place for computed
	// "is:*" views, which are derived from live facts instead of stored here. A session may belong
	// to several groups.
	Groups []string `json:"groups,omitempty"`
	// Durable read positions "<turn_seq>.<block_seq>" per access role: the highest block the user
	// has read, so unread state survives reloads and restarts; block -1 is the turn's user message.
	// Empty means nothing read yet.
	ReadPos   string `json:"read_pos,omitempty"`
	ReadPosRO string `json:"read_pos_ro,omitempty"`
}

// FormatReadPos renders a read position.
func FormatReadPos(turn int64, block int) string {
	if turn == 0 && block == 0 {
		return ""
	}
	return strconv.FormatInt(turn, 10) + "." + strconv.Itoa(block)
}

// ParseReadPos reads "<turn_seq>.<block_seq>"; the empty string is the start (0, 0).
func ParseReadPos(v string) (turn int64, block int, err error) {
	if v == "" {
		return 0, 0, nil
	}
	t, b, ok := strings.Cut(v, ".")
	if !ok {
		return 0, 0, fmt.Errorf("read_pos %q: want <turn_seq>.<block_seq>", v)
	}
	if turn, err = strconv.ParseInt(t, 10, 64); err == nil {
		block, err = strconv.Atoi(b)
	}
	if err != nil || block < -1 {
		return 0, 0, fmt.Errorf("read_pos %q: want <turn_seq>.<block_seq>", v)
	}
	return turn, block, nil
}

// ReadPosition selects the durable read position for the access role, independent of token rotation.
func (s *Session) ReadPosition(readOnly bool) (int64, int) {
	v := s.ReadPos
	if readOnly {
		v = s.ReadPosRO
	}
	turn, block, _ := ParseReadPos(v)
	return turn, block
}

// AdvanceReadPos raises the role's read position; it never moves back.
func (s *Session) AdvanceReadPos(readOnly bool, turn int64, block int) bool {
	t, b := s.ReadPosition(readOnly)
	if turn < t || (turn == t && block <= b) {
		return false
	}
	if readOnly {
		s.ReadPosRO = FormatReadPos(turn, block)
	} else {
		s.ReadPos = FormatReadPos(turn, block)
	}
	return true
}

type ChatSessions struct {
	Sessions []*Session `json:"sessions"`
}

type Store struct {
	mu    sync.Mutex
	Chats map[string]*ChatSessions  `json:"chats"`
	Scope map[string]*ScopeDefaults `json:"scope_defaults,omitempty"`
	path  string
}

// newKlaxID returns an id no session in the store holds. Caller holds s.mu.
func (s *Store) newKlaxID() string {
	for {
		id := ids.New()
		if !s.hasKlaxIDLocked(id) {
			return id
		}
	}
}

func (s *Store) hasKlaxIDLocked(id string) bool {
	for _, cs := range s.Chats {
		for _, sess := range cs.Sessions {
			if sess != nil && sess.KlaxID == id {
				return true
			}
		}
	}
	return false
}

func cloneSession(sess *Session) *Session {
	if sess == nil {
		return nil
	}
	cp := *sess
	if len(sess.Groups) > 0 { // a shared backing array would let a caller mutate the stored session
		cp.Groups = append([]string(nil), sess.Groups...)
	}
	return &cp
}

func cloneDefaults(def *ScopeDefaults) *ScopeDefaults {
	if def == nil {
		return nil
	}
	cp := *def
	if def.GroupMode != nil {
		enabled := *def.GroupMode
		cp.GroupMode = &enabled
	}
	if def.GroupVerbose != nil {
		verbose := *def.GroupVerbose
		cp.GroupVerbose = &verbose
	}
	return &cp
}

func cloneSessions(sessions []*Session) []*Session {
	if len(sessions) == 0 {
		return nil
	}
	out := make([]*Session, len(sessions))
	for i, sess := range sessions {
		out[i] = cloneSession(sess)
	}
	return out
}

func StoreDir() string {
	if d := os.Getenv("KLAX_DATA_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "klax")
}

// ErrLegacyStore means sessions.json is still in the pre-klax_id format: the store migration
// (sessfiles.MigrateStore) must run before the store is loaded.
var ErrLegacyStore = errors.New("sessions.json is in the legacy format; run the store migration first")

func LoadStore() (*Store, error) {
	path := filepath.Join(StoreDir(), "sessions.json")
	s := &Store{path: path, Chats: make(map[string]*ChatSessions), Scope: make(map[string]*ScopeDefaults)}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if IsLegacy(data) {
		return nil, ErrLegacyStore
	}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, err
	}
	s.normalize()
	return s, nil
}

// IsLegacy reports whether a sessions.json payload predates klax_id: a flat or high-water store,
// a session without klax_id, or a template with the old field names.
func IsLegacy(data []byte) bool {
	var top map[string]json.RawMessage
	if json.Unmarshal(data, &top) != nil {
		return false
	}
	if _, ok := top["high_water"]; ok {
		return true
	}
	if _, ok := top["sessions"]; ok {
		return true
	}
	var chats map[string]struct {
		Sessions []map[string]json.RawMessage `json:"sessions"`
	}
	json.Unmarshal(top["chats"], &chats)
	for _, cs := range chats {
		for _, sess := range cs.Sessions {
			if _, ok := sess["klax_id"]; !ok {
				return true
			}
		}
	}
	var scope map[string]map[string]json.RawMessage
	json.Unmarshal(top["scope_defaults"], &scope)
	for _, def := range scope {
		for _, k := range []string{"model", "group_attachments"} {
			if _, ok := def[k]; ok {
				return true
			}
		}
	}
	return false
}

// MigrateTo moves legacy sessions to the given chatID.
func (s *Store) MigrateTo(chatID string) (bool, error) {
	return s.MergeKeys(chatID, []string{"_migrated"})
}

// MergeKeys merges sessions from oldKeys into targetKey.
// Directories are moved durably before metadata is saved. A failed startup migration
// must be retried before any session stores are opened.
func (s *Store) MergeKeys(targetKey string, oldKeys []string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	merged := false
	for _, old := range oldKeys {
		if cs, ok := s.Chats[old]; ok && old != targetKey {
			merged = true
			if err := moveSessionDirs(old, targetKey, cs.Sessions); err != nil {
				return false, err
			}
		}
	}
	if !merged {
		return false, nil
	}
	prior := s.Chats
	s.Chats = make(map[string]*ChatSessions, len(prior))
	for key, cs := range prior {
		s.Chats[key] = &ChatSessions{Sessions: cloneSessions(cs.Sessions)}
	}
	target := s.chat(targetKey)
	for _, old := range oldKeys {
		cs, ok := s.Chats[old]
		if !ok || old == targetKey {
			continue
		}
		target.Sessions = append(target.Sessions, cs.Sessions...)
		delete(s.Chats, old)
	}
	// Ensure at most one session is active.
	foundActive := false
	for i := len(target.Sessions) - 1; i >= 0; i-- {
		if target.Sessions[i].Active {
			if foundActive {
				target.Sessions[i].Active = false
			}
			foundActive = true
		}
	}
	if err := s.saveLocked(); err != nil {
		s.Chats = prior
		return false, err
	}
	return true, nil
}

func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	payload := struct {
		Chats map[string]*ChatSessions  `json:"chats"`
		Scope map[string]*ScopeDefaults `json:"scope_defaults,omitempty"`
	}{
		Chats: make(map[string]*ChatSessions, len(s.Chats)),
		Scope: make(map[string]*ScopeDefaults, len(s.Scope)),
	}
	for key, chat := range s.Chats {
		payload.Chats[key] = &ChatSessions{Sessions: cloneSessions(chat.Sessions)}
	}
	for key, def := range s.Scope {
		payload.Scope[key] = cloneDefaults(def)
	}

	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return durable.WriteFile(s.path, data, 0600)
}

func (s *Store) chat(chatID string) *ChatSessions {
	cs, ok := s.Chats[chatID]
	if !ok {
		cs = &ChatSessions{}
		s.Chats[chatID] = cs
	}
	return cs
}

func (s *Store) scope(chatID string) *ScopeDefaults {
	def, ok := s.Scope[chatID]
	if !ok {
		def = &ScopeDefaults{}
		s.Scope[chatID] = def
	}
	return def
}

func (s *Store) normalize() {
	if s.Chats == nil {
		s.Chats = make(map[string]*ChatSessions)
	}
	if s.Scope == nil {
		s.Scope = make(map[string]*ScopeDefaults)
	}
	for key, chat := range s.Chats {
		if chat == nil {
			s.Chats[key] = &ChatSessions{}
			continue
		}
		if chat.Sessions == nil {
			chat.Sessions = []*Session{}
		}
		def := s.scope(key)
		for _, sess := range chat.Sessions {
			if sess == nil {
				continue
			}
			if sess.Backend == "" && sess.Messages > 0 {
				sess.Backend = "claude"
			}
			if def.Backend == "" && sess.Backend != "" {
				def.Backend = sess.Backend
			}
		}
	}
}

// EachSession calls fn for every (chatID, klaxID) in the store under the lock — used at startup to
// rebuild derived indexes (e.g. the file-token index) from each session's on-disk state.
func (s *Store) EachSession(fn func(chatID, klaxID string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for chatID, cs := range s.Chats {
		for _, sess := range cs.Sessions {
			if sess != nil {
				fn(chatID, sess.KlaxID)
			}
		}
	}
}

func (s *Store) SessionsFor(chatID string) []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneSessions(s.chat(chatID).Sessions)
}

// BackendIDs includes every chat: two sessions can refer to the same transcript.
func (s *Store) BackendIDs() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make(map[string]bool)
	for _, chat := range s.Chats {
		for _, sess := range chat.Sessions {
			if sess != nil && sess.BackendID != "" {
				ids[sess.BackendID] = true
			}
		}
	}
	return ids
}

func (s *Store) Active(chatID string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.chat(chatID).Sessions {
		if sess.Active {
			return cloneSession(sess)
		}
	}
	return nil
}

func (s *Store) ScopeDefaults(chatID string) *ScopeDefaults {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneDefaults(s.scope(chatID))
}

func (s *Store) EnsureScopeDefaults(chatID string, fallback ScopeDefaults) *ScopeDefaults {
	s.mu.Lock()
	defer s.mu.Unlock()
	def := s.scope(chatID)
	if def.Backend == "" {
		def.Backend = fallback.Backend
	}
	return cloneDefaults(def)
}

// UpdateScopeDefaults changes the chat's template and saves it. A change that cannot be saved is undone.
func (s *Store) UpdateScopeDefaults(chatID string, fn func(*ScopeDefaults)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistChatLocked(chatID, func() error {
		fn(s.scope(chatID))
		return nil
	})
}

// ErrSessionNotFound is returned when klaxID has no match — e.g. the session was deleted
// between an earlier lookup and this call.
var ErrSessionNotFound = errors.New("session not found")

// UpdateSessionPersisted changes a session and the chat's template as one and saves them. Nothing
// changes when fn refuses or the save fails: fn sees both as they are now, whatever an earlier lookup
// has shown (e.g. Messages==0). The error is fn's own, a failed save's, or ErrSessionNotFound.
func (s *Store) UpdateSessionPersisted(chatID, klaxID string, fn func(*Session, *ScopeDefaults) error) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var updated *Session
	err := s.persistChatLocked(chatID, func() error {
		for _, sess := range s.chat(chatID).Sessions {
			if sess.KlaxID == klaxID {
				err := fn(sess, s.scope(chatID))
				updated = cloneSession(sess)
				return err
			}
		}
		return ErrSessionNotFound
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// persistChatLocked runs edit on the sessions and the template of a chat and saves what it has changed.
// Both are as before when edit or the save fails.
func (s *Store) persistChatLocked(chatID string, edit func() error) error {
	var chat *ChatSessions
	if cs, ok := s.Chats[chatID]; ok {
		chat = &ChatSessions{Sessions: cloneSessions(cs.Sessions)}
	}
	def := cloneDefaults(s.Scope[chatID])
	err := edit()
	if err == nil && !(reflect.DeepEqual(chat, s.Chats[chatID]) && reflect.DeepEqual(def, s.Scope[chatID])) {
		err = s.saveLocked()
	}
	if err != nil {
		restore(s.Chats, chatID, chat)
		restore(s.Scope, chatID, def)
	}
	return err
}

func restore[T any](m map[string]*T, key string, was *T) {
	if was == nil {
		delete(m, key)
	} else {
		m[key] = was
	}
}

func (s *Store) UpdateSession(chatID, klaxID string, fn func(*Session)) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.chat(chatID).Sessions {
		if sess.KlaxID == klaxID {
			fn(sess)
			return cloneSession(sess)
		}
	}
	return nil
}

// Get returns a clone of the session identified by klaxID within chatID.
// Returns nil if no matching session exists.
func (s *Store) Get(chatID, klaxID string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.chat(chatID).Sessions {
		if sess.KlaxID == klaxID {
			return cloneSession(sess)
		}
	}
	return nil
}

// Ensure gives a chat that has no active session one configured by the chat's template. `defaults` and
// `cwd` are for what the template leaves open.
func (s *Store) Ensure(chatID, name, cwd string, defaults ScopeDefaults) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistChatLocked(chatID, func() error {
		if slices.ContainsFunc(s.chat(chatID).Sessions, func(sess *Session) bool { return sess.Active }) {
			return nil
		}
		def := s.scope(chatID)
		def.Backend = cmp.Or(def.Backend, defaults.Backend)
		s.addLocked(chatID, &Session{Name: name, CWD: cmp.Or(def.CWD, cwd), RunSettings: def.RunSettings})
		return nil
	})
}

// addLocked makes sess the chat's active session under a new klax_id.
func (s *Store) addLocked(chatID string, sess *Session) {
	cs := s.chat(chatID)
	for _, existing := range cs.Sessions {
		existing.Active = false
	}
	sess.KlaxID, sess.Active = s.newKlaxID(), true
	cs.Sessions = append(cs.Sessions, sess)
}

// ReorderPersisted rearranges a chat's sessions to match the given order of klax ids (the tab
// strip's drag-and-drop). The order may be a SUBSET — a filtered group view drags only the tabs it
// shows — so the permutation is SLOT-PRESERVING: the positions the listed sessions occupied are
// refilled in the requested order, and every session not listed keeps its exact index.
//
// That is what makes one global order enough for every view: the relative order of any pair changes
// only if BOTH of them were listed, so dragging inside one group cannot disturb another group whose
// members it does not share.
//
// Unknown ids are ignored, so a stale client order can never drop or resurrect a tab. Returns true
// if the order actually changed.
func (s *Store) ReorderPersisted(chatID string, order []string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var changed bool
	err := s.persistChatLocked(chatID, func() error {
		changed = s.reorderLocked(chatID, order)
		return nil
	})
	return changed && err == nil, err
}

var ErrLastSession = errors.New("cannot close the last session")

func (s *Store) ClosePersisted(chatID, klaxID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistChatLocked(chatID, func() error {
		cs := s.chat(chatID)
		for idx, sess := range cs.Sessions {
			if sess.KlaxID != klaxID {
				continue
			}
			if len(cs.Sessions) <= 1 {
				return ErrLastSession
			}
			cs.Sessions = append(cs.Sessions[:idx], cs.Sessions[idx+1:]...)
			if sess.Active {
				cs.Sessions[0].Active = true
			}
			return nil
		}
		return ErrSessionNotFound
	})
}

func (s *Store) reorderLocked(chatID string, order []string) bool {
	cs := s.chat(chatID)
	if len(cs.Sessions) < 2 {
		return false
	}
	byID := make(map[string]*Session, len(cs.Sessions))
	for _, sess := range cs.Sessions {
		byID[sess.KlaxID] = sess
	}
	seq := make([]*Session, 0, len(order)) // listed sessions that really exist, request order, deduped
	listed := make(map[string]bool, len(order))
	for _, id := range order {
		sess := byID[id]
		if sess == nil || listed[id] {
			continue
		}
		listed[id] = true
		seq = append(seq, sess)
	}
	sorted := make([]*Session, len(cs.Sessions))
	copy(sorted, cs.Sessions)
	k := 0
	for i, sess := range cs.Sessions {
		if listed[sess.KlaxID] {
			sorted[i] = seq[k]
			k++
		}
	}
	changed := false
	for i := range sorted {
		if sorted[i] != cs.Sessions[i] {
			changed = true
			break
		}
	}
	if !changed {
		return false
	}
	cs.Sessions = sorted
	return true
}

// Switch makes the chat's session at idx the active one, or returns ErrSessionNotFound.
func (s *Store) Switch(chatID string, idx int) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var active *Session
	err := s.persistChatLocked(chatID, func() error {
		sessions := s.chat(chatID).Sessions
		if idx < 0 || idx >= len(sessions) {
			return ErrSessionNotFound
		}
		for i, sess := range sessions {
			sess.Active = i == idx
		}
		active = cloneSession(sessions[idx])
		return nil
	})
	if err != nil {
		return nil, err
	}
	return active, nil
}

// AddPersisted adds the session build makes under a new klax_id as the chat's active one and saves it
// along with what build has changed in the chat's template: of two concurrent creates the later one wins
// as a whole. Nothing changes when build refuses or the save fails. The store takes ownership of the session.
func (s *Store) AddPersisted(chatID string, build func(*ScopeDefaults) (*Session, error)) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var added *Session
	err := s.persistChatLocked(chatID, func() error {
		sess, err := build(s.scope(chatID))
		if err != nil {
			return err
		}
		s.addLocked(chatID, sess)
		added = cloneSession(sess)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return added, nil
}
