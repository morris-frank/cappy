// Package meilisearch writes and reads the corpus index on a Meilisearch instance
// (ENG-2017 chose it over Postgres+pgvector and Typesense), over its HTTP API
// with cappy's own client: the API is a handful of JSON calls, so an SDK
// would add a dependency and its own retrying for nothing httpx lacks.
//
// Every read takes its reader and sends the reader's filter itself
// (search.go's Readable), so no unfiltered query path exists
// (TestEveryReadCarriesTheReadersFilter). A deliberate absence: nothing here
// reads facets, counts or typo suggestions, whose answers span every
// reader's documents. The pass's own read, Vectors.Held (sync.go), takes
// each passage's locator, ordinal, hash and access and never its text.
package meilisearch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/search/adapter/vertex"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
	"github.com/morris-frank/cappy/internal/search/domain"
)

// Index is the uid of the index the corpus is written to.
const Index = "corpus"

// Embedder names the userProvided embedder the passages' Vertex vectors are
// held under, in the settings and in each document's _vectors.
const Embedder = "vertex"

// PassageLimit is the bytes one document's text holds at most: half
// domain.ChunkLimit.
const PassageLimit = 1000

// PassageShape is the version of the fields Passages derives from a
// passage's text beside it, body and speakers: a passage written at another
// is rewritten by partial update, its vector kept (Vectors.Held). Raising it
// also changes the regrant digest (cmd/cappy-corpus's regrantOnRosterChange),
// which owes every document that check.
const PassageShape = 1

// settings is the index as EnsureIndex leaves it. typoTolerance null is
// Meilisearch's default restored, whatever an earlier hand changed. Every
// read names the attributes it searches (Within.In), so their order here is
// the ranking's and adding one widens no read.
var settings = map[string]any{
	"searchableAttributes": []string{"title", "text", "locator", "body", "speakers", "participants"},
	"filterableAttributes": []string{"kind", "source", "dateNum", "public", "readers", "participants", "locator", "ordinal"},
	"sortableAttributes":   []string{"dateNum"},
	"distinctAttribute":    "locator",
	"typoTolerance":        nil,
	"pagination":           map[string]any{"maxTotalHits": ListLimit},
	"embedders": map[string]any{
		Embedder: map[string]any{"source": "userProvided", "dimensions": vertex.Dimensions},
	},
}

// Client writes one Meilisearch index with an API key.
type Client struct {
	baseURL string
	key     string
	index   string
	poll    time.Duration
	client  *http.Client
}

// Option configures a Client.
type Option func(*Client)

// WithPollInterval replaces how long WaitTask waits between reads of a task,
// which is how the tests poll in milliseconds.
func WithPollInterval(d time.Duration) Option { return func(c *Client) { c.poll = d } }

// WithHTTPClient replaces the client.
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.client = h } }

