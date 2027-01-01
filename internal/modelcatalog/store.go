package modelcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"sync"

	"github.com/PiDmitrius/klax/internal/durable"
)

var ErrUpdating = errors.New("model catalog update already running")

// Store publishes a backend's catalog only after the complete response is saved.
type Store struct {
	mu       sync.Mutex
	path     string
	models   map[string][]Model
	updating map[string]bool
}

// Open reads the catalogs saved at path. One that cannot be read is a lost cache, which a refresh makes anew.
func Open(path string) *Store {
	models, err := load(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("model catalog starts empty: %v", err)
	}
	return &Store{path: path, models: models, updating: map[string]bool{}}
}

func load(path string) (models map[string][]Model, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &models); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	adoptEfforts(data, models)
	for _, list := range models {
		if err = validate(list); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return models, nil
}

func (s *Store) Models(backend string) []Model {
	if s == nil {
		return []Model{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Model{}, cloneModels(s.models[backend])...)
}

func (s *Store) Refresh(ctx context.Context, backend string) ([]Model, error) {
	return s.refresh(ctx, backend, Fetch)
}

func (s *Store) refresh(ctx context.Context, backend string, fetch func(context.Context, string) ([]Model, error)) ([]Model, error) {
	s.mu.Lock()
	if s.updating[backend] {
		s.mu.Unlock()
		return nil, ErrUpdating
	}
	s.updating[backend] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.updating, backend); s.mu.Unlock() }()
	models, err := fetch(ctx, backend)
	if err != nil {
		return nil, err
	}
	if err = validate(models); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string][]Model, len(s.models)+1)
	for key, list := range s.models {
		next[key] = list
	}
	next[backend] = cloneModels(models)
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return nil, err
	}
	if err = durable.WriteFile(s.path, data, 0600); err != nil {
		return nil, err
	}
	s.models = next
	return models, nil
}

func cloneModels(models []Model) []Model {
	out := slices.Clone(models)
	for i := range out {
		out[i].ThinkLevels = slices.Clone(out[i].ThinkLevels)
	}
	return out
}

// adoptEfforts carries the think levels of a cache written before they were named think_levels.
func adoptEfforts(data []byte, models map[string][]Model) {
	var old map[string][]struct {
		Efforts []string `json:"efforts"`
	}
	if json.Unmarshal(data, &old) != nil {
		return
	}
	for backend, list := range old {
		for i, m := range list {
			if m.Efforts != nil && i < len(models[backend]) && models[backend][i].ThinkLevels == nil {
				models[backend][i].ThinkLevels = m.Efforts
			}
		}
	}
}
