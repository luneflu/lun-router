package antigravity

import (
	"time"

	"lun-router/internal/model"
)

type Account struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	ProjectID    string    `json:"projectId"`
	AccessToken  string    `json:"accessToken,omitempty"`
	RefreshToken string    `json:"refreshToken,omitempty"`
	ExpiresAt    time.Time `json:"expiresAt"`
	IsActive     bool      `json:"isActive"`
	CreatedAt    time.Time `json:"createdAt"`

	// Presence flags + preview are what the dashboard renders. They are only
	// populated by Sanitized(); the raw tokens above never leave the server.
	HasAccessToken  bool   `json:"hasAccessToken,omitempty"`
	HasRefreshToken bool   `json:"hasRefreshToken,omitempty"`
	TokenPreview    string `json:"tokenPreview,omitempty"`
}

// Sanitized returns a copy that is safe to serialize to a browser: credentials
// are replaced by a presence flag and a masked preview.
func (a Account) Sanitized() Account {
	preview := a.AccessToken
	if a.RefreshToken != "" {
		preview = a.RefreshToken
	}

	return Account{
		ID:              a.ID,
		Email:           a.Email,
		ProjectID:       a.ProjectID,
		ExpiresAt:       a.ExpiresAt,
		IsActive:        a.IsActive,
		CreatedAt:       a.CreatedAt,
		HasAccessToken:  a.AccessToken != "",
		HasRefreshToken: a.RefreshToken != "",
		TokenPreview:    model.MaskSecret(preview),
	}
}

// SanitizedAccounts maps Sanitized over a slice.
func SanitizedAccounts(accounts []Account) []Account {
	out := make([]Account, len(accounts))
	for i, a := range accounts {
		out[i] = a.Sanitized()
	}
	return out
}

type ModelInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Object  string `json:"object"`
	OwnedBy string `json:"owned_by"`
	Enabled bool   `json:"enabled"`
}

type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	TokenType    string `json:"token_type"`
	Scope        string `json:"scope"`
}

type QuotaItem struct {
	Name                string  `json:"name"`
	ModelKey            string  `json:"modelKey,omitempty"`
	Used                int64   `json:"used"`
	Total               int64   `json:"total"`
	RemainingPercentage float64 `json:"remainingPercentage"`
	ResetAt             string  `json:"resetAt,omitempty"`
	Unlimited           bool    `json:"unlimited,omitempty"`
}

type AccountUsage struct {
	AccountID string               `json:"accountId"`
	Email     string               `json:"email"`
	Plan      string               `json:"plan"`
	Message   string               `json:"message,omitempty"`
	Quotas    map[string]QuotaItem `json:"quotas"`
	FetchedAt time.Time            `json:"fetchedAt"`
}
