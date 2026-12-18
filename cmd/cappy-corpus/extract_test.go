package main

import (
	"context"
	"errors"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/okf"
)

// refusingCompleter is a model that is never reached.
type refusingCompleter struct{}

func (refusingCompleter) Complete(context.Context, string, string) (string, error) {
	return "", errors.New("openrouter: 403 refused")
}

type cleaningCompleter struct{ saw *string }

func (cleaningCompleter) Model() string { return "anthropic/claude-haiku-4.5" }

func (c cleaningCompleter) Complete(_ context.Context, _, message string) (string, error) {
	*c.saw = message
	return "# Paper\n\nThe inoculant persisted.\n", nil
}

// projectionBody is a projection's fenced text, failing one that is no note.
func projectionBody(t *testing.T, projection []byte) string {
	t.Helper()
	region, fenced := okf.Region(string(projection))
	if !fenced || okf.Value(string(projection), "marioNote") == "" || okf.Value(string(projection), "type") != "note" {
		t.Fatalf("projection %q is no sealed note", projection)
	}
	return region
}
