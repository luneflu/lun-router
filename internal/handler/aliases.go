package handler

import (
	"encoding/json"
	"net/http"
	"strings"

	"lun-router/internal/model"
	"lun-router/internal/store"
)

// ModelAliasHandler exposes alias management and keeps the completion handler in
// sync, so a saved mask takes effect without a restart.
type ModelAliasHandler struct {
	store      *store.ModelAliasStore
	completion *CompletionHandler
}

func NewModelAliasHandler(s *store.ModelAliasStore, c *CompletionHandler) *ModelAliasHandler {
	return &ModelAliasHandler{store: s, completion: c}
}

// GET /api/aliases
func (h *ModelAliasHandler) List(w http.ResponseWriter, r *http.Request) {
	aliases := h.store.List()
	if aliases == nil {
		aliases = []store.ModelAlias{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"aliases": aliases,
		"count":   len(aliases),
	})
}

// PUT /api/aliases - create or replace {alias, target, description}
func (h *ModelAliasHandler) Set(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		http.Error(w, `{"error":"Alias store not configured"}`, http.StatusInternalServerError)
		return
	}
	var payload store.ModelAlias
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "Invalid request JSON"})
		return
	}
	saved, err := h.store.Set(payload)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "alias": saved})
}

// DELETE /api/aliases/{alias}
func (h *ModelAliasHandler) Delete(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		http.Error(w, `{"error":"Alias store not configured"}`, http.StatusInternalServerError)
		return
	}
	alias := r.PathValue("alias")
	if err := h.store.Delete(alias); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// resolveModelAlias maps a client-facing alias to its target model.
func (h *CompletionHandler) resolveModelAlias(model string) string {
	if h == nil || h.aliasStore == nil {
		return model
	}
	if alias, ok := h.aliasStore.Resolve(model); ok && strings.TrimSpace(alias.Target) != "" {
		return alias.Target
	}
	return model
}

// appendAliasModels lists masks next to real models so clients can pick them.
// Each alias copies the target entry's metadata when the target is listed.
func (h *CompletionHandler) appendAliasModels(models []ModelItem) []ModelItem {
	if h.aliasStore == nil {
		return models
	}
	byID := make(map[string]ModelItem, len(models))
	for _, item := range models {
		byID[item.ID] = item
	}
	for _, alias := range h.aliasStore.List() {
		if _, exists := byID[alias.Alias]; exists {
			continue
		}
		item, ok := byID[alias.Target]
		if !ok {
			item = ModelItem{
				Object:  "model",
				OwnedBy: "alias",
				Enabled: true,
				Capabilities: &model.ModelCapabilities{
					Tools:              true,
					ThinkingCanDisable: true,
				},
			}
		}
		item.ID = alias.Alias
		item.Name = alias.Alias
		item.OwnedBy = "alias"
		item.Enabled = true
		item.IsCustom = true
		models = append(models, item)
	}
	return models
}
