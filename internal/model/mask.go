package model

// MaskSecret renders a credential as a short, non-reversible preview so the
// dashboard can show "something is configured" without ever shipping the secret
// to the browser.
func MaskSecret(secret string) string {
	if secret == "" {
		return ""
	}
	if len(secret) <= 8 {
		return "••••••••"
	}
	return secret[:4] + "••••••••" + secret[len(secret)-4:]
}
