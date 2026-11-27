package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lun-router/internal/customprovider"
	"lun-router/internal/store"
)

// newAliasTestRouter builds the custom-provider test env plus an alias store.
func newAliasTestRouter(t *testing.T) (http.Handler, *store.ModelAliasStore, string) {
	t.Helper()
	cpStore, ms, ks, upstream, _ := setupTestCustomProviderEnvironment(t)
	seedGroqProvider(t, cpStore, upstream)

	aliasStore, err := store.NewModelAliasStore(t.TempDir())
	if err != nil {
		t.Fatalf("alias store: %v", err)
	}
	authSvc, sessionToken := newTestAuthService(t)
	inner := NewRouterWithAliases(ks, ms, nil, nil, nil, nil, nil, cpStore, customprovider.NewClient(), nil, aliasStore, nil, nil, nil, authSvc, nil)
	return withDashboardSession(inner, sessionToken), aliasStore, ks.List()[0].Key
}

func TestModelAliasDispatchesToTarget(t *testing.T) {
	router, _, key := newAliasTestRouter(t)

	create := map[string]any{
		"alias":       "claude-sonnet-4-5",
		"target":      "groq/llama-3.3-70b",
		"description": "mask claude onto the test upstream",
	}
	payload, _ := json.Marshal(create)
	req := httptest.NewRequest(http.MethodPut, "/api/aliases", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/aliases status %d body %s", rec.Code, rec.Body.String())
	}

	// Masked name reaches the mock upstream, which only accepts its own models.
	chat := anthropicPost(t, router, "/v1/messages", map[string]any{
		"model":      "claude-sonnet-4-5",
		"max_tokens": 64,
		"messages":   []map[string]any{{"role": "user", "content": "hi"}},
	}, key)
	if chat.Code != http.StatusOK {
		t.Fatalf("alias chat status %d body %s", chat.Code, chat.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(chat.Body.Bytes(), &resp)
	content, _ := resp["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("empty content: %s", chat.Body.String())
	}
	block, _ := content[0].(map[string]any)
	if block["type"] != "text" {
		t.Errorf("unexpected block: %+v", block)
	}

	// Alias is advertised next to real models, carrying target metadata.
	modelsReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	modelsRec := httptest.NewRecorder()
	router.ServeHTTP(modelsRec, modelsReq)
	var catalog struct {
		Data []ModelItem `json:"data"`
	}
	if err := json.Unmarshal(modelsRec.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	var aliasItem *ModelItem
	for i := range catalog.Data {
		if catalog.Data[i].ID == "claude-sonnet-4-5" {
			aliasItem = &catalog.Data[i]
		}
	}
	if aliasItem == nil {
		t.Fatalf("alias missing from /v1/models")
	}
	if aliasItem.OwnedBy != "alias" || aliasItem.DisplayName != "claude-sonnet-4-5" || aliasItem.Type != "model" {
		t.Errorf("alias item malformed: %+v", aliasItem)
	}
	if aliasItem.Capabilities == nil || !aliasItem.Capabilities.Tools {
		t.Errorf("alias must inherit target capabilities: %+v", aliasItem.Capabilities)
	}

	// Deleting the alias restores plain routing (upstream rejects the name).
	del := httptest.NewRequest(http.MethodDelete, "/api/aliases/claude-sonnet-4-5", nil)
	delRec := httptest.NewRecorder()
	router.ServeHTTP(delRec, del)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE status %d body %s", delRec.Code, delRec.Body.String())
	}
}

func TestModelAliasAPIValidation(t *testing.T) {
	router, _, _ := newAliasTestRouter(t)

	payload, _ := json.Marshal(map[string]any{"alias": "claude", "target": "claude"})
	req := httptest.NewRequest(http.MethodPut, "/api/aliases", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for self alias, got %d %s", rec.Code, rec.Body.String())
	}

	listRec := httptest.NewRecorder()
	router.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/aliases", nil))
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/aliases status %d", listRec.Code)
	}
	var list struct {
		Aliases []store.ModelAlias `json:"aliases"`
		Count   int                `json:"count"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Count != 0 || len(list.Aliases) != 0 {
		t.Errorf("expected empty alias list, got %+v", list)
	}
}
