package commandcode

import (
	"time"

	"lun-router/internal/model"
)

// Account is one Command Code CLI API key (user_xxx from ~/.commandcode/auth.json).
type Account struct {
	ID        string    `json:"id"`
	Name      string    `json:"name,omitempty"`
	APIKey    string    `json:"apiKey,omitempty"`
	IsActive  bool      `json:"isActive"`
	CreatedAt time.Time `json:"createdAt"`

	// Populated only by Sanitized().
	HasAPIKey     bool   `json:"hasApiKey,omitempty"`
	APIKeyPreview string `json:"apiKeyPreview,omitempty"`
}

// Sanitized returns a copy that is safe to serialize to a browser.
func (a Account) Sanitized() Account {
	return Account{
		ID:            a.ID,
		Name:          a.Name,
		IsActive:      a.IsActive,
		CreatedAt:     a.CreatedAt,
		HasAPIKey:     a.APIKey != "",
		APIKeyPreview: model.MaskSecret(a.APIKey),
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

// CatalogModel is one row of GET /provider/v1/models?view=client.
type CatalogModel struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	ContextLength   int      `json:"context_length"`
	MaxOutput       int      `json:"maxOutputTokens"`
	InputModalities []string `json:"inputModalities"`
	Hidden          bool     `json:"hidden"`
}
