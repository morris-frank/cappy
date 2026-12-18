package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// identityURL is where the worker VM mints an ID token for its own service
// account, the one [serve] slice_reader names. No key and no impersonation:
// the worker carries no corpus credential of its own.
const identityURL = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/identity"

// SliceClient is app.SliceSource over `cappy-corpus serve`'s /slice, as the
// worker's own identity behind IAP: the listing, then every object it names,
// staged in a fresh 0700 directory under Staging.
type SliceClient struct {
	base, audience, staging, metadata string
	httpClient                        *http.Client
}

// SliceOption configures a SliceClient.
type SliceOption func(*SliceClient)

// WithHTTPClient replaces the client both serve and the metadata server are
// reached through.
func WithHTTPClient(c *http.Client) SliceOption {
	return func(s *SliceClient) { s.httpClient = c }
}

// NewSliceClient fetches from base, serve's origin, with an ID token for
// audience, the corpus route's IAP audience, into staging.
func NewSliceClient(base, audience, staging string, opts ...SliceOption) *SliceClient {
	s := &SliceClient{
		base: strings.TrimSuffix(base, "/"), audience: audience, staging: staging, metadata: identityURL,
		httpClient: httpx.New(),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// StageSlice implements app.SliceSource. Any refusal, by the metadata server,
// IAP or serve, or any object not read whole, stages nothing.
func (s *SliceClient) StageSlice(ctx context.Context, owner string) (app.StagedSlice, error) {
	token, err := s.token(ctx)
	if err != nil {
		return app.StagedSlice{}, err
	}
	listing, err := s.get(ctx, token, url.Values{"owner": {owner}})
	if err != nil {
		return app.StagedSlice{}, err
	}
	var held struct {
		Captures []struct {
			Key string `json:"key"`
		} `json:"captures"`
		Documents []struct {
			Hash string `json:"hash"`
		} `json:"documents"`
	}
	err = json.NewDecoder(listing).Decode(&held)
	_ = listing.Close()
	if err != nil {
		return app.StagedSlice{}, fmt.Errorf("serve's slice listing: %w", err)
	}
	if err := os.MkdirAll(s.staging, 0o700); err != nil {
		return app.StagedSlice{}, fmt.Errorf("stage the slice: %w", err)
	}
	dir, err := os.MkdirTemp(s.staging, "slice-")
	if err != nil {
		return app.StagedSlice{}, fmt.Errorf("stage the slice: %w", err)
	}
	keys := make([]string, 0, len(held.Documents)+len(held.Captures))
	for _, d := range held.Documents {
		keys = append(keys, d.Hash)
	}
	for _, c := range held.Captures {
		keys = append(keys, c.Key)
	}
	files := make([]domain.SliceFile, 0, len(keys))
	for _, key := range keys {
		size, err := s.stage(ctx, token, owner, key, dir)
		if err != nil {
			_ = os.RemoveAll(dir)
			return app.StagedSlice{}, err
		}
		files = append(files, domain.SliceFile{Key: key, Size: size})
	}
	return app.StagedSlice{
		Files:  files,
		Bytes:  &stagedReader{dir: dir, files: files},
		Remove: func() { _ = os.RemoveAll(dir) },
	}, nil
}

func (s *SliceClient) stage(ctx context.Context, token, owner, key, dir string) (int64, error) {
	path, err := slicePath(dir, key)
	if err != nil {
		return 0, err
	}
	body, err := s.get(ctx, token, url.Values{"owner": {owner}, "key": {key}})
	if err != nil {
		return 0, err
	}
	defer func() { _ = body.Close() }()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return 0, fmt.Errorf("stage %s: %w", key, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, fmt.Errorf("stage %s: %w", key, err)
	}
	size, err := io.Copy(f, body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, fmt.Errorf("stage %s: %w", key, err)
	}
	return size, nil
}

// get is one GET of serve's /slice, its body when it answered 200 and the
// words it refused in otherwise.
func (s *SliceClient) get(ctx context.Context, token string, query url.Values) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"/slice?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("serve was not reached: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		words, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("serve refused (%d): %s", resp.StatusCode, strings.TrimSpace(string(words)))
	}
	return resp.Body, nil
}

func (s *SliceClient) token(ctx context.Context) (string, error) {
	if s.audience == "" {
		return "", errors.New("no IAP audience names the corpus route")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	q := url.Values{"audience": {s.audience}, "format": {"full"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.metadata+"?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("the metadata server was not reached: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	token := strings.TrimSpace(string(body))
	switch {
	case err != nil:
		return "", fmt.Errorf("the metadata server's answer: %w", err)
	case resp.StatusCode != http.StatusOK || token == "":
		return "", fmt.Errorf("the metadata server minted no ID token (%d)", resp.StatusCode)
	}
	return token, nil
}

// stagedReader is the staged files' bytes back to back, each opened only as
// the stream reaches it.
type stagedReader struct {
	dir   string
	files []domain.SliceFile
	open  *os.File
}

func (r *stagedReader) Read(p []byte) (int, error) {
	for {
		if r.open == nil {
			if len(r.files) == 0 {
				return 0, io.EOF
			}
			f, err := os.Open(filepath.Join(r.dir, filepath.FromSlash(r.files[0].Key)))
			if err != nil {
				return 0, err
			}
			r.open, r.files = f, r.files[1:]
		}
		n, err := r.open.Read(p)
		if errors.Is(err, io.EOF) {
			_ = r.open.Close()
			r.open = nil
			err = nil
		}
		if n > 0 || err != nil {
			return n, err
		}
	}
}

// ReceiveSlice is where `cappy-worker agent launch` writes the slice the worker
// handed on after its handoff line: home/slice/<branch>, 0700 under the
// owner's own 0700 home, each file exactly its Size read off r, so what
// follows is still the agent's own input. Anything not written whole removes
// the directory. An existing one is refused, as OwnerWorktree refuses.
func ReceiveSlice(home, branch string, files []domain.SliceFile, r io.Reader) (dir string, err error) {
	root := filepath.Join(home, "slice")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("agentrun: %w", err)
	}
	dir = filepath.Join(root, branch)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("agentrun: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	for _, file := range files {
		path, err := slicePath(dir, file.Key)
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", fmt.Errorf("agentrun: %w", err)
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return "", fmt.Errorf("agentrun: %w", err)
		}
		_, err = io.CopyN(f, r, file.Size)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return "", fmt.Errorf("agentrun: slice %s: %w", file.Key, err)
		}
	}
	return dir, nil
}

// slicePath is key's file under dir, refused where it would leave it.
func slicePath(dir, key string) (string, error) {
	local := filepath.FromSlash(key)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("agentrun: %q is no path inside a slice", key)
	}
	return filepath.Join(dir, local), nil
}
