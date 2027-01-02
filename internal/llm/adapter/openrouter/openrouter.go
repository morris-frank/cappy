// Package openrouter implements internal/llm/app.Completer against
// OpenRouter's OpenAI-compatible chat-completions endpoint, and
// internal/llm/app.Decider against its decisions endpoint.
//
// OpenRouter rather than a vendor directly, and that is the decision this
// package records: it speaks one wire format for every model behind it, so
// choosing a different model later is a string rather than a second adapter.
// The default is model below; WithModel is a pass that needs another.
//
// Both endpoints — the OpenAI-compatible chat endpoint with a default
// model, and the alpha decisions endpoint with another — are hand-written on
// httpx with no SDK, and never retried.
package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/morris-frank/cappy/internal/platform/httpx"
)

const (
	defaultEndpoint = "https://openrouter.ai/api/v1/chat/completions"

	// defaultDecisionsEndpoint is alpha on OpenRouter's side, and the wire
	// shape Decide speaks was measured against it on 2026-09-25 rather than
	// taken from a client library: no go-sdk is a dependency for one POST.
	defaultDecisionsEndpoint = "https://openrouter.ai/api/alpha/decisions"

	// model is the default, and it is small on purpose: the work is
	// rewriting a few hundred words into a shorter shape, which is the
	// cheapest thing a model does. A pass that judges rather than reshapes
	// (a grant grade) names a larger one through WithModel.
	model = "anthropic/claude-haiku-4.5"

	// decisionModel answers a choice question with one of the offered keys
	// and a confidence, rather than text a caller parses a word out of.
	decisionModel = "typesafe/jev-1.14"

	// decisionQuestion and decisionState are the keys Decide asks its one
	// question and hands its words under; the endpoint takes a map of each.
	decisionQuestion = "answer"
	decisionState    = "words"

	// snippetLen bounds how much of a raw response an error quotes, so a
	// failure is diagnosable without dumping a whole response into a terminal.
	snippetLen = 500
)

// Client completes chat prompts by calling OpenRouter over HTTP.
type Client struct {
	apiKey            string
	model             string
	endpoint          string
	decisionsEndpoint string
	httpClient        *http.Client
}

// Option customizes a Client, in the shape the other vendor adapters here use.
type Option func(*Client)

// WithBaseURL redirects the endpoint. Tests use it to point at an
// httptest.Server; production callers never do.
func WithBaseURL(endpoint string) Option {
	return func(c *Client) { c.endpoint = endpoint }
}

// WithDecisionsURL redirects the decisions endpoint, as WithBaseURL does the
// chat one.
func WithDecisionsURL(endpoint string) Option {
	return func(c *Client) { c.decisionsEndpoint = endpoint }
}

// WithModel asks m instead of the default model.
func WithModel(m string) Option {
	return func(c *Client) { c.model = m }
}

// WithHTTPClient replaces the client the adapter calls with.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) { c.httpClient = client }
}

