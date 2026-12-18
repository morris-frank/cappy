// Package gcs implements objectstore.Store against Google Cloud Storage's JSON
// API.
//
// Four endpoints, spoken directly over internal/platform/httpx rather than
// through cloud.google.com/go/storage. That client and the emulator that comes
// with it cost 228 modules — grpc, protobuf, the generated API surface — in a
// repository whose whole dependency set is smaller, to wrap two requests and a
// conditional header. The same trade was already made for Microsoft Graph,
// which is a much larger API.
//
// What that costs is real and worth naming: the tests here run against a
// hand-written bucket, so they prove this package's behaviour and not Google's.
// The preconditions it relies on — ifGenerationMatch=0 to create,
// ifGenerationMatch=N to replace, 412 when either fails — are documented and
// stable, but a first run against a real bucket is still owed before anything
// depends on this in production.
package gcs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// defaultBaseURL is the JSON API's origin. Both the metadata and the upload
// paths hang off it.
const defaultBaseURL = "https://storage.googleapis.com"

// createPrecondition is ifGenerationMatch for a create: generation zero is how
// GCS spells "there is nothing here", so it fails for exactly one reason, and
// that single meaning is what lets a 412 under it be answered with ErrExists
// wherever the refusal arrives.
const createPrecondition = "0"

// maxErrorBody bounds how much of a failure response is quoted back. An error
// page is not a payload.
const maxErrorBody = 8 << 10

// TokenSource yields an OAuth2 access token for the storage scope. It is an
// interface so the fixture bucket can run without one and so a deployment can
// supply whatever its runtime offers.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// Store is one bucket, optionally under a key prefix.
type Store struct {
	bucket     string
	prefix     string
	baseURL    string
	httpClient *http.Client
	tokens     TokenSource
	signer     Signer
}

// readerOnly hides an io.Closer from net/http. Replace does not need it: those
// bytes are this package's own, and a *strings.Reader handed over whole is how
// the request gets a Content-Length.
type readerOnly struct{ io.Reader }

// Option configures a Store.
type Option func(*Store)

// WithBaseURL points the store at something other than Google, which is how the
// tests reach a fixture bucket.
func WithBaseURL(raw string) Option {
	return func(s *Store) { s.baseURL = strings.TrimSuffix(raw, "/") }
}

// WithPrefix puts every key under a common prefix, so one bucket can hold more
// than one cappy. The prefix is applied on the way out and stripped from
// nothing on the way back: callers only ever see the keys they asked for.
func WithPrefix(prefix string) Option {
	return func(s *Store) { s.prefix = prefix }
}

// WithTokenSource supplies the credentials. Without one the store sends no
// Authorization header at all, which only a fixture or an open emulator
// accepts.
func WithTokenSource(t TokenSource) Option {
	return func(s *Store) { s.tokens = t }
}

