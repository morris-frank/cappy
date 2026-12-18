package gcs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// A V4 signed URL, signed by hand as the rest of this package speaks GCS: the
// canonical request and string-to-sign of
// https://cloud.google.com/storage/docs/authentication/canonical-requests,
// GOOG4-RSA-SHA256 over the host header alone, payload unsigned.
const (
	signingAlgorithm = "GOOG4-RSA-SHA256"
	signedHost       = "storage.googleapis.com"
	// maxSignedTTL is V4's own ceiling, seven days.
	maxSignedTTL = 7 * 24 * time.Hour
)

const (
	// emailURL is where a Google runtime names the service account it runs as.
	emailURL = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/email"
	// signBlobURL is IAM Credentials' signBlob, %s the account's email.
	signBlobURL = "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/%s:signBlob"
)

// ErrNoSigner is a store asked to sign a URL with no identity to sign as.
var ErrNoSigner = errors.New("gcs: no identity to sign a URL as")

// Signer signs bytes as a service account, which a V4 URL names.
type Signer interface {
	Email(ctx context.Context) (string, error)
	SignBlob(ctx context.Context, payload []byte) ([]byte, error)
}

// WithSigner supplies the identity SignedURL signs as. Without one it is
// ErrNoSigner.
func WithSigner(signer Signer) Option {
	return func(s *Store) { s.signer = signer }
}

// SignedURL implements objectstore.URLSigner.
func (s *Store) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.signedURL(ctx, http.MethodGet, key, ttl, time.Now().UTC())
}

// SignedUploadURL implements objectstore.UploadURLSigner.
func (s *Store) SignedUploadURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.signedURL(ctx, http.MethodPut, key, ttl, time.Now().UTC())
}

func (s *Store) signedURL(ctx context.Context, method, key string, ttl time.Duration, now time.Time) (string, error) {
	if s.signer == nil {
		return "", ErrNoSigner
	}
	if ttl <= 0 || ttl > maxSignedTTL {
		return "", fmt.Errorf("gcs: a signed URL lives between a second and seven days, not %s", ttl)
	}
	email, err := s.signer.Email(ctx)
	if err != nil {
		return "", fmt.Errorf("gcs: name the signing identity: %w", err)
	}
	stamp, day := now.Format("20060102T150405Z"), now.Format("20060102")
	scope := day + "/auto/storage/goog4_request"
	query := map[string]string{
		"X-Goog-Algorithm":     signingAlgorithm,
		"X-Goog-Credential":    email + "/" + scope,
		"X-Goog-Date":          stamp,
		"X-Goog-Expires":       strconv.Itoa(int(ttl.Seconds())),
		"X-Goog-SignedHeaders": "host",
	}
	path := "/" + uriEncode(s.bucket, false) + "/" + uriEncode(s.prefix+key, true)
	canonicalQuery := canonical(query)
	request := strings.Join([]string{
		method, path, canonicalQuery, "host:" + signedHost + "\n", "host", "UNSIGNED-PAYLOAD",
	}, "\n")
	digest := sha256.Sum256([]byte(request))
	toSign := strings.Join([]string{signingAlgorithm, stamp, scope, hex.EncodeToString(digest[:])}, "\n")

	signature, err := s.signer.SignBlob(ctx, []byte(toSign))
	if err != nil {
		return "", fmt.Errorf("gcs: sign a URL to %s: %w", key, err)
	}
	return "https://" + signedHost + path + "?" + canonicalQuery + "&X-Goog-Signature=" + hex.EncodeToString(signature), nil
}

// canonical is a query sorted by key, every key and value percent-encoded.
func canonical(query map[string]string) string {
	keys := make([]string, 0, len(query))
	for k := range query {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, uriEncode(k, false)+"="+uriEncode(query[k], false))
	}
	return strings.Join(pairs, "&")
}

// uriEncode percent-encodes all but RFC 3986's unreserved characters, and the
// slash too unless keepSlash: an object name's slashes stay literal in a path.
func uriEncode(s string, keepSlash bool) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9',
			c == '-', c == '.', c == '_', c == '~', keepSlash && c == '/':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// IAMSigner signs as the runtime's own service account through IAM
// Credentials' signBlob — no key file, as MetadataTokens holds none. It needs
// iam.serviceAccounts.signBlob on that account, which
// roles/iam.serviceAccountTokenCreator granted on itself carries; without it
// every signature is a 403, said in words.
type IAMSigner struct {
	tokens      TokenSource
	emailURL    string
	signBlobURL string
	httpClient  *http.Client
}

// IAMOption configures an IAMSigner.
type IAMOption func(*IAMSigner)

// WithIAMHTTPClient replaces the client the signer calls with.
func WithIAMHTTPClient(c *http.Client) IAMOption {
	return func(i *IAMSigner) { i.httpClient = c }
}

// NewIAMSigner returns a signer spending tokens, whose scope must reach IAM
// Credentials: the metadata server's cloud-platform token does.
func NewIAMSigner(tokens TokenSource, opts ...IAMOption) *IAMSigner {
	i := &IAMSigner{
		tokens:      tokens,
		emailURL:    emailURL,
		signBlobURL: signBlobURL,
		httpClient:  httpx.New(httpx.WithTimeout(30 * time.Second)),
	}
	for _, opt := range opts {
		opt(i)
	}
	return i
}

// Email implements Signer from the metadata server.
func (i *IAMSigner) Email(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, i.emailURL, nil)
	if err != nil {
		return "", fmt.Errorf("gcs: build the email request: %w", err)
	}
	req.Header.Set("Metadata-Flavor", "Google")
	body, err := i.call(req)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(body)), nil
}

// SignBlob implements Signer through IAM Credentials.
func (i *IAMSigner) SignBlob(ctx context.Context, payload []byte) ([]byte, error) {
	email, err := i.Email(ctx)
	if err != nil {
		return nil, err
	}
	token, err := i.tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	request, _ := json.Marshal(map[string]string{"payload": base64.StdEncoding.EncodeToString(payload)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf(i.signBlobURL, url.PathEscape(email)), bytes.NewReader(request))
	if err != nil {
		return nil, fmt.Errorf("gcs: build signBlob: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	body, err := i.call(req)
	if err != nil {
		return nil, err
	}
	var signed struct {
		SignedBlob string `json:"signedBlob"`
	}
	if err := json.Unmarshal(body, &signed); err != nil {
		return nil, fmt.Errorf("gcs: decode signBlob: %w", err)
	}
	return base64.StdEncoding.DecodeString(signed.SignedBlob)
}

func (i *IAMSigner) call(req *http.Request) ([]byte, error) {
	resp, err := i.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gcs: %s: %w", redact(req.URL.String()), err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if err != nil {
		return nil, fmt.Errorf("gcs: read %s: %w", redact(req.URL.String()), err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gcs: %s refused (%d): %s", redact(req.URL.String()), resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}
