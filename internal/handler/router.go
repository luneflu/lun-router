package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"lun-router/internal/antigravity"
	"lun-router/internal/auth"
	"lun-router/internal/caveman"
	"lun-router/internal/chatgpt"
	"lun-router/internal/commandcode"
	"lun-router/internal/compactor"
	"lun-router/internal/customprovider"
	"lun-router/internal/kilocode"
	"lun-router/internal/opencode"
	"lun-router/internal/ponytail"
	"lun-router/internal/store"
	"lun-router/internal/usage"
	"lun-router/internal/zai"
)

func NewRouter(ks *store.KeyStore, ms *store.ModelStore, client *opencode.Client, agClient *antigravity.Client, compactorSvc *compactor.Service, cavemanSvc *caveman.Service, ponytailSvc *ponytail.Service, authSvc *auth.Service, usageSvc *usage.Service, staticFS ...fs.FS) http.Handler {
	return NewRouterWithProviders(ks, ms, client, agClient, nil, nil, compactorSvc, cavemanSvc, ponytailSvc, authSvc, usageSvc, staticFS...)
}

// NewRouterWithChatGPT keeps the original two-provider signature working.
func NewRouterWithChatGPT(ks *store.KeyStore, ms *store.ModelStore, client *opencode.Client, agClient *antigravity.Client, cgClient *chatgpt.Client, compactorSvc *compactor.Service, cavemanSvc *caveman.Service, ponytailSvc *ponytail.Service, authSvc *auth.Service, usageSvc *usage.Service, staticFS ...fs.FS) http.Handler {
	return NewRouterWithProviders(ks, ms, client, agClient, cgClient, nil, compactorSvc, cavemanSvc, ponytailSvc, authSvc, usageSvc, staticFS...)
}

// NewRouterWithProviders wires every provider, including z.ai.
func NewRouterWithProviders(ks *store.KeyStore, ms *store.ModelStore, client *opencode.Client, agClient *antigravity.Client, cgClient *chatgpt.Client, zaiClient *zai.Client, compactorSvc *compactor.Service, cavemanSvc *caveman.Service, ponytailSvc *ponytail.Service, authSvc *auth.Service, usageSvc *usage.Service, staticFS ...fs.FS) http.Handler {
	return NewRouterWithAllProviders(ks, ms, client, agClient, cgClient, zaiClient, nil, compactorSvc, cavemanSvc, ponytailSvc, authSvc, usageSvc, staticFS...)
}

// NewRouterWithAllProviders wires all providers including Kilo Code.
func NewRouterWithAllProviders(ks *store.KeyStore, ms *store.ModelStore, client *opencode.Client, agClient *antigravity.Client, cgClient *chatgpt.Client, zaiClient *zai.Client, kcClient *kilocode.Client, compactorSvc *compactor.Service, cavemanSvc *caveman.Service, ponytailSvc *ponytail.Service, authSvc *auth.Service, usageSvc *usage.Service, staticFS ...fs.FS) http.Handler {
	return NewRouterWithCustomProviders(ks, ms, client, agClient, cgClient, zaiClient, kcClient, nil, nil, compactorSvc, cavemanSvc, ponytailSvc, authSvc, usageSvc, staticFS...)
}

// NewRouterWithCustomProviders wires all providers including custom OpenAI-compatible providers.
func NewRouterWithCustomProviders(ks *store.KeyStore, ms *store.ModelStore, client *opencode.Client, agClient *antigravity.Client, cgClient *chatgpt.Client, zaiClient *zai.Client, kcClient *kilocode.Client, cpStore *customprovider.Store, cpClient *customprovider.Client, compactorSvc *compactor.Service, cavemanSvc *caveman.Service, ponytailSvc *ponytail.Service, authSvc *auth.Service, usageSvc *usage.Service, staticFS ...fs.FS) http.Handler {
	return newRouter(ks, ms, client, agClient, cgClient, zaiClient, kcClient, cpStore, cpClient, nil, compactorSvc, cavemanSvc, ponytailSvc, authSvc, usageSvc, staticFS...)
}

