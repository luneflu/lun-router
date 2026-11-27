package handler

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"lun-router/internal/auth"
)

const sessionCookieName = "lun_session"

type AuthHandler struct {
	svc *auth.Service
	lim *loginLimiter
}

func NewAuthHandler(svc *auth.Service) *AuthHandler {
	return &AuthHandler{svc: svc, lim: newLoginLimiter()}
}

type AuthStatusResponse struct {
	AuthEnabled   bool `json:"auth_enabled"`
	SetupRequired bool `json:"setup_required"`
	Authenticated bool `json:"authenticated"`
}

type PasswordRequest struct {
	Password string `json:"password"`
}

type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// ExtractSessionToken extracts session token from cookie, Authorization header, or X-Auth-Token.
// It never returns router API keys (sk-...): those are validated separately.
func ExtractSessionToken(r *http.Request) string {
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
		return cookie.Value
	}
	// The X-Auth-Token header is unambiguous: it exists only for session tokens.
	if xToken := strings.TrimSpace(r.Header.Get("X-Auth-Token")); xToken != "" {
		return xToken
	}
	// Authorization: Bearer is shared with router API keys, so only treat it as a
	// session token when it is not a known key. Callers pass the key store to do
	// that disambiguation; here we accept the raw value and let ValidateSession
	// reject anything that is not a live session.
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
	}
	return ""
}

// bearerToken returns the raw Authorization: Bearer value, if present.
func bearerToken(r *http.Request) string {
	authHeader := r.Header.Get("Authorization")
	if !strings.HasPrefix(authHeader, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
}

// apiKeyFromRequest returns a router API key carried by the request, if any. It
// looks at x-api-key and Authorization: Bearer and never returns session tokens.
func apiKeyFromRequest(r *http.Request) string {
	if key := strings.TrimSpace(r.Header.Get("x-api-key")); key != "" {
		return key
	}
	if token := bearerToken(r); token != "" && !strings.HasPrefix(token, "lun-") {
		return token
	}
	return ""
}

// remoteIsLoopback reports whether the TCP peer is the local machine.
func remoteIsLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// cookieSecure marks the session cookie Secure when the request arrived over TLS
// or through a reverse proxy that terminated TLS.
func cookieSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   cookieSecure(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
}

func writeJSONStatus(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// GET /api/auth/status
func (h *AuthHandler) Status(w http.ResponseWriter, r *http.Request) {
	if h.svc == nil || !h.svc.IsAuthEnabled() {
		writeJSONStatus(w, http.StatusOK, AuthStatusResponse{
			AuthEnabled:   false,
			SetupRequired: true,
			Authenticated: false,
		})
		return
	}

	authenticated := h.svc.ValidateSession(ExtractSessionToken(r))

	writeJSONStatus(w, http.StatusOK, AuthStatusResponse{
		AuthEnabled:   true,
		SetupRequired: false,
		Authenticated: authenticated,
	})
}

// POST /api/auth/setup
//
// First-run password creation. An unauthenticated caller would otherwise be able
// to claim the instance and lock the operator out, so it is loopback-only unless
// the operator explicitly opts into remote setup.
func (h *AuthHandler) Setup(w http.ResponseWriter, r *http.Request) {
	if h.svc == nil {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]string{"error": "Auth service unavailable"})
		return
	}

	if h.svc.IsAuthEnabled() {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "Password already configured"})
		return
	}

	if !remoteIsLoopback(r) && os.Getenv("LUN_ALLOW_REMOTE_SETUP") != "1" {
		writeJSONStatus(w, http.StatusForbidden, map[string]string{
			"error": "Initial password setup is only allowed from localhost. Open the dashboard on the server itself, or start the router with ADMIN_PASSWORD set.",
		})
		return
	}

	if !h.lim.allow(clientAddr(r)) {
		writeJSONStatus(w, http.StatusTooManyRequests, map[string]string{"error": "Too many attempts. Try again later."})
		return
	}

	var req PasswordRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "Invalid request body"})
		return
	}

	// SetupPassword refuses when a password is already set, closing the race
	// between the check above and this write.
	if err := h.svc.SetupPassword(req.Password); err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	token, err := h.svc.CreateSession()
	if err != nil {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]string{"error": "Failed to create session"})
		return
	}

	setSessionCookie(w, r, token, 30*24*3600)
	writeJSONStatus(w, http.StatusOK, map[string]any{"success": true})
}

// POST /api/auth/login
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	if h.svc == nil || !h.svc.IsAuthEnabled() {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "Auth not configured. Please setup password first."})
		return
	}

	if !h.lim.allow(clientAddr(r)) {
		writeJSONStatus(w, http.StatusTooManyRequests, map[string]string{"error": "Too many login attempts. Try again later."})
		return
	}

	var req PasswordRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "Invalid request body"})
		return
	}

	if !h.svc.VerifyPassword(req.Password) {
		writeJSONStatus(w, http.StatusUnauthorized, map[string]string{"error": "Invalid password"})
		return
	}

	token, err := h.svc.CreateSession()
	if err != nil {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]string{"error": "Failed to create session"})
		return
	}

	h.lim.reset(clientAddr(r))
	setSessionCookie(w, r, token, 30*24*3600)
	writeJSONStatus(w, http.StatusOK, map[string]any{"success": true})
}

// POST /api/auth/logout
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if h.svc != nil {
		if token := ExtractSessionToken(r); token != "" {
			h.svc.RevokeSession(token)
		}
	}

	setSessionCookie(w, r, "", -1)
	writeJSONStatus(w, http.StatusOK, map[string]bool{"success": true})
}

// POST /api/auth/change-password
func (h *AuthHandler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	if h.svc == nil || !h.svc.IsAuthEnabled() {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "Auth not enabled"})
		return
	}

	if !h.svc.ValidateSession(ExtractSessionToken(r)) {
		writeJSONStatus(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
		return
	}

	if !h.lim.allow(clientAddr(r)) {
		writeJSONStatus(w, http.StatusTooManyRequests, map[string]string{"error": "Too many attempts. Try again later."})
		return
	}

	var req ChangePasswordRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "Invalid request body"})
		return
	}

	// ChangePassword revokes every session; issue a fresh one so the operator who
	// performed the rotation stays signed in.
	if err := h.svc.ChangePassword(req.CurrentPassword, req.NewPassword); err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	token, err := h.svc.CreateSession()
	if err != nil {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]string{"error": "Password changed but failed to create a new session"})
		return
	}

	h.lim.reset(clientAddr(r))
	setSessionCookie(w, r, token, 30*24*3600)
	writeJSONStatus(w, http.StatusOK, map[string]bool{"success": true})
}

func clientAddr(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// loginLimiter is a small per-client fixed-window throttle for password
// attempts. It exists so a reachable router cannot be brute-forced offline-fast.
type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string]*attemptWindow
	window   time.Duration
	max      int
}

type attemptWindow struct {
	count int
	reset time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{
		attempts: make(map[string]*attemptWindow),
		window:   time.Minute,
		max:      10,
	}
}

func (l *loginLimiter) allow(client string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	w, ok := l.attempts[client]
	if !ok || now.After(w.reset) {
		l.attempts[client] = &attemptWindow{count: 1, reset: now.Add(l.window)}
		return true
	}

	if w.count >= l.max {
		return false
	}
	w.count++
	return true
}

func (l *loginLimiter) reset(client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, client)
}