// New builds a Client authenticated with apiKey. Where apiKey came from is the
// caller's concern — see internal/platform/secrets — this adapter only ever
// sees the resolved value.
//
// The default client carries the platform's outbound policy, which includes the
// one thing that matters for a paid endpoint: httpx never replays a POST, so a
// completion that timed out is not silently bought twice.
func New(apiKey string, opts ...Option) *Client {
	c := &Client{apiKey: apiKey, model: model, endpoint: defaultEndpoint, decisionsEndpoint: defaultDecisionsEndpoint, httpClient: httpx.New()}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Model is the model Complete asks, for a caller that keeps an answer and
// must say which model wrote it.
func (c *Client) Model() string { return c.model }

// DecisionModel is the model Decide asks, which a decision's provenance
// names: Model is the chat one.
func (c *Client) DecisionModel() string { return decisionModel }

type completionRequest struct {
	Model    string    `json:"model"`
	Messages []message `json:"messages"`
	Provider provider  `json:"provider"`
}

// provider asks OpenRouter for its fastest host: Haiku was landing on Bedrock
// at 111 tok/s, 4.1s p50 and 14s p90 over 2026-09-21..10-19.
type provider struct {
	Sort string `json:"sort"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type completionResponse struct {
	Choices []struct {
		Message message `json:"message"`
	} `json:"choices"`
	// OpenRouter reports an upstream refusal in the body of an otherwise
	// successful response, so a 200 carrying an error is a real shape rather
	// than a defensive guess.
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Complete sends instruction as the system message and message as the user
// message, and returns the first choice's content.
func (c *Client) Complete(ctx context.Context, instruction, msg string) (string, error) {
	payload, err := json.Marshal(completionRequest{
		Model: c.model,
		Messages: []message{
			{Role: "system", Content: instruction},
			{Role: "user", Content: msg},
		},
		Provider: provider{Sort: "throughput"},
	})
	if err != nil {
		return "", fmt.Errorf("openrouter: encode request: %w", err)
	}

	raw, err := c.post(ctx, c.endpoint, payload)
	if err != nil {
		return "", err
	}

	var parsed completionResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("openrouter: decode response: %w", err)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return "", fmt.Errorf("openrouter: %s", parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 || parsed.Choices[0].Message.Content == "" {
		return "", fmt.Errorf("openrouter: no completion in response: %s", snippet(raw))
	}
	return parsed.Choices[0].Message.Content, nil
}

// post sends one paid request and returns its body. It is never retried: the
// client is httpx's, which replays only a GET.
func (c *Client) post(ctx context.Context, endpoint string, payload []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("openrouter: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openrouter: request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("openrouter: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openrouter: %s: %s", resp.Status, snippet(raw))
	}
	return raw, nil
}

type decisionRequest struct {
	Model     string                    `json:"model"`
	State     map[string]string         `json:"state"`
	Questions map[string]choiceQuestion `json:"questions"`
}

type choiceQuestion struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria"`
}

// decisionResponse is the measured shape; probabilities are carried by the
// endpoint and not read, since the caller decides on the confidence alone.
type decisionResponse struct {
	Answers map[string]struct {
		Choice     string   `json:"choice"`
		Confidence *float64 `json:"confidence"`
	} `json:"answers"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Decide asks one choice question about words: instructions is the question,
// criteria maps each offered choice to what it means. It returns the choice
// the model picked, which is always one of criteria's keys, and its
// confidence.
func (c *Client) Decide(ctx context.Context, instructions, words string, criteria map[string]string) (string, float64, error) {
	payload, err := json.Marshal(decisionRequest{
		Model: decisionModel,
		State: map[string]string{decisionState: words},
		Questions: map[string]choiceQuestion{
			decisionQuestion: {Type: "choice", Instructions: instructions, Criteria: criteria},
		},
	})
	if err != nil {
		return "", 0, fmt.Errorf("openrouter: encode decision: %w", err)
	}
	raw, err := c.post(ctx, c.decisionsEndpoint, payload)
	if err != nil {
		return "", 0, err
	}

	var parsed decisionResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", 0, fmt.Errorf("openrouter: decode decision: %w", err)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return "", 0, fmt.Errorf("openrouter: %s", parsed.Error.Message)
	}
	answer, ok := parsed.Answers[decisionQuestion]
	if !ok || answer.Confidence == nil {
		return "", 0, fmt.Errorf("openrouter: no decision in response: %s", snippet(raw))
	}
	if _, offered := criteria[answer.Choice]; !offered {
		return "", 0, fmt.Errorf("openrouter: decided %q, which was not offered", answer.Choice)
	}
	return answer.Choice, *answer.Confidence, nil
}

func snippet(raw []byte) string {
	if len(raw) <= snippetLen {
		return string(raw)
	}
	return string(raw[:snippetLen]) + "..."
}