// NewRouterWithCommandCode wires every provider including Command Code.
func NewRouterWithCommandCode(ks *store.KeyStore, ms *store.ModelStore, client *opencode.Client, agClient *antigravity.Client, cgClient *chatgpt.Client, zaiClient *zai.Client, kcClient *kilocode.Client, cpStore *customprovider.Store, cpClient *customprovider.Client, ccClient *commandcode.Client, compactorSvc *compactor.Service, cavemanSvc *caveman.Service, ponytailSvc *ponytail.Service, authSvc *auth.Service, usageSvc *usage.Service, staticFS ...fs.FS) http.Handler {
	return newRouter(ks, ms, client, agClient, cgClient, zaiClient, kcClient, cpStore, cpClient, ccClient, compactorSvc, cavemanSvc, ponytailSvc, authSvc, usageSvc, staticFS...)
}

// NewRouterWithAliases wires every provider plus the model-alias (masking) store.
func NewRouterWithAliases(ks *store.KeyStore, ms *store.ModelStore, client *opencode.Client, agClient *antigravity.Client, cgClient *chatgpt.Client, zaiClient *zai.Client, kcClient *kilocode.Client, cpStore *customprovider.Store, cpClient *customprovider.Client, ccClient *commandcode.Client, aliasStore *store.ModelAliasStore, compactorSvc *compactor.Service, cavemanSvc *caveman.Service, ponytailSvc *ponytail.Service, authSvc *auth.Service, usageSvc *usage.Service, staticFS ...fs.FS) http.Handler {
	return newRouterWithAliases(ks, ms, client, agClient, cgClient, zaiClient, kcClient, cpStore, cpClient, ccClient, aliasStore, compactorSvc, cavemanSvc, ponytailSvc, authSvc, usageSvc, staticFS...)
}

func newRouter(ks *store.KeyStore, ms *store.ModelStore, client *opencode.Client, agClient *antigravity.Client, cgClient *chatgpt.Client, zaiClient *zai.Client, kcClient *kilocode.Client, cpStore *customprovider.Store, cpClient *customprovider.Client, ccClient *commandcode.Client, compactorSvc *compactor.Service, cavemanSvc *caveman.Service, ponytailSvc *ponytail.Service, authSvc *auth.Service, usageSvc *usage.Service, staticFS ...fs.FS) http.Handler {
	return newRouterWithAliases(ks, ms, client, agClient, cgClient, zaiClient, kcClient, cpStore, cpClient, ccClient, nil, compactorSvc, cavemanSvc, ponytailSvc, authSvc, usageSvc, staticFS...)
}

