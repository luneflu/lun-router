package handler

import (
	"net/http"
	"testing"

	"lun-router/internal/auth"
)

// newTestAuthService returns an auth service with a configured password and one
// live dashboard session.
func newTestAuthService(t *testing.T) (*auth.Service, string) {
	t.Helper()

	svc, err := auth.NewService(t.TempDir())
	if err != nil {
		t.Fatalf("auth service: %v", err)
	}
	if err := svc.SetupPassword("test-password-123"); err != nil {
		t.Fatalf("setup password: %v", err)
	}

	// Session tokens are random; overwrite the fixed value into the map via a
	// real session and reuse that token.
	token, err := svc.CreateSession()
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	return svc, token
}

// withDashboardSession wraps a router so requests without an explicit credential
// are authenticated as the dashboard operator.
func withDashboardSession(h http.Handler, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" && r.Header.Get("x-api-key") == "" {
			r.Header.Set("X-Auth-Token", token)
		}
		h.ServeHTTP(w, r)
	})
}
