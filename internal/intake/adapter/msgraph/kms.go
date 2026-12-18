package msgraph

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// KMS is a Cipher over Cloud KMS's REST API, spoken through httpx as gcs
// speaks storage's: two POSTs do not earn cloud.google.com/go/kms's grpc.
type KMS struct {
	key        string
	tokens     GoogleTokens
	baseURL    string
	httpClient *http.Client
}

// GoogleTokens is an OAuth access token for the KMS API: gcs's metadata or
// user tokens, handed in by the composition root.
type GoogleTokens interface {
	Token(ctx context.Context) (string, error)
}

// KMSOption configures a KMS.
type KMSOption func(*KMS)

// WithKMSBaseURL points KMS at something other than Google, a test's fixture.
func WithKMSBaseURL(raw string) KMSOption {
	return func(k *KMS) { k.baseURL = strings.TrimSuffix(raw, "/") }
}

// NewKMS seals with key, projects/…/locations/…/keyRings/…/cryptoKeys/….
func NewKMS(key string, tokens GoogleTokens, opts ...KMSOption) *KMS {
	k := &KMS{
		key:        key,
		tokens:     tokens,
		baseURL:    "https://cloudkms.googleapis.com",
		httpClient: httpx.New(httpx.WithTimeout(10 * time.Second)),
	}
	for _, opt := range opts {
		opt(k)
	}
	return k
}

// Encrypt implements Cipher.
func (k *KMS) Encrypt(ctx context.Context, plaintext, aad []byte) ([]byte, error) {
	var out struct {
		Ciphertext string `json:"ciphertext"`
	}
	if err := k.call(ctx, "encrypt", map[string]string{
		"plaintext":                   base64.StdEncoding.EncodeToString(plaintext),
		"additionalAuthenticatedData": base64.StdEncoding.EncodeToString(aad),
	}, &out); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(out.Ciphertext)
}

// Decrypt implements Cipher.
func (k *KMS) Decrypt(ctx context.Context, ciphertext, aad []byte) ([]byte, error) {
	var out struct {
		Plaintext string `json:"plaintext"`
	}
	if err := k.call(ctx, "decrypt", map[string]string{
		"ciphertext":                  base64.StdEncoding.EncodeToString(ciphertext),
		"additionalAuthenticatedData": base64.StdEncoding.EncodeToString(aad),
	}, &out); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(out.Plaintext)
}

// call posts one request. A failure is its status alone: no response body is
// quoted, so none can carry a token back out.
func (k *KMS) call(ctx context.Context, verb string, body any, out any) error {
	token, err := k.tokens.Token(ctx)
	if err != nil {
		return fmt.Errorf("kms: token: %w", err)
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.baseURL+"/v1/"+k.key+":"+verb, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("kms: %s: %w", verb, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := k.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("kms: %s: %w", verb, httpx.RedactErr(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("kms: %s: %s", verb, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("kms: %s: decode: %w", verb, err)
	}
	return nil
}
