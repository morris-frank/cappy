// Package vertex embeds passages with a Vertex AI text-embedding model in
// europe-west3, as the hosted job's own identity: no key of cappy's, and no
// passage leaves Google Cloud, where the custody it was cut from already is.
package vertex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
)

// Region is where the model is called, Frankfurt, beside the bucket.
const Region = "europe-west3"

// Model is multilingual because the corpus is German and English, and its
// 768 dimensions are what Dimensions declares to the store.
const Model = "text-multilingual-embedding-002"

// Dimensions is the length of every vector Model returns.
const Dimensions = 768

// batch is how many passages one request carries: at ChunkLimit's ~2,000
// characters each, well inside the model's 20,000 input tokens a request.
const batch = 16

// Tokens is the caller's access token, the runtime service account's when
// hosted.
type Tokens interface {
	Token(ctx context.Context) (string, error)
}

// Embedder is searchapp's Embedder over Vertex AI's predict endpoint.
type Embedder struct {
	baseURL string
	project string
	tokens  Tokens
	client  *http.Client
}

// Option configures an Embedder.
type Option func(*Embedder)

// WithBaseURL replaces the regional endpoint, which is how the tests reach a
// fixture.
func WithBaseURL(raw string) Option {
	return func(e *Embedder) { e.baseURL = strings.TrimSuffix(raw, "/") }
}

// New embeds in project's Vertex AI.
func New(project string, tokens Tokens, opts ...Option) *Embedder {
	e := &Embedder{
		baseURL: "https://" + Region + "-aiplatform.googleapis.com",
		project: project,
		tokens:  tokens,
		client:  httpx.New(httpx.WithTimeout(2 * time.Minute)),
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

func (e *Embedder) endpoint() string {
	return e.baseURL + "/v1/projects/" + e.project + "/locations/" + Region + "/publishers/google/models/" + Model + ":predict"
}

func (e *Embedder) Provenance() provenance.Block {
	return provenance.Block{Claim: provenance.Inferred, Model: Model}
}

type instance struct {
	Content  string `json:"content"`
	TaskType string `json:"task_type"`
}

type prediction struct {
	Embeddings struct {
		Values []float32 `json:"values"`
	} `json:"embeddings"`
}

// Embed asks for passages' vectors batch by batch, as retrieval documents.
// A 401 or 403 is searchapp.ErrNotGranted: this identity holds no grant.
func (e *Embedder) Embed(ctx context.Context, passages []string) ([][]float32, error) {
	var out [][]float32
	for start := 0; start < len(passages); start += batch {
		vectors, err := e.predict(ctx, passages[start:min(start+batch, len(passages))], "RETRIEVAL_DOCUMENT")
		if err != nil {
			return nil, err
		}
		out = append(out, vectors...)
	}
	return out, nil
}

// EmbedQuery asks for one query's vector, as a retrieval query: the model
// embeds a question and the passages answering it differently, and a search
// compares the two.
func (e *Embedder) EmbedQuery(ctx context.Context, query string) ([]float32, error) {
	vectors, err := e.predict(ctx, []string{query}, "RETRIEVAL_QUERY")
	if err != nil {
		return nil, err
	}
	return vectors[0], nil
}

func (e *Embedder) predict(ctx context.Context, passages []string, task string) ([][]float32, error) {
	token, err := e.tokens.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("vertex: %w: %w", searchapp.ErrNotGranted, err)
	}
	request := struct {
		Instances []instance `json:"instances"`
	}{}
	for _, passage := range passages {
		request.Instances = append(request.Instances, instance{Content: passage, TaskType: task})
	}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("vertex: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("vertex: read the answer: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("vertex: %w (%d): %s", searchapp.ErrNotGranted, resp.StatusCode, firstLine(data))
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, fmt.Errorf("vertex: %w (%d): %s", searchapp.ErrThrottled, resp.StatusCode, firstLine(data))
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("vertex: refused (%d): %s", resp.StatusCode, firstLine(data))
	}
	var answer struct {
		Predictions []prediction `json:"predictions"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return nil, fmt.Errorf("vertex: decode the answer: %w", err)
	}
	if len(answer.Predictions) != len(passages) {
		return nil, fmt.Errorf("vertex: %d embeddings for %d passages", len(answer.Predictions), len(passages))
	}
	vectors := make([][]float32, len(passages))
	for i, p := range answer.Predictions {
		if len(p.Embeddings.Values) != Dimensions {
			return nil, fmt.Errorf("vertex: an embedding of %d dimensions, want %d", len(p.Embeddings.Values), Dimensions)
		}
		vectors[i] = p.Embeddings.Values
	}
	return vectors, nil
}

func firstLine(data []byte) string {
	line, _, _ := strings.Cut(strings.TrimSpace(string(data)), "\n")
	return line
}
