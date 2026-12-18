package gcs

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// WithCredentialsPath reads the credential from somewhere other than the path
// gcloud writes, which is how the tests reach a fixture.
func WithCredentialsPath(path string) UserOption {
	return func(u *UserTokens) { u.path = path }
}

// WithTokenEndpoint points the exchange at something other than Google, which
// is the other half of reaching a fixture.
func WithTokenEndpoint(raw string) UserOption {
	return func(u *UserTokens) { u.endpoint = strings.TrimSuffix(raw, "/") }
}

// WithMetadataURL points at something other than the real metadata server,
// which is how the tests reach a fixture.
func WithMetadataURL(raw string) MetadataOption {
	return func(m *MetadataTokens) { m.url = strings.TrimSuffix(raw, "/") }
}

// WithIAMEndpoints points the signer at fixtures rather than Google.
func WithIAMEndpoints(email, signBlob string) IAMOption {
	return func(i *IAMSigner) { i.emailURL, i.signBlobURL = email, signBlob }
}

// SignedURLAt is SignedURL at a fixed instant, so a test can state the URL.
func (s *Store) SignedURLAt(ctx context.Context, key string, ttl time.Duration, now time.Time) (string, error) {
	return s.signedURL(ctx, http.MethodGet, key, ttl, now)
}

// SignedUploadURLAt is SignedUploadURL at a fixed instant.
func (s *Store) SignedUploadURLAt(ctx context.Context, key string, ttl time.Duration, now time.Time) (string, error) {
	return s.signedURL(ctx, http.MethodPut, key, ttl, now)
}
