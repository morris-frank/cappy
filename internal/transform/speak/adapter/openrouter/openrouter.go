// Package openrouter implements internal/transform/speak/app.Synthesizer
// against OpenRouter's speech endpoint, which answers with Gemini's TTS model
// behind it: the same model speak called Google for directly, under the one
// key cappy already holds for every other model it asks.
//
// The speech endpoint and not chat completions with an audio modality: the
// chat endpoint refuses a text-to-speech model outright ("cannot be used with
// the chat/completions endpoint"), measured on 2026-10-01. The answer is the
// audio itself, no JSON and no base64, as raw PCM whose rate and channels the
// Content-Type states.
package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
)

const (
	defaultEndpoint = "https://openrouter.ai/api/v1/audio/speech"

	// DefaultModel is the model speech uses until one is chosen.
	DefaultModel = "google/gemini-3.1-flash-tts-preview"

	// format is the one of the endpoint's two ("mp3", "pcm") speak/app can
	// join without decoding, measured from a live answer to be the PCM
	// speakapp.SampleRate and Channels state, and checked against the
	// Content-Type on every response below.
	format = "pcm"

	// snippetLen bounds how much of a raw response body an error message
	// quotes, so a failure is diagnosable without dumping it into a terminal.
	snippetLen = 500

	// headerTimeout is how long a request waits for the answer's headers,
	// which may arrive only once a part's audio is whole: 49s was measured
	// for 1450 characters against Google directly, so a full 3000-character
	// part runs well past httpx's minute.
	headerTimeout = 5 * time.Minute
)

// voices is every model speech may use, each with its voices female first
// and alternating, as speakapp.Synthesizer's register contract says, and
// speakapp.VoicesPerRegister of each (TestEveryModelHasAWholeRegisterPair).
// The order is fixed, so a name speak/app hashes to a voice keeps it across
// meetings; it was shuffled per request until 2026-11-01. Each is the
// provider's own English voice, by the genders its documentation gives
// (Voxtral's US and UK speakers by their names), and each answered 24 kHz
// mono PCM, measured on 2026-10-29. None was chosen by ear.
var voices = map[string][]string{
	DefaultModel:                     {"Kore", "Puck", "Leda", "Charon", "Aoede", "Fenrir"},
	"google/gemini-3.8-flash-tts":    {"Kore", "Puck", "Leda", "Charon", "Aoede", "Fenrir"},
	"elevenlabs/eleven-v4-turbo":     {"sarah", "george", "alice", "brian", "lily", "daniel"},
	"mistralai/voxtral-mini-tts-3-0": {"voice_478", "voice_485", "voice_1787", "voice_1788", "voice_447", "voice_3150"},
	"assemblyai/assemblyai-tts-1":    {"aai-jane", "aai-charles", "aai-mary", "aai-george", "aai-vera", "aai-michael"},
}

// Models lists the models speech may use, sorted.
func Models() []string {
	return slices.Sorted(maps.Keys(voices))
}

// Client synthesizes speech by calling OpenRouter's speech endpoint.
type Client struct {
	apiKey     string
	model      string
	voices     []string
	endpoint   string
	httpClient *http.Client
}

// Option customizes a Client, in the shape the other vendor adapters use.
type Option func(*Client)

// WithHTTPClient replaces the client the adapter calls with.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) { c.httpClient = client }
}

// New builds a Client authenticated with apiKey, speaking with model, one of
// Models; where apiKey came from is the caller's concern
// (internal/platform/secrets). httpx never replays a POST, so
// a synthesis that timed out is not silently bought twice.
func New(apiKey, model string, opts ...Option) (*Client, error) {
	if _, ok := voices[model]; !ok {
		return nil, fmt.Errorf("openrouter: %s is not a speech model cappy knows: %s", model, strings.Join(Models(), ", "))
	}
	c := &Client{apiKey: apiKey, model: model, endpoint: defaultEndpoint, httpClient: httpx.New(httpx.WithResponseHeaderTimeout(headerTimeout))}
	for _, opt := range opts {
		opt(c)
	}
	c.voices = voices[model]
	return c, nil
}

type speechRequest struct {
	Model          string `json:"model"`
	Input          string `json:"input"`
	Voice          string `json:"voice"`
	ResponseFormat string `json:"response_format"`
}

// Synthesize sends text to OpenRouter and returns the raw PCM audio, no
// container.
func (c *Client) Synthesize(ctx context.Context, text string, voice int) ([]byte, error) {
	pcm, rate, err := c.speak(ctx, speechRequest{Model: c.model, Input: text, Voice: c.voices[voice%len(c.voices)], ResponseFormat: format})
	if err != nil {
		return nil, err
	}
	if rate != speakapp.SampleRate {
		return nil, fmt.Errorf("openrouter: answered PCM at %d Hz, not %d", rate, speakapp.SampleRate)
	}
	return pcm, nil
}

// speak posts one speech request and returns its PCM and the rate the
// Content-Type states.
func (c *Client) speak(ctx context.Context, request any) ([]byte, int, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, 0, fmt.Errorf("openrouter: encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, fmt.Errorf("openrouter: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("openrouter: request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, fmt.Errorf("openrouter: read response: %w", err)
	}
	if resp.StatusCode == http.StatusBadRequest {
		return nil, 0, fmt.Errorf("openrouter: %w: %s", speakapp.ErrRejected, providerMessage(raw))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("openrouter: %s: %s", resp.Status, snippet(raw))
	}
	rate, err := pcmRate(resp.Header.Get("Content-Type"))
	if err != nil {
		return nil, 0, fmt.Errorf("openrouter: %w: %s", err, snippet(raw))
	}
	if len(raw) == 0 {
		return nil, 0, fmt.Errorf("openrouter: no audio in response")
	}
	return raw, rate, nil
}

// providerMessage is the error's own words where the body is OpenRouter's
// error envelope, and the body's snippet where it is not.
func providerMessage(raw []byte) string {
	var envelope struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &envelope) == nil && envelope.Error.Message != "" {
		return envelope.Error.Message
	}
	return snippet(raw)
}

// pcmRate refuses an answer speak/app's WAV header would mislabel, anything
// but mono PCM, and returns its rate for the caller to hold to SampleRate or
// convert. An absent parameter is believed, because the media type alone is
// a claim.
func pcmRate(contentType string) (int, error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "audio/pcm" {
		return 0, fmt.Errorf("answered %q, not audio/pcm", contentType)
	}
	if channels, ok := params["channels"]; ok && channels != strconv.Itoa(speakapp.Channels) {
		return 0, fmt.Errorf("answered PCM in %s channels, not %d", channels, speakapp.Channels)
	}
	rate, ok := params["rate"]
	if !ok {
		return speakapp.SampleRate, nil
	}
	n, err := strconv.Atoi(rate)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("answered PCM at rate %q", rate)
	}
	return n, nil
}

func snippet(raw []byte) string {
	if len(raw) <= snippetLen {
		return string(raw)
	}
	return string(raw[:snippetLen]) + "..."
}
