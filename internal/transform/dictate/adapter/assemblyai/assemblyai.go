// Package assemblyai implements internal/transform/dictate/app.Backend
// against AssemblyAI's REST API.
//
// **There is no dictation endpoint, and that is the decision this package
// consists of.** AssemblyAI exposes one asynchronous transcription API, and
// "dictation" is a shape a submission is asked in rather than a URL: speaker
// labels off, punctuation and text formatting on, disfluencies dropped. So
// what a caller gets back is `text` and only `text` — no utterances, because
// none were asked for, and a diarized answer arriving here would be a
// provider change rather than something to render. What would make this a
// different endpoint is AssemblyAI publishing one; nothing about the flow
// below would survive that unchanged, which is why the shape is stated here
// and not spread over the caller.
//
// The flow is three calls: upload the raw file bytes, submit a job against the resulting upload URL, poll until it
// completes or fails. No local audio extraction or transcoding happens
// anywhere in this package.
//
// It is dictate's own client and nobody else's: a context never imports
// another context's adapter (dependency law), and a second caller would want
// a submission of its own shape. What a second AssemblyAI caller would share
// with this one is an HTTP client with a submission body passed in, and that
// is a package in internal/platform, not an import of this one.
package assemblyai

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
	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/transform/dictate/app"
)

const (
	defaultBaseURL      = "https://api.assemblyai.com"
	defaultPollInterval = 3 * time.Second

	// SpeechModel is fixed: which model a dictation
	// is worth is a tuning question nobody has asked yet. Exported so a
	// caller can record it as provenance without duplicating the literal.
	SpeechModel = "universal-3-pro"
)

// Backend is internal/transform/dictate/app.Backend implemented against
// AssemblyAI.
type Backend struct {
	apiKey       string
	baseURL      string
	pollInterval time.Duration
	httpClient   *http.Client
}

// Option customizes a Backend. Tests point it at an httptest.Server and keep
// polling fast through export_test.go's options; production callers need neither.
type Option func(*Backend)

// New builds a Backend authenticated with apiKey. The adapter takes the key
// as a plain string and does not know how it was resolved — credential
// lookup is the composition root's concern, via internal/platform/secrets.
//
// The default client carries the platform's outbound policy, which retries
// GET only: the poll is a GET and is safely repeatable, while retrying the
// upload would re-send the whole file and retrying the submit would bill a
// second dictation of the same audio.
func New(apiKey string, opts ...Option) *Backend {
	b := &Backend{
		apiKey:       apiKey,
		baseURL:      defaultBaseURL,
		pollInterval: defaultPollInterval,
		httpClient:   httpx.New(),
	}
	for _, opt := range opts {
		opt(b)
	}
	return b
}

// Dictate uploads audio, submits a dictation-shaped job, polls it to
// completion, and returns the text. filename travels into error messages
// only; AssemblyAI's upload endpoint takes raw bytes with no filename field.
func (b *Backend) Dictate(ctx context.Context, audio io.Reader, filename string, reporter progress.Stages) (string, error) {
	reporter.Stage(progress.StageUploading)

	uploadURL, err := b.upload(ctx, audio)
	if err != nil {
		return "", fmt.Errorf("assemblyai: upload %s: %w", filename, err)
	}

	id, err := b.submit(ctx, uploadURL)
	if err != nil {
		return "", fmt.Errorf("assemblyai: submit %s: %w", filename, err)
	}

	result, err := b.poll(ctx, id, reporter)
	if err != nil {
		return "", fmt.Errorf("assemblyai: dictation %s: %w", filename, err)
	}
	return result.Text, nil
}

type uploadResponse struct {
	UploadURL string `json:"upload_url"`
}

func (b *Backend) upload(ctx context.Context, audio io.Reader) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.baseURL+"/v2/upload", audio)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("authorization", b.apiKey)

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("do request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", unexpected(resp)
	}

	var out uploadResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}
	return out.UploadURL, nil
}

