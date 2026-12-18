package app_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/transform/dictate/app"
)

type fakeBackend struct {
	text     string
	err      error
	gotBytes string
	gotName  string
	reporter progress.Stages
}

func (f *fakeBackend) Dictate(_ context.Context, audio io.Reader, filename string, reporter progress.Stages) (string, error) {
	b, _ := io.ReadAll(audio)
	f.gotBytes = string(b)
	f.gotName = filename
	f.reporter = reporter
	return f.text, f.err
}

func TestDictate_HandsTheBytesAndTheNameToTheBackend(t *testing.T) {
	backend := &fakeBackend{text: "Buy milk."}

	got, err := app.NewDictator(backend).Dictate(context.Background(), strings.NewReader("audio"), "note.m4a", progress.Nop{})
	if err != nil {
		t.Fatalf("Dictate() error = %v, want nil", err)
	}
	if got != "Buy milk." {
		t.Errorf("Dictate() = %q, want the backend's text", got)
	}
	if backend.gotBytes != "audio" {
		t.Errorf("backend saw %q, want the bytes unmodified", backend.gotBytes)
	}
	if backend.gotName != "note.m4a" {
		t.Errorf("backend saw filename %q, want %q", backend.gotName, "note.m4a")
	}
}

// A nil reporter is what the chat binding passes: there is no terminal line
// of dots in a chat, and a backend that dereferenced nil would fail on the
// surface that cannot see the failure coming.
func TestDictate_ANilReporterIsDiscardedRatherThanPassedOn(t *testing.T) {
	backend := &fakeBackend{text: "words"}

	if _, err := app.NewDictator(backend).Dictate(context.Background(), strings.NewReader("audio"), "voice.ogg", nil); err != nil {
		t.Fatalf("Dictate() error = %v, want nil", err)
	}
	if backend.reporter == nil {
		t.Error("backend was handed a nil reporter; it must never have to check")
	}
}

func TestDictate_NamesTheFileInTheError(t *testing.T) {
	wrapped := errors.New("provider said no")
	backend := &fakeBackend{err: wrapped}

	_, err := app.NewDictator(backend).Dictate(context.Background(), strings.NewReader("audio"), "note.m4a", nil)
	if !errors.Is(err, wrapped) {
		t.Fatalf("Dictate() error = %v, want it to wrap the backend's", err)
	}
	if !strings.Contains(err.Error(), "note.m4a") {
		t.Errorf("Dictate() error = %v, want it to name the file", err)
	}
}
