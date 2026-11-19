package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestModelAliasStoreCRUD(t *testing.T) {
	dir := t.TempDir()
	s, err := NewModelAliasStore(dir)
	if err != nil {
		t.Fatalf("NewModelAliasStore: %v", err)
	}

	saved, err := s.Set(ModelAlias{Alias: "claude-sonnet-4-5", Target: "deepseek/deepseek-flash", Description: "mask"})
	if err != nil {
		t.Fatalf("Set: %v", err)
	}
	if saved.Alias != "claude-sonnet-4-5" {
		t.Errorf("alias not saved: %+v", saved)
	}

	if got, ok := s.Resolve("CLAUDE-Sonnet-4-5"); !ok || got.Target != "deepseek/deepseek-flash" {
		t.Errorf("resolve must be case-insensitive: %+v ok=%v", got, ok)
	}
	if _, ok := s.Resolve("claude-opus-4-5"); ok {
		t.Errorf("unknown alias must not resolve")
	}

	// Replacing an existing alias wins.
	if _, err := s.Set(ModelAlias{Alias: "claude-sonnet-4-5", Target: "groq/llama-3.3-70b"}); err != nil {
		t.Fatalf("Set replace: %v", err)
	}
	if got, _ := s.Resolve("claude-sonnet-4-5"); got.Target != "groq/llama-3.3-70b" {
		t.Errorf("replace failed: %+v", got)
	}

	// Persistence.
	reopened, err := NewModelAliasStore(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if got, ok := reopened.Resolve("claude-sonnet-4-5"); !ok || got.Target != "groq/llama-3.3-70b" {
		t.Errorf("persist failed: %+v ok=%v", got, ok)
	}
	if list := reopened.List(); len(list) != 1 {
		t.Errorf("expected 1 alias, got %d", len(list))
	}

	if err := reopened.Delete("claude-sonnet-4-5"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := reopened.Resolve("claude-sonnet-4-5"); ok {
		t.Errorf("alias still resolves after delete")
	}
	if err := reopened.Delete("claude-sonnet-4-5"); err == nil {
		t.Errorf("second delete must fail")
	}
}

func TestModelAliasStoreValidation(t *testing.T) {
	s, err := NewModelAliasStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		alias ModelAlias
	}{
		{"empty alias", ModelAlias{Target: "groq/llama"}},
		{"empty target", ModelAlias{Alias: "x"}},
		{"self reference", ModelAlias{Alias: "claude", Target: "claude"}},
	}
	for _, tc := range cases {
		if _, err := s.Set(tc.alias); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}

	// Alias-of-alias is rejected so resolution stays one hop.
	if _, err := s.Set(ModelAlias{Alias: "claude", Target: "groq/llama"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Set(ModelAlias{Alias: "claude-pro", Target: "claude"}); err == nil {
		t.Errorf("alias target must not be another alias")
	}

	// Empty store must not leave a file with stale entries.
	path := filepath.Join(t.TempDir(), "model_aliases.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected file: %v", err)
	}
}
