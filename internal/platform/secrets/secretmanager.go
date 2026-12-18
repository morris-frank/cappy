package secrets

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// The hosted worker's keys are Secret Manager's, read by the VM's own
// identity, so the VM holds no key file. FillEnv puts them where Resolve and
// every other reader already look, the environment, and changes nothing about
// who reads them: a key it could not fetch is a key that is absent, exit 4 as
// before. A key the environment sets wins, so a workstation, or an operator
// overriding one on the VM, is never second-guessed.

// MetadataURL is the GCE metadata server's root, by address rather than
// metadata.google.internal: off GCE that name is a DNS lookup that can take
// longer to fail than the probe is willing to wait.
const MetadataURL = "http://169.254.169.254"

// Value is a credential's bytes, formatted only as REDACTED.
type Value string

func (Value) String() string               { return "REDACTED" }
func (Value) GoString() string             { return "secrets.Value(REDACTED)" }
func (Value) LogValue() slog.Value         { return slog.StringValue("REDACTED") }
func (v Value) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, v.String()) }

// Store reads the latest version of one secret by id, an error matching
// ErrNotFound for one that does not exist. SecretManager also writes, through
// Put and Delete, which a writer's own port names: a reader is never handed
// them.
type Store interface {
	Access(ctx context.Context, id string) (Value, error)
}

// FillEnv sets each variable named in keys, environment variable to secret id,
// that the environment leaves unset or empty. A secret it cannot read leaves
// its variable unset and is joined into the returned error, which names
// variables and never values.
func FillEnv(ctx context.Context, store Store, keys map[string]string) error {
	names := make([]string, 0, len(keys))
	for name := range keys {
		names = append(names, name)
	}
	sort.Strings(names)
	var errs []error
	for _, name := range names {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			continue
		}
		value, err := store.Access(ctx, keys[name])
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		if err := os.Setenv(name, string(value)); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// OnGCE reports whether metadata answers as a GCE metadata server does. Off
// GCE nothing answers, or something without Google's flavour header does.
func OnGCE(ctx context.Context, metadata string) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(metadata, "/")+"/computeMetadata/v1/", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := httpx.New(httpx.WithRetry(1, 0)).Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.Header.Get("Metadata-Flavor") == "Google"
}

// TokenSource is an OAuth access token for the Secret Manager API: on the VM,
// the metadata server's.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// SecretManager is a Store over Secret Manager's REST API.
type SecretManager struct {
	project    string
	tokens     TokenSource
	baseURL    string
	httpClient *http.Client
}

// SecretManagerOption configures a SecretManager.
type SecretManagerOption func(*SecretManager)

