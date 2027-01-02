package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/progress"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	dictateapp "github.com/morris-frank/cappy/internal/transform/dictate/app"
	"github.com/morris-frank/cappy/internal/transform/transcribe/adapter/openrouter"
	transcribeapp "github.com/morris-frank/cappy/internal/transform/transcribe/app"
)

// fakeTranscribeBackend stands in for OpenRouter, as fakeDictateBackend does
// for AssemblyAI.
type fakeTranscribeBackend struct{ transcript transcribeapp.Transcript }

func (f fakeTranscribeBackend) Transcribe(_ context.Context, audio io.Reader, _ string, _ progress.Stages) (transcribeapp.Transcript, error) {
	_, err := io.ReadAll(audio)
	return f.transcript, err
}

// The API's answer is a typed transcript note whose fenced body is the
// plain words.
func TestTheAPIsTranscriptionIsATypedNote(t *testing.T) {
	clitest.IsolatedStore(t)
	transcript := transcribeapp.Transcript{
		Utterances: []transcribeapp.Utterance{{Speaker: "A", Text: "hello"}, {Speaker: "B", Text: "hi"}},
		Model:      "openrouter:microsoft/mai-transcribe-2.5",
	}
	original := newTranscribeBackend
	newTranscribeBackend = func() (transcribeapp.Backend, error) { return fakeTranscribeBackend{transcript}, nil }
	t.Cleanup(func() { newTranscribeBackend = original })
	path := writeRecording(t)
	plain := transcribeapp.RenderPlain(transcript)

	api, err := transcribeRecording(context.Background(), "dev", path)
	if err != nil {
		t.Fatal(err)
	}
	note := api.Text
	for key, want := range map[string]string{"type": "transcript", "marioClaim": "inferred", "marioModel": transcript.Model} {
		if got := okf.Value(note, key); got != want {
			t.Errorf("note's %s = %q, want %q:\n%s", key, got, want, note)
		}
	}
	if !strings.Contains(note, contenthash.String("audio bytes")) {
		t.Errorf("note names no input hash of the recording:\n%s", note)
	}
	if !strings.Contains(note, okf.BeginFence+"\n"+plain+"\n"+okf.EndFence) {
		t.Errorf("note's body is not exactly the plain words:\n%s", note)
	}
}

// A provider's refusal of a recording reaches the API's caller as a 409 in the
// provider's words, transcribed or cleaned, where any other failure is "the
// operation failed".
func TestTheAPIAnswersAProvidersRefusalOfARecordingInItsWords(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	original := newTranscribeBackend
	newTranscribeBackend = func() (transcribeapp.Backend, error) {
		return failingTranscribeBackend{fmt.Errorf("%w: 400 Bad Request: Provider returned 400 (Azure): audio too long", transcribeapp.ErrRefused)}, nil
	}
	t.Cleanup(func() { newTranscribeBackend = original })
	withFakeDictateBackend(t, &fakeDictateBackend{err: fmt.Errorf("%w: dictation failed: file has no audio", dictateapp.ErrRefused)})

	roster, err := surfaceapi.NewRoster([]surfaceapi.Member{{Email: "op@example.com", Entitlements: []surfaceapi.Entitlement{surfaceapi.EntitlementOperator}}})
	if err != nil {
		t.Fatal(err)
	}
	ports := workerPorts(&reviewStarter{ctx: t.Context()}, surfaceapi.NewBroker(4), nil, nil)
	endpoint, err := surfaceapi.New(console.Default(), ports, surfaceapi.Operator("op@example.com"), roster, nil)
	if err != nil {
		t.Fatal(err)
	}
	for path, words := range map[string]string{"/v1/recording-transcribe": "audio too long", "/v1/recording-clean": "file has no audio"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost"+path, strings.NewReader("RIFF"))
		req.Header.Set("Content-Type", "audio/wav")
		endpoint.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), words) {
			t.Errorf("%s: %d %s, want 409 naming %q", path, rec.Code, rec.Body.String(), words)
		}
	}
}

// A worker with no ffmpeg answers a recording it would have transcoded 503,
// naming ffmpeg: a dependency, and no refusal of the recording.
func TestTheAPIAnswersAMissingFFmpegUnavailableNamingIt(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	original := newTranscribeBackend
	newTranscribeBackend = func() (transcribeapp.Backend, error) {
		return failingTranscribeBackend{fmt.Errorf("openrouter: voice.m4a: %w: ffmpeg, which transcodes this recording: %w", transcribeapp.ErrUnavailable, exec.ErrNotFound)}, nil
	}
	t.Cleanup(func() { newTranscribeBackend = original })

	roster, err := surfaceapi.NewRoster([]surfaceapi.Member{{Email: "op@example.com", Entitlements: []surfaceapi.Entitlement{surfaceapi.EntitlementOperator}}})
	if err != nil {
		t.Fatal(err)
	}
	ports := workerPorts(&reviewStarter{ctx: t.Context()}, surfaceapi.NewBroker(4), nil, nil)
	endpoint, err := surfaceapi.New(console.Default(), ports, surfaceapi.Operator("op@example.com"), roster, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost/v1/recording-transcribe", strings.NewReader("\x00\x00\x00\x1cftypM4A "))
	req.Header.Set("Content-Type", "audio/mp4")
	endpoint.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "ffmpeg") {
		t.Errorf("%d %s, want 503 naming ffmpeg", rec.Code, rec.Body.String())
	}
}

type failingTranscribeBackend struct{ err error }

func (f failingTranscribeBackend) Transcribe(_ context.Context, audio io.Reader, _ string, _ progress.Stages) (transcribeapp.Transcript, error) {
	_, _ = io.ReadAll(audio)
	return transcribeapp.Transcript{}, f.err
}

// One engine, the default, is the single OpenRouter backend; two or more in
// [transcribe] engines are a consensus over them.
func TestTranscribeEnginesChooseTheBackend(t *testing.T) {
	if _, ok := transcribeBackend(config.Transcribe{}, nil, "k").(*openrouter.Backend); !ok {
		t.Error("no [transcribe] table did not build the single engine")
	}
	cfg := config.Transcribe{Engines: []string{"vendor/diarizes", "vendor/words"}, SettleModel: "vendor/text"}
	if _, ok := transcribeBackend(cfg, []config.Term{{Name: "Fusarium"}}, "k").(*transcribeapp.Consensus); !ok {
		t.Error("two engines did not build a consensus")
	}
}
