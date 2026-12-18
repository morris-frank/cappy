package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/progress"
	dictateapp "github.com/morris-frank/cappy/internal/transform/dictate/app"
)

// fakeDictateBackend stands in for the real AssemblyAI backend, so no test
// here makes a network call or spends a credential.
type fakeDictateBackend struct {
	text string
	err  error
}

func (f *fakeDictateBackend) Dictate(_ context.Context, audio io.Reader, _ string, reporter progress.Stages) (string, error) {
	reporter.Stage(progress.StageUploading)
	if _, err := io.ReadAll(audio); err != nil {
		return "", err
	}
	return f.text, f.err
}

func withFakeDictateBackend(t *testing.T, backend *fakeDictateBackend) {
	t.Helper()
	original := newDictateBackend
	newDictateBackend = func() (dictateapp.Backend, error) { return backend, nil }
	t.Cleanup(func() { newDictateBackend = original })
}

func writeRecording(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "note.m4a")
	if err := os.WriteFile(path, []byte("audio bytes"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path
}

// withoutOpenRouterKey leaves the correction pass nothing to run on, which is
// what every dictation test that is not about the correction wants: no key is
// a decline, and a decline writes the provider's own words.
func withoutOpenRouterKey(t *testing.T) {
	t.Helper()
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("HOME", t.TempDir())
}
