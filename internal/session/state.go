package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/PiDmitrius/klax/internal/durable"
)

// RateLimitState stores one rate limit (e.g. five_hour or seven_day).
type RateLimitState struct {
	Status         string  `json:"status,omitempty"`      // "allowed_warning" | "throttled" | "rejected"
	ResetsAt       int64   `json:"resets_at,omitempty"`   // unix timestamp
	Utilization    float64 `json:"utilization,omitempty"` // 0.0–1.0
	IsUsingOverage bool    `json:"overage,omitempty"`
}

// BackendState holds runtime state for a backend.
type BackendState struct {
	RateLimit5h *RateLimitState `json:"rl_5h,omitempty"`
	RateLimitWk *RateLimitState `json:"rl_wk,omitempty"`
}

// State holds runtime state (not user config, not session data).
// Stored in ~/.local/share/klax/state.json.
type State struct {
	mu        sync.Mutex
	path      string
	Backends  map[string]*BackendState `json:"backends,omitempty"`
	Positions map[string]string        `json:"positions,omitempty"` // messenger account → where its updates go on
}

func LoadState() *State {
	path := filepath.Join(StoreDir(), "state.json")
	s := &State{path: path, Backends: make(map[string]*BackendState)}
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	json.Unmarshal(data, s)
	if s.Backends == nil {
		s.Backends = make(map[string]*BackendState)
	}
	return s
}

func (s *State) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save()
}

// save is Save for a caller that holds s.mu.
func (s *State) save() error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return durable.WriteFile(s.path, data, 0600)
}

// Position returns where the updates of a messenger account go on, "" when that is not known.
func (s *State) Position(account string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Positions[account]
}

// SetPosition saves a position that has changed.
func (s *State) SetPosition(account, position string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.Positions[account]
	if position == before {
		return nil
	}
	if s.Positions == nil {
		s.Positions = make(map[string]string)
	}
	s.Positions[account] = position
	if err := s.save(); err != nil {
		s.Positions[account] = before
		return err
	}
	return nil
}

// backend returns the state for a backend, creating it if needed.
// Caller must hold s.mu.
func (s *State) backend(name string) *BackendState {
	bs, ok := s.Backends[name]
	if !ok {
		bs = &BackendState{}
		s.Backends[name] = bs
	}
	return bs
}

// SetRateLimit updates a rate limit for a backend under lock.
func (s *State) SetRateLimit(backendName, rlType string, rl *RateLimitState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bs := s.backend(backendName)
	switch rlType {
	case "five_hour":
		bs.RateLimit5h = rl
	case "weekly", "seven_day":
		bs.RateLimitWk = rl
	}
}

// RateLimits returns cloned rate limits for a backend.
// Expired entries (ResetsAt in the past) are cleared from state and returned as nil.
func (s *State) RateLimits(backendName string) (rl5h, rlWk *RateLimitState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bs, ok := s.Backends[backendName]
	if !ok {
		return nil, nil
	}
	if bs.RateLimit5h != nil {
		if bs.RateLimit5h.ResetsAt > 0 && time.Now().Unix() >= bs.RateLimit5h.ResetsAt {
			bs.RateLimit5h = nil
		} else {
			cp := *bs.RateLimit5h
			rl5h = &cp
		}
	}
	if bs.RateLimitWk != nil {
		if bs.RateLimitWk.ResetsAt > 0 && time.Now().Unix() >= bs.RateLimitWk.ResetsAt {
			bs.RateLimitWk = nil
		} else {
			cp := *bs.RateLimitWk
			rlWk = &cp
		}
	}
	return
}
