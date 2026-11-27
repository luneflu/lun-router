package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lun-router/internal/antigravity"
	"lun-router/internal/auth"
	"lun-router/internal/commandcode"
	"lun-router/internal/kilocode"
	"lun-router/internal/model"
	"lun-router/internal/store"
)

// newSecurityTestRouter builds a router with a configured password but no
// injected session, so each test controls exactly which credential it presents.
func newSecurityTestRouter(t *testing.T) (http.Handler, *store.KeyStore, *authServiceBundle) {
	t.Helper()

	ks, err := store.NewKeyStore(t.TempDir())
	if err != nil {
		t.Fatalf("keystore: %v", err)
	}
	ms, err := store.NewModelStore(t.TempDir())
	if err != nil {
		t.Fatalf("modelstore: %v", err)
	}

	authSvc, session := newTestAuthService(t)
	router := NewRouterWithCustomProviders(ks, ms, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, authSvc, nil)
	return router, ks, &authServiceBundle{token: session}
}

type authServiceBundle struct {
	token string
}

func TestProtectedAdminEndpointsRejectAnonymous(t *testing.T) {
	router, _, session := newSecurityTestRouter(t)

	adminPaths := []struct{ method, path string }{
		{http.MethodGet, "/api/keys"},
		{http.MethodPost, "/api/keys"},
		{http.MethodGet, "/api/usage"},
		{http.MethodGet, "/api/providers/opencode/accounts"},
		{http.MethodGet, "/api/providers/antigravity/accounts"},
		{http.MethodGet, "/api/providers/kilocode/accounts"},
		{http.MethodGet, "/api/providers/commandcode/accounts"},
		{http.MethodGet, "/api/providers/custom"},
		{http.MethodGet, "/api/aliases"},
		{http.MethodGet, "/api/providers/opencode/models"},
		{http.MethodPost, "/api/oauth/kilocode/poll"},
		{http.MethodGet, "/api/oauth/kilocode/device-code"},
	}

	for _, tc := range adminPaths {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: expected 401 anonymous, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// The same request with a live session must succeed.
	req := httptest.NewRequest(http.MethodGet, "/api/keys", nil)
	req.Header.Set("X-Auth-Token", session.token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/keys with session: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
}

// TestForgedLunPrefixKeyRejected is the regression test for the original bypass:
// any "Bearer lun-..." string used to unlock /api/chat/completions.
func TestForgedLunPrefixKeyRejected(t *testing.T) {
	router, _, _ := newSecurityTestRouter(t)

	for _, path := range []string{"/api/chat/completions", "/v1/chat/completions"} {
		body := []byte(`{"model":"opencode/big-pickle","messages":[{"role":"user","content":"hi"}]}`)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer lun-anything")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s with forged key: expected 401, got %d (%s)", path, rec.Code, rec.Body.String())
		}
	}

	// A deactivated real key must not work either.
	router2, ks, _ := newSecurityTestRouter(t)
	key, err := ks.Create("disabled", "")
	if err != nil {
		t.Fatal(err)
	}
	inactive := false
	if _, _, err := ks.Update(key.ID, model.UpdateKeyRequest{IsActive: &inactive}); err != nil {
		t.Fatal(err)
	}

	body := []byte(`{"model":"opencode/big-pickle","messages":[{"role":"user","content":"hi"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key.Key)
	rec := httptest.NewRecorder()
	router2.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("deactivated key: expected 401, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestModelCatalogRequiresCredential(t *testing.T) {
	router, ks, _ := newSecurityTestRouter(t)

	for _, path := range []string{"/v1/models", "/models"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s anonymous: expected 401, got %d", path, rec.Code)
		}
	}

	key, err := ks.Create("client", "")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+key.Key)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("/v1/models with key: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
}

// TestFailsClosedWithoutPassword proves the router is inert before a master
// password exists: no admin surface, no anonymous inference.
func TestFailsClosedWithoutPassword(t *testing.T) {
	ks, err := store.NewKeyStore(t.TempDir())
	if err != nil {
		t.Fatalf("keystore: %v", err)
	}
	ms, err := store.NewModelStore(t.TempDir())
	if err != nil {
		t.Fatalf("modelstore: %v", err)
	}

	// nil auth service == password never configured.
	router := NewRouterWithCustomProviders(ks, ms, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/keys", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("GET /api/keys without password: expected 403, got %d (%s)", rec.Code, rec.Body.String())
	}

	body := []byte(`{"model":"opencode/big-pickle","messages":[{"role":"user","content":"hi"}]}`)
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous inference without password: expected 401, got %d", rec.Code)
	}
}

func TestSetupRejectsRemoteAndWeakPasswords(t *testing.T) {
	ks, err := store.NewKeyStore(t.TempDir())
	if err != nil {
		t.Fatalf("keystore: %v", err)
	}
	ms, err := store.NewModelStore(t.TempDir())
	if err != nil {
		t.Fatalf("modelstore: %v", err)
	}
	blankAuth, err := auth.NewService(t.TempDir())
	if err != nil {
		t.Fatalf("auth service: %v", err)
	}
	router := NewRouterWithCustomProviders(ks, ms, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, blankAuth, nil)

	post := func(remote, password string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]string{"password": password})
		req := httptest.NewRequest(http.MethodPost, "/api/auth/setup", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	if rec := post("203.0.113.9:5555", "super-secret-1"); rec.Code != http.StatusForbidden {
		t.Errorf("remote setup: expected 403, got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := post("127.0.0.1:5555", "short"); rec.Code != http.StatusBadRequest {
		t.Errorf("weak password: expected 400, got %d (%s)", rec.Code, rec.Body.String())
	}
	// Loopback setup succeeds, and the token must not be echoed in the body.
	rec := post("127.0.0.1:5555", "correct-horse-battery")
	if rec.Code != http.StatusOK {
		t.Fatalf("loopback setup: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("setup body: %v", err)
	}
	if _, leaked := body["token"]; leaked {
		t.Errorf("setup response must not echo the session token: %s", rec.Body.String())
	}
	if cookie := rec.Result().Cookies(); len(cookie) == 0 {
		t.Errorf("setup must set the session cookie")
	}
}

func TestCORSRejectsForeignOrigin(t *testing.T) {
	router, _, session := newSecurityTestRouter(t)

	req := httptest.NewRequest(http.MethodGet, "/api/keys", nil)
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("foreign origin must not be allowed, got %q", got)
	}
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-site request: expected 403, got %d", rec.Code)
	}

	pre := httptest.NewRequest(http.MethodOptions, "/api/keys", nil)
	pre.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, pre)
	if rec.Code != http.StatusForbidden {
		t.Errorf("foreign preflight: expected 403, got %d", rec.Code)
	}

	good := httptest.NewRequest(http.MethodGet, "/api/keys", nil)
	good.Header.Set("Origin", "http://127.0.0.1:20128")
	good.Header.Set("X-Auth-Token", session.token)
	good.Host = "127.0.0.1:20128"
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, good)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://127.0.0.1:20128" {
		t.Errorf("same-origin ACAO: got %q", got)
	}
}

func TestProviderAccountSerializationDropsSecrets(t *testing.T) {
	ag := antigravity.Account{
		ID:           "a1",
		Email:        "user@example.com",
		AccessToken:  "ya29.super-secret-access-token",
		RefreshToken: "1//super-secret-refresh-token",
		IsActive:     true,
	}
	if out := encodeJSON(t, ag.Sanitized()); strings.Contains(out, "super-secret") {
		t.Errorf("antigravity account leaked a token: %s", out)
	}

	kc := kilocode.Account{ID: "k1", Email: "u@example.com", AccessToken: "kilo-secret-token-value"}
	if out := encodeJSON(t, kc.Sanitized()); strings.Contains(out, "kilo-secret-token-value") {
		t.Errorf("kilocode account leaked a token: %s", out)
	}

	cc := commandcode.Account{ID: "c1", Name: "cc", APIKey: "user_supersecretkeyvalue"}
	if out := encodeJSON(t, cc.Sanitized()); strings.Contains(out, "supersecretkeyvalue") {
		t.Errorf("commandcode account leaked a key: %s", out)
	}
}

func TestAntigravityOAuthRequiresState(t *testing.T) {
	h := &AntigravityHandler{states: newOAuthStateStore()}

	// No state at all.
	if h.states.consume("") {
		t.Fatalf("empty state must never validate")
	}
	// Issued state is single-use.
	state, err := h.states.issue()
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if !h.states.consume(state) {
		t.Fatalf("issued state should validate once")
	}
	if h.states.consume(state) {
		t.Fatalf("state must not be reusable")
	}
	// Unknown state is rejected.
	if h.states.consume("attacker-supplied-state") {
		t.Fatalf("unknown state must be rejected")
	}
}

func encodeJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}
