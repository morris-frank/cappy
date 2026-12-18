package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	"github.com/morris-frank/cappy/internal/transform/speak/adapter/openrouter"
	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
)

// fakeSynthesizer stands in for the real OpenRouter adapter so tests never make
// a network call.
type fakeSynthesizer struct {
	pcm []byte
	err error
}

func (f fakeSynthesizer) Synthesize(context.Context, string, int) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.pcm, nil
}

// withFakeSynthesizer swaps newSynthesizer for the duration of a test and
// restores it afterward.
func withFakeSynthesizer(t *testing.T, synth speakapp.Synthesizer) {
	t.Helper()
	original := newSynthesizer
	newSynthesizer = func(string) (speakapp.Synthesizer, error) { return synth, nil }
	t.Cleanup(func() { newSynthesizer = original })
}

func TestSetSpeechModelSwitchesTheNextRequestAndRefusesAnUnknownOne(t *testing.T) {
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	if _, err := (apiWorker{}).SetSpeechModel(context.Background(), "", "openai/gpt-4o-mini-tts"); !errors.Is(err, surfaceapi.ErrNotFound) {
		t.Fatalf("SetSpeechModel(unknown) error = %v, want ErrNotFound", err)
	}
	a, err := (apiWorker{}).SetSpeechModel(context.Background(), "", "elevenlabs/eleven-v4-turbo")
	if err != nil {
		t.Fatalf("SetSpeechModel() error = %v", err)
	}
	if !strings.Contains(a.Summary, "was "+openrouter.DefaultModel) {
		t.Errorf("summary = %q, want the model it replaced", a.Summary)
	}
	if model, err := speechModel(); err != nil || model != "elevenlabs/eleven-v4-turbo" {
		t.Errorf("speechModel() = %q, %v; want the one just set", model, err)
	}
}