// New returns a store over bucket.
func New(bucket string, opts ...Option) *Store {
	s := &Store{
		bucket:  bucket,
		baseURL: defaultBaseURL,
		// Uploads are conditional writes and are never retried; only the GET
		// httpx already limits retries to is safe to repeat.
		httpClient: httpx.New(httpx.WithTimeout(10 * time.Minute)),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// HTTPClient exposes the client for the convention test that asserts no adapter
// holds http.DefaultClient.
func (s *Store) HTTPClient() *http.Client { return s.httpClient }

// List implements objectstore.Store, paging the bucket's object listing.
func (s *Store) List(ctx context.Context, prefix string) ([]string, error) {
	var keys []string
	err := s.listing(ctx, prefix, "items(name),nextPageToken", func(key string, _ objectstore.Digest) {
		keys = append(keys, key)
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(keys)
	return keys, nil
}

// Digests implements objectstore.Store from the same listing, which carries
// each object's md5Hash at no extra request.
func (s *Store) Digests(ctx context.Context, prefix string) (map[string]objectstore.Digest, error) {
	digests := map[string]objectstore.Digest{}
	err := s.listing(ctx, prefix, "items(name,md5Hash),nextPageToken", func(key string, digest objectstore.Digest) {
		digests[key] = digest
	})
	if err != nil {
		return nil, err
	}
	return digests, nil
}

// listing pages the bucket's object listing under prefix, handing each key
// back in the caller's own key space.
func (s *Store) listing(ctx context.Context, prefix, fields string, each func(string, objectstore.Digest)) error {
	pageToken := ""
	for {
		query := url.Values{
			"prefix":     {s.prefix + prefix},
			"fields":     {fields},
			"maxResults": {"1000"},
		}
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		address := fmt.Sprintf("%s/storage/v1/b/%s/o?%s", s.baseURL, url.PathEscape(s.bucket), query.Encode())

		page, err := s.listPage(ctx, address)
		if err != nil {
			return err
		}
		for _, item := range page.Items {
			// The caller asked in its own key space and must be answered in it.
			each(strings.TrimPrefix(item.Name, s.prefix), objectstore.Digest(item.MD5Hash))
		}
		if page.NextPageToken == "" {
			return nil
		}
		pageToken = page.NextPageToken
	}
}

type listPage struct {
	Items []struct {
		Name    string `json:"name"`
		MD5Hash string `json:"md5Hash"`
	} `json:"items"`
	NextPageToken string `json:"nextPageToken"`
}

func (s *Store) listPage(ctx context.Context, address string) (listPage, error) {
	resp, err := s.do(ctx, http.MethodGet, address, nil)
	if err != nil {
		return listPage{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return listPage{}, s.errorFrom(resp, "list")
	}

	var page listPage
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		return listPage{}, fmt.Errorf("gcs: decode listing: %w", err)
	}
	return page, nil
}

// Location implements objectstore.Store. Records carry this rather than a
// container-local path, which would name a directory inside a process that no
// longer exists by the time anybody reads it.
func (s *Store) Location(key string) string {
	return "gs://" + s.bucket + "/" + s.prefix + key
}

// Get implements objectstore.Store.
func (s *Store) Get(ctx context.Context, key string) (objectstore.Object, error) {
	address := fmt.Sprintf("%s/storage/v1/b/%s/o/%s?alt=media",
		s.baseURL, url.PathEscape(s.bucket), escapeObject(s.prefix+key))

	resp, err := s.do(ctx, http.MethodGet, address, nil)
	if err != nil {
		return objectstore.Object{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return objectstore.Object{}, fmt.Errorf("%q: %w", key, objectstore.ErrNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return objectstore.Object{}, s.errorFrom(resp, "read "+key)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return objectstore.Object{}, fmt.Errorf("gcs: read %q: %w", key, err)
	}

	generation := resp.Header.Get("x-goog-generation")
	if generation == "" {
		// Without it the object cannot be replaced, and a caller that read one
		// in order to compare-and-swap would silently lose the race it was
		// trying to detect.
		return objectstore.Object{}, fmt.Errorf("gcs: %q came back without a generation", key)
	}
	return objectstore.Object{Data: data, Generation: objectstore.Generation(generation)}, nil
}

// Open implements objectstore.Opener: the object's metadata now, and its
// bytes only as they are read, each run of reads one ranged GET pinned to the
// generation opened, so a seek costs nothing and a range fetches only itself.
func (s *Store) Open(ctx context.Context, key string) (objectstore.Blob, error) {
	address := fmt.Sprintf("%s/storage/v1/b/%s/o/%s?fields=size,generation,updated",
		s.baseURL, url.PathEscape(s.bucket), escapeObject(s.prefix+key))
	resp, err := s.do(ctx, http.MethodGet, address, nil)
	if err != nil {
		return objectstore.Blob{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return objectstore.Blob{}, fmt.Errorf("%q: %w", key, objectstore.ErrNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return objectstore.Blob{}, s.errorFrom(resp, "open "+key)
	}
	var meta struct {
		Size       int64     `json:"size,string"`
		Generation string    `json:"generation"`
		Updated    time.Time `json:"updated"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return objectstore.Blob{}, fmt.Errorf("gcs: decode %q's metadata: %w", key, err)
	}
	stream := &rangeReader{ctx: ctx, store: s, key: key, generation: meta.Generation, size: meta.Size}
	return objectstore.Blob{ReadSeekCloser: stream, Size: meta.Size, Generation: objectstore.Generation(meta.Generation), Modified: meta.Updated}, nil
}

// rangeReader is Open's stream: body is the GET from at onwards, nil until
// the first read after a seek moved at elsewhere.
type rangeReader struct {
	ctx        context.Context
	store      *Store
	key        string
	generation string
	size, at   int64
	body       io.ReadCloser
}

func (r *rangeReader) Read(p []byte) (int, error) {
	if r.at >= r.size {
		return 0, io.EOF
	}
	if r.body == nil {
		query := url.Values{"alt": {"media"}, "generation": {r.generation}}
		address := fmt.Sprintf("%s/storage/v1/b/%s/o/%s?%s",
			r.store.baseURL, url.PathEscape(r.store.bucket), escapeObject(r.store.prefix+r.key), query.Encode())
		resp, err := r.store.doWith(r.ctx, http.MethodGet, address, nil, http.Header{"Range": {"bytes=" + strconv.FormatInt(r.at, 10) + "-"}})
		if err != nil {
			return 0, err
		}
		if resp.StatusCode != http.StatusPartialContent && (resp.StatusCode != http.StatusOK || r.at != 0) {
			defer func() { _ = resp.Body.Close() }()
			return 0, r.store.errorFrom(resp, "read "+r.key)
		}
		r.body = resp.Body
	}
	n, err := r.body.Read(p)
	r.at += int64(n)
	return n, err
}

func (r *rangeReader) Seek(offset int64, whence int) (int64, error) {
	at := offset
	switch whence {
	case io.SeekCurrent:
		at += r.at
	case io.SeekEnd:
		at += r.size
	}
	if at < 0 {
		return 0, fmt.Errorf("gcs: seek %q to %d", r.key, at)
	}
	if at != r.at {
		_ = r.Close()
		r.at = at
	}
	return at, nil
}

func (r *rangeReader) Close() error {
	if r.body == nil {
		return nil
	}
	err := r.body.Close()
	r.body = nil
	return err
}

// Create implements objectstore.Store.
func (s *Store) Create(ctx context.Context, key string, body io.Reader) error {
	if body != nil {
		// The caller owns the body, and net/http closes a request body it can
		// close. A caller whose body is an *os.File — which is every artifact
		// cappy captures — needs to send those same bytes again when a create is
		// refused, so the transport gets something with no Close on it.
		body = readerOnly{body}

		// Read one chunk to find out which kind of upload this is. A transcript
		// is a few tens of kilobytes and costs one request; a recording is
		// hundreds of megabytes and is worth a session, because a single PUT
		// that fails at 800 MB has bought nothing. The read happens either way,
		// so the check is free.
		first, readErr := readChunk(body)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		if !errors.Is(readErr, io.EOF) {
			resp, err := s.uploadResumable(ctx, key, createPrecondition, first, body)
			if err != nil {
				return err
			}
			if resp != nil {
				_ = resp.Body.Close()
			}
			return nil
		}
		body = bytes.NewReader(first)
	}

	resp, err := s.upload(ctx, key, body, createPrecondition)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		return nil
	case http.StatusPreconditionFailed:
		// ifGenerationMatch=0 fails for exactly one reason.
		return fmt.Errorf("%q: %w", key, objectstore.ErrExists)
	default:
		return s.errorFrom(resp, "create "+key)
	}
}

// Replace implements objectstore.Store.
func (s *Store) Replace(ctx context.Context, key string, data []byte, generation objectstore.Generation) error {
	resp, err := s.upload(ctx, key, strings.NewReader(string(data)), string(generation))
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		return nil
	case http.StatusPreconditionFailed:
		return s.classifyStale(ctx, key, generation)
	default:
		return s.errorFrom(resp, "replace "+key)
	}
}

// Remove implements objectstore.Remover.
func (s *Store) Remove(ctx context.Context, key string) error {
	address := fmt.Sprintf("%s/storage/v1/b/%s/o/%s",
		s.baseURL, url.PathEscape(s.bucket), escapeObject(s.prefix+key))

	resp, err := s.do(ctx, http.MethodDelete, address, nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent:
		return nil
	case http.StatusNotFound:
		return fmt.Errorf("%q: %w", key, objectstore.ErrNotFound)
	default:
		return s.errorFrom(resp, "remove "+key)
	}
}

// classifyStale turns one 412 into the two answers the contract distinguishes.
//
// GCS treats a missing object as generation zero, so ifGenerationMatch=N fails
// the same way whether somebody else wrote the object or nobody ever did. The
// only way to tell is to look, which costs a round trip on a path that is
// already an unhappy one. The look is racy — the object can appear between the
// failure and the check — and in that case the caller is told it went stale,
// which is true and is what it would have been told anyway.
func (s *Store) classifyStale(ctx context.Context, key string, generation objectstore.Generation) error {
	_, err := s.Get(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return fmt.Errorf("%q: %w", key, objectstore.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("gcs: classify failed replace of %q: %w", key, err)
	}
	return fmt.Errorf("%q is not at %s: %w", key, generation, objectstore.ErrStale)
}

// upload performs a media upload with the given precondition.
func (s *Store) upload(ctx context.Context, key string, body io.Reader, ifGenerationMatch string) (*http.Response, error) {
	query := url.Values{
		"uploadType":        {"media"},
		"name":              {s.prefix + key},
		"ifGenerationMatch": {ifGenerationMatch},
	}
	address := fmt.Sprintf("%s/upload/storage/v1/b/%s/o?%s",
		s.baseURL, url.PathEscape(s.bucket), query.Encode())

	return s.do(ctx, http.MethodPost, address, body)
}

func (s *Store) do(ctx context.Context, method, address string, body io.Reader) (*http.Response, error) {
	return s.doWith(ctx, method, address, body, nil)
}

// doWith is do with header set on the request first.
func (s *Store) doWith(ctx context.Context, method, address string, body io.Reader, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, fmt.Errorf("gcs: build request: %w", err)
	}
	for name, values := range header {
		req.Header[name] = values
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}

	if s.tokens != nil {
		token, err := s.tokens.Token(ctx)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gcs: %s %s: %w", method, redact(address), err)
	}
	return resp, nil
}

// errorFrom quotes the bucket's own answer, which carries the reason a write was
// refused far better than a status code does.
func (s *Store) errorFrom(resp *http.Response, what string) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))

	var decoded struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &decoded); err == nil && decoded.Error.Message != "" {
		return fmt.Errorf("gcs: %s: %s (%d)", what, decoded.Error.Message, resp.StatusCode)
	}
	return fmt.Errorf("gcs: %s: %s", what, strconv.Quote(string(body)))
}

// escapeObject encodes an object name as one path segment. cappy's keys contain
// slashes and the API takes the whole name as a single segment, so they have to
// arrive percent-encoded or they address a different object than the one that
// was written. url.PathEscape does escape a slash — it is EscapedPath that does
// not — so nothing further is needed here.
func escapeObject(name string) string {
	return url.PathEscape(name)
}

// redact drops a URL's query before it reaches an error message. Nothing
// sensitive rides there today, but object names do, and an error is the one
// string that reliably ends up in a log.
func redact(address string) string {
	if cut := strings.IndexByte(address, '?'); cut >= 0 {
		return address[:cut]
	}
	return address
}
