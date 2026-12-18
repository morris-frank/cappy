package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"

	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// envGraphRefreshToken hands in the one delegated refresh token a pull without
// --registered reads as. Rotations are kept in memory only.
const envGraphRefreshToken = "CAPPY_MSGRAPH_REFRESH_TOKEN"

// graphTokens is that handed-in token. No machine keeps a sign-in of its own:
// the Keychain item `capture login` wrote went with it, and each reader now
// signs in at serve's /teams. None handed in wraps secrets.ErrNotFound, exit 4.
func graphTokens() (msgraph.TokenStore, error) {
	held, err := secrets.Resolve(envGraphRefreshToken)
	if err != nil {
		return nil, err
	}
	return &heldToken{token: held}, nil
}

// heldToken is a refresh token handed in, its rotations kept for this process.
type heldToken struct{ token string }

func (h *heldToken) Read(context.Context) (string, bool, error) { return h.token, h.token != "", nil }
func (h *heldToken) Write(_ context.Context, token string) error {
	h.token = token
	return nil
}

// randomURLSafe is a PKCE verifier or a state, for serve's /teams sign-in.
func randomURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
