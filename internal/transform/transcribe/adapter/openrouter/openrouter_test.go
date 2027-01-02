package openrouter_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/transform/transcribe/adapter/openrouter"
	"github.com/morris-frank/cappy/internal/transform/transcribe/app"
)

type request struct {
	Model          string   `json:"model"`
	ResponseFormat string   `json:"response_format"`
	Diarize        bool     `json:"diarize"`
	Granularities  []string `json:"timestamp_granularities"`
	Keyterms       []string `json:"keyterms"`
	File           any      `json:"file"`
	InputAudio     struct {
		Data   string `json:"data"`
		Format string `json:"format"`
	} `json:"input_audio"`
}

// serve answers every request with status and body, recording the last
// request it decoded.
func serve(t *testing.T, status int, body any, opts ...openrouter.Option) (*openrouter.Backend, *request, *atomic.Int32) {
	t.Helper()
	got := &request{}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/audio/transcriptions" {
			t.Errorf("request = %s %s, want POST /api/v1/audio/transcriptions", r.Method, r.URL.Path)
		}
		if auth := r.Header.Get("Authorization"); auth != "Bearer test-key" {
			t.Errorf("Authorization = %q, want %q", auth, "Bearer test-key")
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json, never multipart", ct)
		}
		if err := json.NewDecoder(r.Body).Decode(got); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(server.Close)
	return openrouter.New("test-key", append([]openrouter.Option{openrouter.WithEndpoint(server.URL + "/api/v1/audio/transcriptions")}, opts...)...), got, &calls
}

// wav is payload behind a WAV header, which is all sniffing reads.
func wav(payload string) string { return "RIFF\x00\x00\x00\x00WAVE" + payload }

func w(word string, start, end float64, speaker int) map[string]any {
	return map[string]any{"word": word, "start": start, "end": end, "speaker": speaker}
}

func TestBackend_Transcribe_HappyPath(t *testing.T) {
	backend, got, _ := serve(t, http.StatusOK, map[string]any{
		"text": "hello there hi",
		// Segment times are 0 on a long file, so nothing may read them.
		"segments": []map[string]any{{"start": 0, "end": 0, "text": "hello there", "speaker": 0}},
		"words": []map[string]any{
			w("hello", 0.28, 0.5, 0), w("there", 0.52, 1.0, 0),
			w("hi", 1.25, 1.5, 1),
			w("again", 2.0, 2.4404, 0),
		},
	})

	transcript, err := backend.Transcribe(context.Background(), strings.NewReader(wav("raw audio bytes")), "Meeting.MP4", progress.Nop{})
	if err != nil {
		t.Fatalf("Transcribe() error = %v, want nil", err)
	}

	if got.Model != "microsoft/mai-transcribe-2.5" {
		t.Errorf("model = %q, want microsoft/mai-transcribe-2.5", got.Model)
	}
	if got.ResponseFormat != "verbose_json" || !got.Diarize {
		t.Errorf("response_format = %q, diarize = %v; want verbose_json and true", got.ResponseFormat, got.Diarize)
	}
	if got.File != nil {
		t.Errorf("request carries a file field (%v); the recording travels as input_audio", got.File)
	}
	if raw, err := base64.StdEncoding.DecodeString(got.InputAudio.Data); err != nil || string(raw) != wav("raw audio bytes") {
		t.Errorf("input_audio.data decodes to %q (%v), want the raw file bytes unmodified", raw, err)
	}
	if got.InputAudio.Format != "wav" {
		t.Errorf("input_audio.format = %q, want the format the bytes name, not the extension", got.InputAudio.Format)
	}

	want := []app.Utterance{
		{Speaker: "A", Text: "hello there", Start: 280, End: 1000},
		{Speaker: "B", Text: "hi", Start: 1250, End: 1500},
		{Speaker: "A", Text: "again", Start: 2000, End: 2440},
	}
	if len(transcript.Utterances) != len(want) {
		t.Fatalf("Utterances = %+v, want %+v", transcript.Utterances, want)
	}
	for i := range want {
		u := transcript.Utterances[i]
		if u.Speaker != want[i].Speaker || u.Text != want[i].Text || u.Start != want[i].Start || u.End != want[i].End {
			t.Errorf("Utterances[%d] = %+v, want %+v", i, u, want[i])
		}
	}
	if words := transcript.Utterances[0].Words; len(words) != 2 || !reflect.DeepEqual(words[1], app.Word{Text: "there", Start: 520, End: 1000}) {
		t.Errorf("first utterance's words = %+v, want hello and there, timed", words)
	}
	if got.Keyterms != nil {
		t.Errorf("keyterms = %q, want none without hints", got.Keyterms)
	}
	if transcript.Text != "" {
		t.Errorf("Text = %q, want none beside utterances", transcript.Text)
	}
	if transcript.Model != "openrouter:microsoft/mai-transcribe-2.5" {
		t.Errorf("Model = %q, want the model the request named", transcript.Model)
	}
	if transcript.Transcoded != "" {
		t.Errorf("Transcoded = %q, want none: the bytes were sent as read", transcript.Transcoded)
	}
}

