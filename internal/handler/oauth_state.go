package handler

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// oauthStateStore issues and consumes single-use CSRF tokens for outbound OAuth
// flows. Without this, an attacker can hand the victim a callback URL carrying
// the attacker's authorization code and have it exchanged into the victim's
// router (login CSRF / account injection).
type oauthStateStore struct {
	mu      sync.Mutex
	pending map[string]time.Time
	ttl     time.Duration
}

func newOAuthStateStore() *oauthStateStore {
	return &oauthStateStore{
		pending: make(map[string]time.Time),
		ttl:     15 * time.Minute,
	}
}

func (s *oauthStateStore) issue() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	state := hex.EncodeToString(b)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked()
	s.pending[state] = time.Now().Add(s.ttl)
	return state, nil
}

// register records a caller-supplied state so it can be validated on the way
// back. Callers hand us the value they will send to the identity provider.
func (s *oauthStateStore) register(state string) bool {
	if len(state) < 8 || len(state) > 256 {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked()
	s.pending[state] = time.Now().Add(s.ttl)
	return true
}

// consume validates and burns a state. A state can only be used once.
func (s *oauthStateStore) consume(state string) bool {
	if state == "" {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	expiry, ok := s.pending[state]
	if !ok {
		return false
	}
	delete(s.pending, state)
	return time.Now().Before(expiry)
}

func (s *oauthStateStore) gcLocked() {
	now := time.Now()
	for state, expiry := range s.pending {
		if now.After(expiry) {
			delete(s.pending, state)
		}
	}
}