func newRouterWithAliases(ks *store.KeyStore, ms *store.ModelStore, client *opencode.Client, agClient *antigravity.Client, cgClient *chatgpt.Client, zaiClient *zai.Client, kcClient *kilocode.Client, cpStore *customprovider.Store, cpClient *customprovider.Client, ccClient *commandcode.Client, aliasStore *store.ModelAliasStore, compactorSvc *compactor.Service, cavemanSvc *caveman.Service, ponytailSvc *ponytail.Service, authSvc *auth.Service, usageSvc *usage.Service, staticFS ...fs.FS) http.Handler {

	mux := http.NewServeMux()

	keyH := NewKeyHandler(ks)
	compH := NewCompletionHandler(ks, ms, client, agClient, compactorSvc, cavemanSvc, ponytailSvc)
	if cgClient != nil {
		compH.SetChatGPT(cgClient)
	}
	if zaiClient != nil {
		compH.SetZai(zaiClient)
	}
	if kcClient != nil {
		compH.SetKiloCode(kcClient)
	}
	if ccClient != nil {
		compH.SetCommandCode(ccClient)
	}
	if cpStore != nil {
		if cpClient == nil {
			cpClient = customprovider.NewClient()
		}
		compH.SetCustomProviders(cpStore, cpClient)
	}
	compactH := NewCompactorHandler(compactorSvc)
	usageH := NewUsageHandler(usageSvc)
	compH.SetUsage(usageSvc)
	if aliasStore != nil {
		compH.SetModelAliases(aliasStore)
	}
	caveH := NewCavemanHandler(cavemanSvc)
	ponyH := NewPonytailHandler(ponytailSvc)

	// Auth Management
	if authSvc != nil {
		authH := NewAuthHandler(authSvc)
		mux.HandleFunc("GET /api/auth/status", authH.Status)
		mux.HandleFunc("POST /api/auth/setup", authH.Setup)
		mux.HandleFunc("POST /api/auth/login", authH.Login)
		mux.HandleFunc("POST /api/auth/logout", authH.Logout)
		mux.HandleFunc("POST /api/auth/change-password", authH.ChangePassword)
	}

	// API Keys Management
	mux.HandleFunc("GET /api/health", keyH.Health)
	mux.HandleFunc("GET /api/keys", keyH.List)
	mux.HandleFunc("POST /api/keys", keyH.Create)
	mux.HandleFunc("GET /api/keys/{id}", keyH.Get)
	mux.HandleFunc("PUT /api/keys/{id}", keyH.Update)
	mux.HandleFunc("DELETE /api/keys/{id}", keyH.Delete)
	mux.HandleFunc("GET /api/keys/verify", keyH.Verify)

	// Usage Routes (request/token monitoring)
	mux.HandleFunc("GET /api/usage", usageH.Summary)

	// Compactor Routes (tool output compression)
	mux.HandleFunc("GET /api/compactor", compactH.GetStatus)
	mux.HandleFunc("PUT /api/compactor", compactH.Update)
	mux.HandleFunc("POST /api/compactor/test", compactH.TestCompress)

	// Caveman Routes (Prompt & Voice Optimization)
	mux.HandleFunc("GET /api/caveman", caveH.GetStatus)
	mux.HandleFunc("PUT /api/caveman", caveH.UpdateConfig)
	mux.HandleFunc("POST /api/caveman/test", caveH.TestPrompt)

	// Ponytail Routes (Lazy Senior Developer & Anti-Bloat)
	mux.HandleFunc("GET /api/ponytail", ponyH.GetStatus)
	mux.HandleFunc("PUT /api/ponytail", ponyH.UpdateConfig)
	mux.HandleFunc("POST /api/ponytail/test", ponyH.TestPrompt)

	// OpenCode Free API Routes (Issue #4781 bypass)
	mux.HandleFunc("GET /v1/models", compH.Models)
	mux.HandleFunc("GET /api/opencode/models", compH.Models)
	mux.HandleFunc("POST /v1/chat/completions", compH.ChatCompletions)
	mux.HandleFunc("POST /api/chat/completions", compH.ChatCompletions)

	// Anthropic Messages API (Claude Code and other Anthropic-native clients)
	mux.HandleFunc("POST /v1/messages", compH.AnthropicMessages)
	mux.HandleFunc("POST /v1/messages/count_tokens", compH.AnthropicCountTokens)
	mux.HandleFunc("GET /v1/models/{id...}", compH.AnthropicModelGet)
	// Clients that treat the configured base URL as the API root append the
	// resource path directly, so /messages and /models must answer too.
	mux.HandleFunc("POST /messages", compH.AnthropicMessages)
	mux.HandleFunc("POST /messages/count_tokens", compH.AnthropicCountTokens)
	mux.HandleFunc("GET /models", compH.Models)
	mux.HandleFunc("GET /models/{id...}", compH.AnthropicModelGet)

	// Model Aliases (masking: client asks for one name, router dispatches another)
	if aliasStore != nil {
		aliasH := NewModelAliasHandler(aliasStore, compH)
		mux.HandleFunc("GET /api/aliases", aliasH.List)
		mux.HandleFunc("PUT /api/aliases", aliasH.Set)
		mux.HandleFunc("DELETE /api/aliases/{alias}", aliasH.Delete)
	}

	// Provider Model Management (Enable / Disable)
	mux.HandleFunc("GET /api/providers/opencode/models", compH.ProviderModels)
	mux.HandleFunc("PUT /api/providers/opencode/models", compH.UpdateProviderModels)
	mux.HandleFunc("POST /api/providers/opencode/models/refresh", compH.RefreshOpenCodeModels)
	mux.HandleFunc("POST /api/providers/opencode/models/custom", compH.AddCustomModel)
	mux.HandleFunc("DELETE /api/providers/opencode/models/custom/{id...}", compH.DeleteCustomModel)
	mux.HandleFunc("DELETE /api/providers/opencode/models/custom", compH.DeleteCustomModel)
	mux.HandleFunc("POST /api/providers/opencode/version/refresh", compH.RefreshVersion)
	mux.HandleFunc("GET /api/providers/opencode/accounts", compH.OpenCodeListAccounts)
	mux.HandleFunc("POST /api/providers/opencode/accounts/oauth/start", compH.OpenCodeOAuthStart)
	mux.HandleFunc("POST /api/providers/opencode/accounts/oauth/poll", compH.OpenCodeOAuthPoll)
	mux.HandleFunc("PUT /api/providers/opencode/accounts/{id}", compH.OpenCodeUpdateAccount)
	mux.HandleFunc("DELETE /api/providers/opencode/accounts/{id}", compH.OpenCodeDeleteAccount)
	mux.HandleFunc("POST /api/providers/opencode/accounts/{id}/test", compH.OpenCodeTestAccount)
	mux.HandleFunc("GET /api/providers/opencode/quota", compH.OpenCodeGetAllQuotas)
	mux.HandleFunc("GET /api/providers/opencode/accounts/{id}/quota", compH.OpenCodeGetAccountQuota)
	mux.HandleFunc("GET /api/providers/chatgpt/models", compH.ChatGPTProviderModels)
	mux.HandleFunc("PUT /api/providers/chatgpt/models", compH.UpdateChatGPTProviderModels)
	mux.HandleFunc("GET /api/providers/chatgpt/status", compH.ChatGPTStatus)
	mux.HandleFunc("PUT /api/providers/chatgpt/status", compH.UpdateChatGPTStatus)
	mux.HandleFunc("POST /api/providers/chatgpt/install", compH.InstallChatGPTBrowser)
	mux.HandleFunc("POST /api/providers/chatgpt/cookies", compH.UploadChatGPTCookies)
	mux.HandleFunc("DELETE /api/providers/chatgpt/cookies", compH.DeleteChatGPTCookies)
	mux.HandleFunc("PUT /api/providers/chatgpt/tools", compH.UpdateChatGPTTools)
	mux.HandleFunc("GET /api/providers/zai/models", compH.ZaiProviderModels)
	mux.HandleFunc("PUT /api/providers/zai/models", compH.UpdateZaiProviderModels)
	mux.HandleFunc("GET /api/providers/zai/status", compH.ZaiStatus)
	mux.HandleFunc("PUT /api/providers/zai/status", compH.UpdateZaiStatus)
	mux.HandleFunc("POST /api/providers/zai/install", compH.InstallZaiBrowser)
	mux.HandleFunc("PUT /api/providers/zai/tools", compH.UpdateZaiTools)
	mux.HandleFunc("POST /api/models/test", compH.TestModel)

	// Antigravity Provider Routes (9router parity)
	if agClient != nil {
		agH := NewAntigravityHandler(agClient, ms)
		mux.HandleFunc("GET /api/providers/antigravity/accounts", agH.ListAccounts)
		mux.HandleFunc("POST /api/providers/antigravity/accounts", agH.CreateAccount)
		mux.HandleFunc("PUT /api/providers/antigravity/accounts/{id}", agH.UpdateAccount)
		mux.HandleFunc("DELETE /api/providers/antigravity/accounts/{id}", agH.DeleteAccount)
		mux.HandleFunc("POST /api/providers/antigravity/accounts/{id}/refresh", agH.RefreshAccount)
		mux.HandleFunc("GET /api/providers/antigravity/oauth/auth-url", agH.GetOAuthURL)
		mux.HandleFunc("GET /api/providers/antigravity/models", agH.ListModels)
		mux.HandleFunc("PUT /api/providers/antigravity/models", agH.UpdateModels)
		mux.HandleFunc("POST /api/providers/antigravity/models/refresh", agH.RefreshModels)
		mux.HandleFunc("POST /api/providers/antigravity/models/custom", agH.AddCustomModel)
		mux.HandleFunc("DELETE /api/providers/antigravity/models/custom/{id...}", agH.DeleteCustomModel)
		mux.HandleFunc("DELETE /api/providers/antigravity/models/custom", agH.DeleteCustomModel)
		mux.HandleFunc("GET /api/providers/antigravity/accounts/{id}/quota", agH.GetAccountQuota)
		mux.HandleFunc("GET /api/providers/antigravity/quota", agH.GetAllQuotas)
		mux.HandleFunc("GET /api/providers/antigravity/auto-reset", agH.GetAutoReset)
		mux.HandleFunc("PUT /api/providers/antigravity/auto-reset", agH.UpdateAutoReset)
	}

	// Kilo Code Provider Routes (9router parity)
	if kcClient != nil {
		kcH := NewKiloCodeHandler(kcClient, ms)
		mux.HandleFunc("GET /api/providers/kilocode/accounts", kcH.ListAccounts)
		mux.HandleFunc("POST /api/providers/kilocode/accounts", kcH.CreateAccount)
		mux.HandleFunc("PUT /api/providers/kilocode/accounts/{id}", kcH.UpdateAccount)
		mux.HandleFunc("DELETE /api/providers/kilocode/accounts/{id}", kcH.DeleteAccount)
		mux.HandleFunc("POST /api/providers/kilocode/accounts/{id}/test", kcH.TestAccount)
		mux.HandleFunc("POST /api/providers/kilocode/oauth/device-code", kcH.RequestDeviceCode)
		mux.HandleFunc("GET /api/providers/kilocode/oauth/device-code", kcH.RequestDeviceCode)
		mux.HandleFunc("GET /api/oauth/kilocode/device-code", kcH.RequestDeviceCode)
		mux.HandleFunc("POST /api/providers/kilocode/oauth/poll", kcH.Poll)
		mux.HandleFunc("GET /api/providers/kilocode/oauth/poll", kcH.Poll)
		mux.HandleFunc("POST /api/oauth/kilocode/poll", kcH.Poll)
		mux.HandleFunc("GET /api/providers/kilocode/models", kcH.ListModels)
		mux.HandleFunc("PUT /api/providers/kilocode/models", kcH.UpdateModels)
		mux.HandleFunc("POST /api/providers/kilocode/models/refresh", kcH.RefreshModels)
		mux.HandleFunc("POST /api/providers/kilocode/models/custom", kcH.AddCustomModel)
		mux.HandleFunc("DELETE /api/providers/kilocode/models/custom/{id...}", kcH.DeleteCustomModel)
		mux.HandleFunc("DELETE /api/providers/kilocode/models/custom", kcH.DeleteCustomModel)
		mux.HandleFunc("GET /api/providers/kilo/free-models", kcH.GetFreeModels)
	}

	// Command Code Provider Routes
	if ccClient != nil {
		ccH := NewCommandCodeHandler(ccClient, ms)
		mux.HandleFunc("GET /api/providers/commandcode/accounts", ccH.ListAccounts)
		mux.HandleFunc("POST /api/providers/commandcode/accounts", ccH.CreateAccount)
		mux.HandleFunc("PUT /api/providers/commandcode/accounts/{id}", ccH.UpdateAccount)
		mux.HandleFunc("DELETE /api/providers/commandcode/accounts/{id}", ccH.DeleteAccount)
		mux.HandleFunc("POST /api/providers/commandcode/accounts/{id}/test", ccH.TestAccount)
		mux.HandleFunc("GET /api/providers/commandcode/models", ccH.ListModels)
		mux.HandleFunc("PUT /api/providers/commandcode/models", ccH.UpdateModels)
		mux.HandleFunc("POST /api/providers/commandcode/models/refresh", ccH.RefreshModels)
		mux.HandleFunc("POST /api/providers/commandcode/models/custom", ccH.AddCustomModel)
		mux.HandleFunc("DELETE /api/providers/commandcode/models/custom/{id...}", ccH.DeleteCustomModel)
		mux.HandleFunc("DELETE /api/providers/commandcode/models/custom", ccH.DeleteCustomModel)
	}

	// Custom OpenAI-compatible Provider Routes
	if cpStore != nil {
		if cpClient == nil {
			cpClient = customprovider.NewClient()
		}
		cpH := NewCustomProviderHandler(cpStore, cpClient, ms)
		mux.HandleFunc("GET /api/providers/custom", cpH.List)
		mux.HandleFunc("POST /api/providers/custom", cpH.Create)
		mux.HandleFunc("GET /api/providers/custom/{id}", cpH.Get)
		mux.HandleFunc("PUT /api/providers/custom/{id}", cpH.Update)
		mux.HandleFunc("DELETE /api/providers/custom/{id}", cpH.Delete)
		mux.HandleFunc("POST /api/providers/custom/{id}/sync", cpH.SyncModels)
		mux.HandleFunc("GET /api/providers/custom/{id}/models", cpH.ListModels)
		mux.HandleFunc("PUT /api/providers/custom/{id}/models", cpH.UpdateModels)
		mux.HandleFunc("POST /api/providers/custom/{id}/models/custom", cpH.AddCustomModel)
		mux.HandleFunc("DELETE /api/providers/custom/{id}/models/custom/{modelId...}", cpH.DeleteCustomModel)
		mux.HandleFunc("DELETE /api/providers/custom/{id}/models/custom", cpH.DeleteCustomModel)
	}

	// Unknown API paths must not fall through to the SPA handler, which answers
	// 200 text/html and makes clients fail with an opaque parse error.
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{
				"message": fmt.Sprintf("Unknown endpoint %s %s on this router. Supported: POST /v1/chat/completions, GET /v1/models.", r.Method, r.URL.Path),
				"type":    "invalid_request_error",
			},
		})
	})

	if len(staticFS) > 0 && staticFS[0] != nil {
		mux.Handle("/", spaHandler(staticFS[0]))
	}

	return corsMiddleware(apiRequestLogger(hostGuard(authMiddleware(authSvc, ks, mux))))
}