// NewSecretManager reads project's secrets with tokens' access token.
func NewSecretManager(project string, tokens TokenSource, opts ...SecretManagerOption) *SecretManager {
	s := &SecretManager{
		project:    project,
		tokens:     tokens,
		baseURL:    "https://secretmanager.googleapis.com",
		httpClient: httpx.New(httpx.WithTimeout(10 * time.Second)),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Access reads id's latest version.
func (s *SecretManager) Access(ctx context.Context, id string) (Value, error) {
	token, err := s.tokens.Token(ctx)
	if err != nil {
		return "", fmt.Errorf("secret manager: token: %w", err)
	}
	endpoint := fmt.Sprintf("%s/v1/projects/%s/secrets/%s/versions/latest:access",
		s.baseURL, url.PathEscape(s.project), url.PathEscape(id))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("secret manager: %s: %w", id, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("secret manager: %s: %w", id, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return "", fmt.Errorf("%w: secret manager has no %s in %s", ErrNotFound, id, s.project)
	case resp.StatusCode != http.StatusOK:
		return "", fmt.Errorf("secret manager: %s: %s", id, resp.Status)
	}
	var body struct {
		Payload struct {
			Data string `json:"data"`
		} `json:"payload"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("secret manager: %s: decode: %w", id, err)
	}
	data, err := base64.StdEncoding.DecodeString(body.Payload.Data)
	if err != nil {
		return "", fmt.Errorf("secret manager: %s: payload: %w", id, err)
	}
	return Value(strings.TrimSpace(string(data))), nil
}

// Created is when id's latest version was added, read from its metadata and
// never its payload.
func (s *SecretManager) Created(ctx context.Context, id string) (time.Time, error) {
	token, err := s.tokens.Token(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("secret manager: token: %w", err)
	}
	endpoint := fmt.Sprintf("%s/v1/projects/%s/secrets/%s/versions/latest",
		s.baseURL, url.PathEscape(s.project), url.PathEscape(id))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return time.Time{}, fmt.Errorf("secret manager: %s: %w", id, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return time.Time{}, fmt.Errorf("secret manager: %s: %w", id, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return time.Time{}, fmt.Errorf("%w: secret manager has no %s in %s", ErrNotFound, id, s.project)
	case resp.StatusCode != http.StatusOK:
		return time.Time{}, fmt.Errorf("secret manager: %s: %s", id, resp.Status)
	}
	var body struct {
		CreateTime time.Time `json:"createTime"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return time.Time{}, fmt.Errorf("secret manager: %s: decode: %w", id, err)
	}
	return body.CreateTime, nil
}

// List is every secret id in the project starting with prefix, read from
// metadata and never a payload, every page followed.
func (s *SecretManager) List(ctx context.Context, prefix string) ([]string, error) {
	token, err := s.tokens.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("secret manager: token: %w", err)
	}
	var ids []string
	for page := ""; ; {
		q := url.Values{"filter": {"name:" + prefix}, "pageSize": {"250"}}
		if page != "" {
			q.Set("pageToken", page)
		}
		endpoint := fmt.Sprintf("%s/v1/projects/%s/secrets?%s", s.baseURL, url.PathEscape(s.project), q.Encode())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, fmt.Errorf("secret manager: list: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("secret manager: list: %w", err)
		}
		var body struct {
			Secrets []struct {
				Name string `json:"name"`
			} `json:"secrets"`
			NextPageToken string `json:"nextPageToken"`
		}
		err = nil
		if resp.StatusCode != http.StatusOK {
			err = fmt.Errorf("secret manager: list: %s", resp.Status)
		} else if derr := json.NewDecoder(resp.Body).Decode(&body); derr != nil {
			err = fmt.Errorf("secret manager: list: decode: %w", derr)
		}
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		for _, secret := range body.Secrets {
			// The filter is a match anywhere in the name; the prefix is ours.
			if id := path.Base(secret.Name); strings.HasPrefix(id, prefix) {
				ids = append(ids, id)
			}
		}
		if page = body.NextPageToken; page == "" {
			return ids, nil
		}
	}
}

// Put makes value id's latest version, creating id first where it is absent.
// Neither request is retried: httpx replays a GET alone, and a write sent
// twice is two versions.
func (s *SecretManager) Put(ctx context.Context, id string, value Value) error {
	create := fmt.Sprintf("%s/v1/projects/%s/secrets?secretId=%s",
		s.baseURL, url.PathEscape(s.project), url.QueryEscape(id))
	status, err := s.write(ctx, http.MethodPost, create, map[string]any{
		"replication": map[string]any{"automatic": map[string]any{}},
	})
	switch {
	case err != nil:
		return fmt.Errorf("secret manager: create %s: %w", id, err)
	case status != http.StatusOK && status != http.StatusConflict:
		return fmt.Errorf("secret manager: create %s: %d", id, status)
	}
	add := fmt.Sprintf("%s/v1/projects/%s/secrets/%s:addVersion",
		s.baseURL, url.PathEscape(s.project), url.PathEscape(id))
	status, err = s.write(ctx, http.MethodPost, add, map[string]any{
		"payload": map[string]string{"data": base64.StdEncoding.EncodeToString([]byte(value))},
	})
	switch {
	case err != nil:
		return fmt.Errorf("secret manager: add a version to %s: %w", id, err)
	case status != http.StatusOK:
		return fmt.Errorf("secret manager: add a version to %s: %d", id, status)
	}
	return nil
}

// Delete deletes id and so destroys every version of it; one already absent
// is deleted.
func (s *SecretManager) Delete(ctx context.Context, id string) error {
	endpoint := fmt.Sprintf("%s/v1/projects/%s/secrets/%s",
		s.baseURL, url.PathEscape(s.project), url.PathEscape(id))
	status, err := s.write(ctx, http.MethodDelete, endpoint, nil)
	switch {
	case err != nil:
		return fmt.Errorf("secret manager: delete %s: %w", id, err)
	case status != http.StatusOK && status != http.StatusNotFound:
		return fmt.Errorf("secret manager: delete %s: %d", id, status)
	}
	return nil
}

// write sends body, if any, as JSON and returns the status alone: no response
// body is read into an error, so none can carry a value back out.
func (s *SecretManager) write(ctx context.Context, method, endpoint string, body any) (int, error) {
	token, err := s.tokens.Token(ctx)
	if err != nil {
		return 0, fmt.Errorf("token: %w", err)
	}
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, payload)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}