// New writes Index at baseURL, signing each request with key.
func New(baseURL, key string, opts ...Option) *Client {
	c := &Client{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		key:     key,
		index:   Index,
		poll:    250 * time.Millisecond,
		client:  httpx.New(httpx.WithTimeout(2 * time.Minute)),
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Task is a Meilisearch task as GET /tasks/{uid} answers it.
type Task struct {
	UID    int64      `json:"uid"`
	Status string     `json:"status"`
	Type   string     `json:"type"`
	Error  *TaskError `json:"error"`
}

// TaskError is why Meilisearch failed a task, or refused a request.
type TaskError struct {
	Message string `json:"message"`
	Code    string `json:"code"`
	Type    string `json:"type"`
}

func (e *TaskError) Error() string { return "meilisearch: " + e.Code + ": " + e.Message }

// EnsureIndex creates the index keyed by id where it is missing, then writes
// its settings, waiting for each task.
func (c *Client) EnsureIndex(ctx context.Context) error {
	err := c.write(ctx, http.MethodPost, "/indexes", map[string]string{"uid": c.index, "primaryKey": "id"})
	var failed *TaskError
	if err != nil && (!errors.As(err, &failed) || failed.Code != "index_already_exists") {
		return err
	}
	return c.write(ctx, http.MethodPatch, "/indexes/"+c.index+"/settings", settings)
}

// Put adds passages, replacing any of the same id whole, and waits for the
// task.
func (c *Client) Put(ctx context.Context, passages []Passage) error {
	return c.write(ctx, http.MethodPost, "/indexes/"+c.index+"/documents", passages)
}

// WaitTask reads task uid until it is done: succeeded is the task, failed its
// TaskError, canceled an error. Only ctx bounds the wait.
func (c *Client) WaitTask(ctx context.Context, uid int64) (Task, error) {
	for {
		var task Task
		if err := c.do(ctx, http.MethodGet, "/tasks/"+strconv.FormatInt(uid, 10), nil, &task); err != nil {
			return Task{}, err
		}
		switch task.Status {
		case "succeeded":
			return task, nil
		case "failed":
			if task.Error == nil {
				return task, fmt.Errorf("meilisearch: task %d failed", uid)
			}
			return task, task.Error
		case "canceled":
			return task, fmt.Errorf("meilisearch: task %d canceled", uid)
		}
		timer := time.NewTimer(c.poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Task{}, fmt.Errorf("meilisearch: waiting for task %d: %w", uid, ctx.Err())
		case <-timer.C:
		}
	}
}

// write sends one request that enqueues a task, and waits for the task.
func (c *Client) write(ctx context.Context, method, path string, body any) error {
	uid, err := c.enqueue(ctx, method, path, body)
	if err != nil {
		return err
	}
	_, err = c.WaitTask(ctx, uid)
	return err
}

// enqueue sends one request that enqueues a task, and answers its uid.
func (c *Client) enqueue(ctx context.Context, method, path string, body any) (int64, error) {
	var enqueued struct {
		TaskUID int64 `json:"taskUid"`
	}
	err := c.do(ctx, method, path, body, &enqueued)
	return enqueued.TaskUID, err
}

// do sends one request. httpx replays a GET alone, so a write is never sent
// twice. A 401 or 403 is searchapp.ErrNotGranted: the key holds no grant; no
// answer, or a 5xx, is ErrUnreachable.
func (c *Client) do(ctx context.Context, method, path string, body, answer any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("meilisearch: %w: %s %s: %w", ErrUnreachable, method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("meilisearch: read the answer to %s %s: %w", method, path, err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("meilisearch: %w (%d): %s", searchapp.ErrNotGranted, resp.StatusCode, firstLine(data))
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("meilisearch: %w: %s %s (%d): %s", ErrUnreachable, method, path, resp.StatusCode, firstLine(data))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var refused TaskError
		if json.Unmarshal(data, &refused) == nil && refused.Code != "" {
			return fmt.Errorf("meilisearch: %s %s refused (%d): %w", method, path, resp.StatusCode, &refused)
		}
		return fmt.Errorf("meilisearch: %s %s refused (%d): %s", method, path, resp.StatusCode, firstLine(data))
	}
	if err := json.Unmarshal(data, answer); err != nil {
		return fmt.Errorf("meilisearch: decode the answer to %s %s: %w", method, path, err)
	}
	return nil
}

func firstLine(data []byte) string {
	line, _, _ := strings.Cut(strings.TrimSpace(string(data)), "\n")
	return line
}

// Document is one corpus document as the index holds it, before it is cut
// into passages: Date as the corpus gives it, a day first (2026-11-05) where
// it is known, and Readers the handles serve's rule grants, which are
// lowercased here as Readable reads them.
type Document struct {
	Locator      string
	Kind         string
	Date         string
	Source       string
	Title        string
	Participants []string
	Public       bool
	Readers      []string
	Markdown     string
}

// Passage is one Meilisearch document: one passage of a corpus document,
// with the document's fields beside it for filtering. Body is Text without
// a meeting's turn labels and Speakers whom they name (domain.Turns), Text
// itself and none elsewhere; Shape is PassageShape where they were. Embedding is held under
// _vectors' Embedder, and null until a model has embedded Text; Hash is the
// document's markdown's the vector was embedded from, and Made says by which
// model (Vectors.Replace).
type Passage struct {
	ID           string            `json:"id"`
	Locator      string            `json:"locator"`
	Ordinal      int               `json:"ordinal"`
	Kind         string            `json:"kind"`
	Date         string            `json:"date,omitempty"`
	DateNum      *int              `json:"dateNum,omitempty"`
	Source       string            `json:"source"`
	Title        string            `json:"title"`
	Participants []string          `json:"participants"`
	Public       bool              `json:"public"`
	Readers      []string          `json:"readers"`
	Text         string            `json:"text"`
	Body         string            `json:"body"`
	Speakers     []string          `json:"speakers"`
	Shape        int               `json:"shape"`
	Hash         string            `json:"hash,omitempty"`
	Made         *provenance.Block `json:"made,omitempty"`
	Embedding    []float32         `json:"-"`
}

// MarshalJSON writes Embedding as _vectors.
func (p Passage) MarshalJSON() ([]byte, error) {
	type fields Passage
	return json.Marshal(struct {
		fields
		Vectors map[string][]float32 `json:"_vectors"`
	}{fields(p), map[string][]float32{Embedder: p.Embedding}})
}

// MeetingKind is the kind of a meeting note, the one document whose bold
// label lines are turns (domain.Turns).
const MeetingKind = "meeting"

// Passages cuts doc into the documents the index holds, one per chunk of at
// most PassageLimit bytes (domain.ChunksWithin), ordinal in order.
func Passages(doc Document) []Passage {
	readers := lowered(doc.Readers)
	participants := append([]string{}, doc.Participants...)
	dateNum := dateNumber(doc.Date)

	chunks := domain.ChunksWithin(doc.Markdown, PassageLimit)
	passages := make([]Passage, 0, len(chunks))
	for ordinal, text := range chunks {
		body, speakers := text, []string{}
		if doc.Kind == MeetingKind {
			var named []string
			body, named = domain.Turns(text)
			speakers = append(speakers, named...)
		}
		passages = append(passages, Passage{
			ID: PassageID(doc.Locator, ordinal), Locator: doc.Locator, Ordinal: ordinal,
			Kind: doc.Kind, Date: doc.Date, DateNum: dateNum, Source: doc.Source, Title: doc.Title,
			Participants: participants, Public: doc.Public, Readers: readers, Text: text,
			Body: body, Speakers: speakers, Shape: PassageShape,
		})
	}
	return passages
}

// lowered is readers as a filter compares them, lowercased as Readable
// reads them, and never null.
func lowered(readers []string) []string {
	out := make([]string, 0, len(readers))
	for _, reader := range readers {
		if reader = strings.ToLower(strings.TrimSpace(reader)); reader != "" {
			out = append(out, reader)
		}
	}
	return out
}

// PassageID is the id of locator's passage ordinal: the locator's SHA-256 in
// hex, since a locator holds characters a Meilisearch id may not, and the
// ordinal, so it is the same id for as long as the markdown is unchanged.
func PassageID(locator string, ordinal int) string {
	sum := sha256.Sum256([]byte(locator))
	return hex.EncodeToString(sum[:]) + "-" + strconv.Itoa(ordinal)
}

// dateNumber is date's day as YYYYMMDD, which sorts and ranges as the day
// does, or nil where date opens with no day: unknown is not zero.
func dateNumber(date string) *int {
	if len(date) < len(time.DateOnly) {
		return nil
	}
	day, err := time.Parse(time.DateOnly, date[:len(time.DateOnly)])
	if err != nil {
		return nil
	}
	n := day.Year()*10000 + int(day.Month())*100 + day.Day()
	return &n
}