// apiRequestLogger records inbound API traffic when LUN_DEBUG_REQUESTS=1.
// It exists to answer "is the client even reaching this router, and on which
// endpoint?" when an agent UI appears to reply with nothing.
func apiRequestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if os.Getenv("LUN_DEBUG_REQUESTS") != "1" || !strings.HasPrefix(r.URL.Path, "/v1/") {
			next.ServeHTTP(w, r)
			return
		}

		// Never log bodies or credentials: prompts and pasted keys end up in both.
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		fmt.Fprintf(os.Stderr, "[req] %s %s ua=%q auth=%v bytes=%d\n",
			r.Method, r.URL.Path, r.Header.Get("User-Agent"),
			r.Header.Get("Authorization") != "" || r.Header.Get("x-api-key") != "",
			r.ContentLength)
		next.ServeHTTP(rec, r)
		fmt.Fprintf(os.Stderr, "[req] %s %s -> %d\n", r.Method, r.URL.Path, rec.status)
	})
}

// authKindKey records how a request was authenticated so handlers can tell a
// router API key apart from a dashboard session.
type authKindKey struct{}

const (
	authKindAPIKey  = "api_key"
	authKindSession = "session"
)

func withAuthKind(r *http.Request, kind string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), authKindKey{}, kind))
}

