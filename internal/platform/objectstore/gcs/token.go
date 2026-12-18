package gcs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// metadataURL is where a Google runtime hands out the access token of the
// service account the workload runs as.
const metadataURL = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"

// earlyRefresh is how long before stated expiry a cached token is abandoned,
// covering clock skew plus the flight time of the request it is about to
// authenticate.
const earlyRefresh = 2 * time.Minute

// StaticTokens is an access token somebody else obtained.
//
// It is the exception MetadataTokens names: a target with no metadata server.
// That is a developer running against a real bucket with
// `gcloud auth print-access-token`, and an acceptance test running against a
// fixture one. It is still not a key file — a bearer token with an hour's life
// that cappy neither stores nor refreshes — which is why this is a string and
// not a credentials loader.
type StaticTokens string

func (s StaticTokens) Token(context.Context) (string, error) {
	if s == "" {
		return "", errors.New("gcs: no access token")
	}
	return string(s), nil
}

// MetadataTokens is the credential a hosted cappy uses: the runtime's own
// service account, read from the metadata server.
//
// There is deliberately no service-account key file and no gcloud user
// credential here. A key file is a secret that has to be stored, rotated and
// kept out of an image, and the reason to host cappy on a Google runtime at all
// is that it does not need one. What would bring one back is a deployment
// target with no metadata server — and that is the moment to add it, not
// before.
type MetadataTokens struct {
	url        string
	httpClient *http.Client

	mu     sync.Mutex
	token  string
	expiry time.Time
	now    func() time.Time
}

// MetadataOption configures a MetadataTokens.
type MetadataOption func(*MetadataTokens)

// NewMetadataTokens returns a token source backed by the metadata server.
func NewMetadataTokens(opts ...MetadataOption) *MetadataTokens {
	m := &MetadataTokens{
		url: metadataURL,
		// The metadata server is on the local link and answers immediately or
		// not at all; a long timeout here only delays a clear failure.
		httpClient: httpx.New(httpx.WithTimeout(5 * time.Second)),
		now:        time.Now,
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// Token implements TokenSource, returning a cached token until shortly before
// it expires.
//
// The lock is held across the network call so that concurrent writers do not
// each discover an empty cache and each fetch a token. That costs one round
// trip an hour and saves a burst.
func (m *MetadataTokens) Token(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.token != "" && m.now().Before(m.expiry.Add(-earlyRefresh)) {
		return m.token, nil
	}

	token, expiresIn, err := m.request(ctx)
	if err != nil {
		return "", err
	}

	m.token = token
	m.expiry = m.now().Add(time.Duration(expiresIn) * time.Second)
	return token, nil
}

func (m *MetadataTokens) request(ctx context.Context) (string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.url, nil)
	if err != nil {
		return "", 0, fmt.Errorf("gcs: build metadata server request: %w", err)
	}
	// The metadata server refuses any request without this, which is what stops
	// a stray redirect or a confused proxy from being handed a credential.
	req.Header.Set("Metadata-Flavor", "Google")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("gcs: reach the metadata server: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if err != nil {
		return "", 0, fmt.Errorf("gcs: read the metadata server's answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("gcs: metadata server refused (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var decoded struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return "", 0, fmt.Errorf("gcs: decode the metadata server's answer: %w", err)
	}
	if decoded.AccessToken == "" {
		return "", 0, fmt.Errorf("gcs: the metadata server returned no access_token")
	}
	if decoded.ExpiresIn <= 0 {
		// Caching a token with no stated lifetime as though it were permanent
		// is the failure that outlives the deploy that caused it.
		decoded.ExpiresIn = int((10 * time.Minute).Seconds())
	}
	return decoded.AccessToken, decoded.ExpiresIn, nil
}
