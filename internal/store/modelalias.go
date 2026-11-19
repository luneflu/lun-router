package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// ModelAlias lets a client ask for one model name (e.g. "claude-sonnet-4-5")
// while the router dispatches to a different upstream model.
type ModelAlias struct {
	Alias       string `json:"alias"`
	Target      string `json:"target"`
	Description string `json:"description,omitempty"`
}

// ModelAliasStore persists alias -> target mappings in model_aliases.json.
type ModelAliasStore struct {
	mu       sync.RWMutex
	filePath string
	items    map[string]ModelAlias // keyed by lowercased alias
}

func NewModelAliasStore(dataDir string) (*ModelAliasStore, error) {
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return nil, fmt.Errorf("mkdir dataDir: %w", err)
	}
	s := &ModelAliasStore{
		filePath: filepath.Join(dataDir, "model_aliases.json"),
		items:    make(map[string]ModelAlias),
	}
	if err := s.load(); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("load model aliases: %w", err)
	}
	return s, nil
}

func (s *ModelAliasStore) load() error {
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		return err
	}
	var list []ModelAlias
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	s.items = make(map[string]ModelAlias, len(list))
	for _, alias := range list {
		alias.Alias = strings.TrimSpace(alias.Alias)
		if alias.Alias == "" {
			continue
		}
		s.items[aliasKey(alias.Alias)] = alias
	}
	return nil
}

func aliasKey(alias string) string { return strings.ToLower(strings.TrimSpace(alias)) }

func (s *ModelAliasStore) saveLocked() error {
	list := make([]ModelAlias, 0, len(s.items))
	for _, alias := range s.items {
		list = append(list, alias)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Alias < list[j].Alias })

	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}

// List returns aliases sorted by alias name.
func (s *ModelAliasStore) List() []ModelAlias {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := make([]ModelAlias, 0, len(s.items))
	for _, alias := range s.items {
		list = append(list, alias)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Alias < list[j].Alias })
	return list
}

// Resolve returns the target model for an alias, matching case-insensitively.
func (s *ModelAliasStore) Resolve(alias string) (ModelAlias, bool) {
	if s == nil {
		return ModelAlias{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	found, ok := s.items[aliasKey(alias)]
	return found, ok
}

// Set creates or replaces an alias.
func (s *ModelAliasStore) Set(alias ModelAlias) (ModelAlias, error) {
	if s == nil {
		return ModelAlias{}, errors.New("alias store not configured")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	alias.Alias = strings.TrimSpace(alias.Alias)
	alias.Target = strings.TrimSpace(alias.Target)
	alias.Description = strings.TrimSpace(alias.Description)
	if alias.Alias == "" {
		return ModelAlias{}, errors.New("alias is required")
	}
	if alias.Target == "" {
		return ModelAlias{}, errors.New("target is required")
	}
	if aliasKey(alias.Alias) == aliasKey(alias.Target) {
		return ModelAlias{}, errors.New("alias and target must differ")
	}
	if _, exists := s.items[aliasKey(alias.Target)]; exists {
		return ModelAlias{}, errors.New("target must be a real model, not another alias")
	}

	previous, had := s.items[aliasKey(alias.Alias)]
	s.items[aliasKey(alias.Alias)] = alias
	if err := s.saveLocked(); err != nil {
		if had {
			s.items[aliasKey(alias.Alias)] = previous
		} else {
			delete(s.items, aliasKey(alias.Alias))
		}
		return ModelAlias{}, err
	}
	return alias, nil
}

// Delete removes an alias.
func (s *ModelAliasStore) Delete(alias string) error {
	if s == nil {
		return errors.New("alias store not configured")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	key := aliasKey(alias)
	previous, ok := s.items[key]
	if !ok {
		return errors.New("alias not found")
	}
	delete(s.items, key)
	if err := s.saveLocked(); err != nil {
		s.items[key] = previous
		return err
	}
	return nil
}