// authKindFrom returns the auth method stamped by authMiddleware, or "" when the
// request never passed through it.
func authKindFrom(r *http.Request) string {
	kind, _ := r.Context().Value(authKindKey{}).(string)
	return kind
}

// isProtectedPath lists every path that must present a credential. Static assets
// and the SPA shell are deliberately excluded: the shell holds no data, and the
// dashboard renders nothing until /api/auth/status says it is authenticated.
func isProtectedPath(path string) bool {
	switch {
	case strings.HasPrefix(path, "/api/"), strings.HasPrefix(path, "/v1/"):
		return true
	case path == "/messages", path == "/messages/count_tokens", path == "/models":
		return true
	case strings.HasPrefix(path, "/models/"):
		return true
	}
	return false
}

// isInferencePath lists the endpoints external clients reach with a router API
// key. They accept either a key or a dashboard session. Every /v1 path is
// included so a key holder hitting a typo'd route gets the router's own 404
// instead of an authentication error.
func isInferencePath(path string) bool {
	if strings.HasPrefix(path, "/v1/") {
		return true
	}
	switch path {
	case "/api/chat/completions",
		"/messages", "/messages/count_tokens",
		"/models":
		return true
	}
	return strings.HasPrefix(path, "/models/")
}

// hasValidRouterKey reports whether the request carries a live router API key.
func hasValidRouterKey(ks *store.KeyStore, r *http.Request) bool {
	if ks == nil {
		return false
	}
	token := apiKeyFromRequest(r)
	if token == "" && isInferencePath(r.URL.Path) {
		token = strings.TrimSpace(r.URL.Query().Get("key"))
	}
	if token == "" {
		return false
	}
	key, ok := ks.FindByKey(token)
	return ok && key.IsActive
}

