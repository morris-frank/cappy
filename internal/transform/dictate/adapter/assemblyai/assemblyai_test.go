package assemblyai_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/transform/dictate/adapter/assemblyai"
	dictateapp "github.com/morris-frank/cappy/internal/transform/dictate/app"
)

// TestBackend_Dictate_AsksForWrittenTextAndNotATranscript is the one test
// that is about this package rather than about HTTP: the submission body is
// the only place the difference between a dictation and a transcript exists,
// so a body that asked for speaker labels would make this adapter a
// transcriber instead and nothing else would report it.
func TestBackend_Dictate_AsksForWrittenTextAndNotATranscript(t *testing.T) {
	var submitted map[string]any
	var gotAuth []string
	var gotUploadBody string

	mux := http.NewServeMux()
	mux.HandleFunc("/v2/upload", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = append(gotAuth, r.Header.Get("authorization"))
		body, _ := io.ReadAll(r.Body)
		gotUploadBody = string(body)
		_ = json.NewEncoder(w).Encode(map[string]string{"upload_url": "https://cdn.assemblyai.com/upload/abc"})
	})
	mux.HandleFunc("/v2/transcript", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = append(gotAuth, r.Header.Get("authorization"))
		if err := json.NewDecoder(r.Body).Decode(&submitted); err != nil {
			t.Errorf("decode submit body: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "dictation-1"})
	})
	mux.HandleFunc("/v2/transcript/dictation-1", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = append(gotAuth, r.Header.Get("authorization"))
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "text": "Remember the milk."})
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	backend := assemblyai.New("test-key",
		assemblyai.WithBaseURL(server.URL),
		assemblyai.WithPollInterval(time.Millisecond),
	)

	got, err := backend.Dictate(context.Background(), strings.NewReader("raw audio bytes"), "note.m4a", progress.Nop{})
	if err != nil {
		t.Fatalf("Dictate() error = %v, want nil", err)
	}
	if got != "Remember the milk." {
		t.Errorf("Dictate() = %q, want the provider's text", got)
	}
	if gotUploadBody != "raw audio bytes" {
		t.Errorf("upload body = %q, want the raw file bytes unmodified", gotUploadBody)
	}
	for _, auth := range gotAuth {
		if auth != "test-key" {
			t.Errorf("authorization header = %q, want %q (no Bearer prefix)", auth, "test-key")
		}
	}

	for field, want := range map[string]any{
		"speaker_labels": false,
		"punctuate":      true,
		"format_text":    true,
		"disfluencies":   false,
	} {
		if submitted[field] != want {
			t.Errorf("submit %s = %v, want %v", field, submitted[field], want)
		}
	}
	if submitted["audio_url"] != "https://cdn.assemblyai.com/upload/abc" {
		t.Errorf("submit audio_url = %v, want the upload url", submitted["audio_url"])
	}
}

func TestBackend_Dictate_PollsUntilTheJobIsDone(t *testing.T) {
	var polls atomic.Int32

	mux := http.NewServeMux()
	mux.HandleFunc("/v2/upload", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"upload_url": "https://cdn.assemblyai.com/upload/abc"})
	})
	mux.HandleFunc("/v2/transcript", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "dictation-1"})
	})
	mux.HandleFunc("/v2/transcript/dictation-1", func(w http.ResponseWriter, _ *http.Request) {
		if polls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "processing"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "text": "done"})
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	backend := assemblyai.New("test-key",
		assemblyai.WithBaseURL(server.URL),
		assemblyai.WithPollInterval(time.Millisecond),
	)

	var stages recordingReporter
	got, err := backend.Dictate(context.Background(), strings.NewReader("bytes"), "note.m4a", &stages)
	if err != nil {
		t.Fatalf("Dictate() error = %v, want nil", err)
	}
	if got != "done" {
		t.Errorf("Dictate() = %q, want %q", got, "done")
	}
	if polls.Load() < 2 {
		t.Errorf("polls = %d, want at least 2 (one pending, one completed)", polls.Load())
	}
	// A multi-minute paid call that prints nothing is indistinguishable from
	// a hang, which is why the reporter is a parameter and not a nicety.
	if len(stages.seen) == 0 {
		t.Error("no stage was reported; a silent paid call looks like a hang")
	}
}

func TestBackend_Dictate_ReportsTheProvidersFailure(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/upload", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"upload_url": "https://cdn.assemblyai.com/upload/abc"})
	})
	mux.HandleFunc("/v2/transcript", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "dictation-1"})
	})
	mux.HandleFunc("/v2/transcript/dictation-1", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "error", "error": "unsupported file format"})
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	backend := assemblyai.New("test-key",
		assemblyai.WithBaseURL(server.URL),
		assemblyai.WithPollInterval(time.Millisecond),
	)

	_, err := backend.Dictate(context.Background(), strings.NewReader("bytes"), "broken.m4a", progress.Nop{})
	if err == nil {
		t.Fatal("Dictate() error = nil, want an error")
	}
	if !strings.Contains(err.Error(), "unsupported file format") {
		t.Errorf("Dictate() error = %v, want it to carry the provider's own message", err)
	}
	if !errors.Is(err, dictateapp.ErrRefused) {
		t.Errorf("Dictate() error = %v, want dictateapp.ErrRefused", err)
	}
}

// A 400 refuses what was sent, in AssemblyAI's own words; a refused key is
// cappy's fault and no refusal of the recording.
func TestBackend_Dictate_ARefusedUploadSaysWhyAndARefusedKeyIsNoRefusal(t *testing.T) {
	for status, refused := range map[int]bool{http.StatusBadRequest: true, http.StatusUnauthorized: false} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "file is empty"})
		}))
		backend := assemblyai.New("test-key", assemblyai.WithBaseURL(server.URL))
		_, err := backend.Dictate(context.Background(), strings.NewReader("bytes"), "note.m4a", progress.Nop{})
		server.Close()
		if errors.Is(err, dictateapp.ErrRefused) != refused {
			t.Errorf("%d: error = %v, refused = %v, want %v", status, err, !refused, refused)
		}
		if refused && !strings.Contains(err.Error(), "file is empty") {
			t.Errorf("%d: error = %v, want AssemblyAI's words", status, err)
		}
	}
}

type recordingReporter struct{ seen []progress.Stage }

func (r *recordingReporter) Stage(s progress.Stage) { r.seen = append(r.seen, s) }