func TestBackend_Transcribe_FallsBackToFullTextWhenNoWords(t *testing.T) {
	backend, _, _ := serve(t, http.StatusOK, map[string]any{"text": "no words here"})

	transcript, err := backend.Transcribe(context.Background(), strings.NewReader(wav("bytes")), "call.wav", progress.Nop{})
	if err != nil {
		t.Fatalf("Transcribe() error = %v, want nil", err)
	}
	if len(transcript.Utterances) != 0 {
		t.Errorf("Utterances = %+v, want none", transcript.Utterances)
	}
	if transcript.Text != "no words here" {
		t.Errorf("Text = %q, want %q", transcript.Text, "no words here")
	}
}

// A model refusing speaker labels fails the call, once, and is never asked
// again without them.
func TestBackend_Transcribe_RefusesATranscriptWithoutSpeakers(t *testing.T) {
	backend, _, calls := serve(t, http.StatusBadRequest, map[string]any{
		"error": map[string]any{"message": "The selected model does not support diarize. Remove the field or choose a model whose provider supports it.", "code": 400},
	})

	_, err := backend.Transcribe(context.Background(), strings.NewReader(wav("bytes")), "call.wav", progress.Nop{})
	if !errors.Is(err, openrouter.ErrNoDiarization) {
		t.Fatalf("Transcribe() error = %v, want ErrNoDiarization", err)
	}
	if !strings.Contains(err.Error(), "does not support diarize") {
		t.Errorf("error = %v, want the provider's words", err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("requests = %d, want 1: nothing retries without diarization", n)
	}
}

func TestBackend_Transcribe_SaysWhatAnErrorStatusSaid(t *testing.T) {
	backend, _, calls := serve(t, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": "upstream exploded"}})

	_, err := backend.Transcribe(context.Background(), strings.NewReader(wav("bytes")), "call.wav", progress.Nop{})
	if err == nil || errors.Is(err, openrouter.ErrNoDiarization) || errors.Is(err, app.ErrRefused) {
		t.Fatalf("Transcribe() error = %v, want a plain failure, not a refusal", err)
	}
	if !strings.Contains(err.Error(), "upstream exploded") || !strings.Contains(err.Error(), "call.wav") {
		t.Errorf("error = %v, want the provider's message and the file", err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("requests = %d, want 1: a POST is never replayed", n)
	}
}

func TestBackend_Transcribe_ReportsUploading(t *testing.T) {
	backend, _, _ := serve(t, http.StatusOK, map[string]any{"text": "words"})

	reporter := &recordingProgress{}
	if _, err := backend.Transcribe(context.Background(), strings.NewReader(wav("bytes")), "call.wav", reporter); err != nil {
		t.Fatalf("Transcribe() error = %v, want nil", err)
	}
	if len(reporter.stages) != 1 || reporter.stages[0] != progress.StageUploading {
		t.Errorf("stages = %v, want only uploading: one synchronous call observes nothing else", reporter.stages)
	}
}

type recordingProgress struct{ stages []progress.Stage }

func (p *recordingProgress) Stage(s progress.Stage) { p.stages = append(p.stages, s) }

// OpenRouter's own words for a provider's refusal are only "Provider returned
// 400", so the provider's name and its raw words, bounded, say why, and the
// refusal is one a caller may pass on.
func TestBackend_Transcribe_SaysWhyTheProviderRefused(t *testing.T) {
	raw := `{"error":{"message":"Audio file is too long","code":"InvalidAudio"}}` + strings.Repeat("x", 1000)
	backend, _, _ := serve(t, http.StatusBadRequest, map[string]any{"error": map[string]any{
		"message":  "Provider returned 400",
		"code":     400,
		"metadata": map[string]any{"provider_name": "Azure", "raw": raw},
	}})

	_, err := backend.Transcribe(context.Background(), strings.NewReader(wav("bytes")), "call.wav", progress.Nop{})
	if !errors.Is(err, app.ErrRefused) {
		t.Fatalf("Transcribe() error = %v, want app.ErrRefused", err)
	}
	for _, want := range []string{"Provider returned 400", "Azure", "Audio file is too long", "call.wav"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want it to name %q", err, want)
		}
	}
	if strings.Contains(err.Error(), strings.Repeat("x", 600)) {
		t.Errorf("error quotes the provider's raw body unbounded: %d bytes", len(err.Error()))
	}
}

// A stream reset while the answer is awaited is how the endpoint refuses a
// body too large, so it is said as likely that, with the bytes sent.
func TestBackend_Transcribe_WordsAStreamResetAsABodySizeRefusal(t *testing.T) {
	var sent int64
	client := &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		n, _ := io.Copy(io.Discard, r.Body)
		sent = n
		return nil, errors.New("stream error: stream ID 1; INTERNAL_ERROR; received from peer")
	})}
	backend := openrouter.New("test-key", openrouter.WithHTTPClient(client), openrouter.WithEndpoint("https://openrouter.invalid/api/v1/audio/transcriptions"))

	_, err := backend.Transcribe(context.Background(), strings.NewReader(wav(strings.Repeat("a", 3000))), "call.wav", progress.Nop{})
	if err == nil {
		t.Fatal("Transcribe() error = nil, want the reset")
	}
	if sent == 0 {
		t.Fatal("the transport read no body")
	}
	for _, want := range []string{fmt.Sprintf("after %d bytes were sent", sent), "likely a refusal of a body that size", "INTERNAL_ERROR"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want it to say %q", err, want)
		}
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBackend_Transcribe_AnotherModelWithoutSpeakersTakesTheHints(t *testing.T) {
	backend, got, _ := serve(t, http.StatusOK, map[string]any{
		"words": []map[string]any{{"word": "Fusarium", "start": 0.1, "end": 0.6}},
	}, openrouter.WithModel("vendor/words-only"), openrouter.WithDiarization(false))
	ctx := app.WithHints(context.Background(), app.Hints{Vocabulary: []string{"Ada Lovelace", "Fusarium"}})
	transcript, err := backend.Transcribe(ctx, strings.NewReader(wav("x")), "x.wav", progress.Nop{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "vendor/words-only" || got.Diarize || strings.Join(got.Granularities, ",") != "word" {
		t.Errorf("request = %+v, want the named model, word timestamps and no diarization", got)
	}
	if strings.Join(got.Keyterms, "|") != "Ada Lovelace|Fusarium" {
		t.Errorf("keyterms = %q, want the hinted vocabulary", got.Keyterms)
	}
	if transcript.Model != "openrouter:vendor/words-only" || transcript.Utterances[0].Speaker != "?" {
		t.Errorf("transcript = %+v", transcript)
	}
}