// hasValidSession reports whether the request carries a live dashboard session.
func hasValidSession(authSvc *auth.Service, r *http.Request) bool {
	if authSvc == nil || !authSvc.IsAuthEnabled() {
		return false
	}
	token := ExtractSessionToken(r)
	return token != "" && authSvc.ValidateSession(token)
}

func writeAuthError(w http.ResponseWriter, status int, message, kind string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"message": message, "type": kind},
	})
}

func authMiddleware(authSvc *auth.Service, ks *store.KeyStore, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path

		// Public surface: SPA assets, the health probe, and the auth bootstrap.
		// /api/auth/setup is reachable but loopback-gated inside the handler.
		if !isProtectedPath(path) || path == "/api/health" {
			next.ServeHTTP(w, r)
			return
		}

		switch path {
		case "/api/auth/status", "/api/auth/login", "/api/auth/logout", "/api/auth/setup":
			next.ServeHTTP(w, r)
			return
		}

		// Inference endpoints accept a router API key (external clients) or a
		// dashboard session (playground). Anything else is rejected outright, so
		// a made-up credential can never dispatch to a provider account.
		if isInferencePath(path) {
			if hasValidRouterKey(ks, r) {
				next.ServeHTTP(w, withAuthKind(r, authKindAPIKey))
				return
			}
			if hasValidSession(authSvc, r) {
				next.ServeHTTP(w, withAuthKind(r, authKindSession))
				return
			}
			writeAuthError(w, http.StatusUnauthorized,
				"Missing or invalid API key. Provide Authorization: Bearer <key>.",
				"authentication_error")
			return
		}

		// Everything else is an administrative endpoint and requires a session.
		if authSvc == nil || !authSvc.IsAuthEnabled() {
			writeAuthError(w, http.StatusForbidden,
				"Setup required: no master password is configured. Open the dashboard from localhost and set one.",
				"setup_required")
			return
		}

		if !hasValidSession(authSvc, r) {
			writeAuthError(w, http.StatusUnauthorized,
				"Authentication required. Please log in.",
				"authentication_error")
			return
		}

		next.ServeHTTP(w, withAuthKind(r, authKindSession))
	})
}