// submitRequest is the dictation shape, and every field is one of the two
// halves of that: what to transcribe, and what to leave out. SpeakerLabels is
// false explicitly rather than omitted — a zero value that happens to be
// right reads as an oversight, and this one is the difference between a
// dictation and a transcript.
type submitRequest struct {
	AudioURL          string   `json:"audio_url"`
	SpeakerLabels     bool     `json:"speaker_labels"`
	SpeechModels      []string `json:"speech_models"`
	LanguageDetection bool     `json:"language_detection"`
	Punctuate         bool     `json:"punctuate"`
	FormatText        bool     `json:"format_text"`
	Disfluencies      bool     `json:"disfluencies"`
}

type submitResponse struct {
	ID string `json:"id"`
}

func (b *Backend) submit(ctx context.Context, uploadURL string) (string, error) {
	body, err := json.Marshal(submitRequest{
		AudioURL:      uploadURL,
		SpeakerLabels: false,
		SpeechModels:  []string{SpeechModel},
		// Somebody dictating in their own language is the common case and
		// the language they pick is not cappy's to assume.
		LanguageDetection: true,
		Punctuate:         true,
		FormatText:        true,
		// The "um"s go. A dictation is meant to read as written text, which
		// is the whole difference from a transcript — a transcript is
		// evidence of what was said and drops nothing.
		Disfluencies: false,
	})
	if err != nil {
		return "", fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.baseURL+"/v2/transcript", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("authorization", b.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("do request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", unexpected(resp)
	}

	var out submitResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}
	return out.ID, nil
}

type pollResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Text   string `json:"text"`
}

const (
	statusQueued     = "queued"
	statusProcessing = "processing"
	statusCompleted  = "completed"
	statusError      = "error"
)

// poll repeatedly fetches the job's status until it reaches a terminal
// state. A long recording can take minutes, so the loop carries no overall
// timeout of its own — it relies entirely on ctx for cancellation between
// polls. Each poll reports the provider's status through reporter; an
// unrecognized status is reported as nothing rather than guessed at.
func (b *Backend) poll(ctx context.Context, id string, reporter progress.Stages) (pollResponse, error) {
	url := b.baseURL + "/v2/transcript/" + id
	for {
		result, err := b.fetchStatus(ctx, url)
		if err != nil {
			return pollResponse{}, err
		}

		switch result.Status {
		case statusCompleted:
			return result, nil
		case statusError:
			return pollResponse{}, fmt.Errorf("%w: dictation failed: %s", app.ErrRefused, result.Error)
		case statusQueued:
			reporter.Stage(progress.StageQueued)
		case statusProcessing:
			reporter.Stage(progress.StageProcessing)
		}

		select {
		case <-ctx.Done():
			return pollResponse{}, ctx.Err()
		case <-time.After(b.pollInterval):
		}
	}
}

func (b *Backend) fetchStatus(ctx context.Context, url string) (pollResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return pollResponse{}, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("authorization", b.apiKey)

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return pollResponse{}, fmt.Errorf("do request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return pollResponse{}, unexpected(resp)
	}

	var out pollResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return pollResponse{}, fmt.Errorf("decode response: %w", err)
	}
	return out, nil
}

// snippetLen bounds how much of a refusal's body an error quotes.
const snippetLen = 500

// unexpected words a non-200 answer. A 400, 413, 415 or 422 refuses what was
// sent, so it is app.ErrRefused with AssemblyAI's own words, bounded; a
// refused key or a rate limit is a fault of cappy's, said by status alone.
func unexpected(resp *http.Response) error {
	switch resp.StatusCode {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
	default:
		return fmt.Errorf("unexpected status %s", resp.Status)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, snippetLen+1))
	words := strings.TrimSpace(string(raw))
	var parsed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &parsed) == nil && parsed.Error != "" {
		words = parsed.Error
	}
	if len(words) > snippetLen {
		words = words[:snippetLen] + "…"
	}
	return fmt.Errorf("%w: %s: %s", app.ErrRefused, resp.Status, words)
}