// hostGuard blocks cross-site browser requests that do not come from an allowed
// origin, and (when LUN_ALLOWED_HOSTS is set) enforces a strict Host allowlist as
// DNS-rebinding protection. Command-line clients send no Origin header and stay
// unaffected.
func hostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && !originAllowed(origin, r.Host) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{
					"message": "Cross-site request blocked. Add this origin to LUN_ALLOWED_ORIGINS if it is legitimate.",
					"type":    "invalid_request_error",
				},
			})
			return
		}

		if strings.TrimSpace(os.Getenv("LUN_ALLOWED_HOSTS")) != "" && !hostAllowed(r.Host) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusMisdirectedRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{
					"message": "Unrecognized Host header. Add this hostname to LUN_ALLOWED_HOSTS.",
					"type":    "invalid_request_error",
				},
			})
			return
		}

		next.ServeHTTP(w, r)
	})
}

func hostAllowed(hostHeader string) bool {
	host := hostHeader
	if h, _, err := net.SplitHostPort(hostHeader); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "" {
		// HTTP/1.0 without a Host header; the browser cannot abuse it.
		return true
	}

	if ip := net.ParseIP(host); ip != nil {
		return true
	}

	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}

	// Single-label machine names (http://mybox:20128) are not registrable domains,
	// so they cannot be used for DNS rebinding.
	if !strings.Contains(host, ".") {
		return true
	}

	for _, allowed := range strings.Split(os.Getenv("LUN_ALLOWED_HOSTS"), ",") {
		if strings.EqualFold(strings.TrimSpace(allowed), host) {
			return true
		}
	}
	return false
}

func originAllowed(origin, requestHost string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}

	// Same origin as the request: always fine.
	if strings.EqualFold(u.Host, requestHost) {
		return true
	}

	host := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		// Allows a Vite dev server on another loopback port.
		return true
	}

	for _, allowed := range strings.Split(os.Getenv("LUN_ALLOWED_ORIGINS"), ",") {
		if strings.EqualFold(strings.TrimSpace(allowed), origin) {
			return true
		}
	}
	return false
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")

		origin := r.Header.Get("Origin")
		allowed := origin != "" && originAllowed(origin, r.Host)
		if allowed {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, x-api-key, anthropic-version, anthropic-beta, X-Auth-Token, x-opencode-session, x-opencode-session-id")
			w.Header().Set("Access-Control-Max-Age", "600")
		}

		if r.Method == http.MethodOptions {
			if origin != "" && !allowed {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}
func spaHandler(distFS fs.FS) http.Handler {
	fileServer := http.FileServerFS(distFS)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/v1/") {
			http.NotFound(w, r)
			return
		}

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}

		cleanPath := strings.TrimPrefix(r.URL.Path, "/")
		if cleanPath == "" {
			serveIndex(w, r, distFS)
			return
		}

		f, err := distFS.Open(cleanPath)
		if err != nil {
			serveIndex(w, r, distFS)
			return
		}
		defer f.Close()

		stat, err := f.Stat()
		if err != nil || stat.IsDir() {
			serveIndex(w, r, distFS)
			return
		}

		fileServer.ServeHTTP(w, r)
	})
}

func serveIndex(w http.ResponseWriter, r *http.Request, distFS fs.FS) {
	indexFile, err := distFS.Open("index.html")
	if err != nil {
		http.Error(w, "Frontend not built. Please run pnpm build or pnpm compile.", http.StatusNotFound)
		return
	}
	defer indexFile.Close()

	stat, err := indexFile.Stat()
	if err != nil {
		http.Error(w, "Failed to stat index.html", http.StatusInternalServerError)
		return
	}

	if rs, ok := indexFile.(io.ReadSeeker); ok {
		http.ServeContent(w, r, "index.html", stat.ModTime(), rs)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.Copy(w, indexFile)
}
