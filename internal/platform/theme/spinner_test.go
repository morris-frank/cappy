package theme_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

func TestSpinnerLogsPhasesRatherThanAnimatingForANonTerminal(t *testing.T) {
	t.Parallel()
	// A buffer is not a terminal, so the output has to stay a log: one line per
	// phase, no escapes, no carriage returns. A run piped into a file is the
	// case this protects.
	var buf bytes.Buffer
	s := theme.NewSpinner(&buf, "cappy-corpus")

	s.Start("reading the tenant")
	// A hundred label updates, because a label carries a counter. If any of them
	// reached the writer, a real run would put a line per artifact into the log.
	for i := 0; i < 100; i++ {
		s.Label("reading organizers")
	}
	s.Start("publishing notes")
	s.Stop()

	got := buf.String()
	if strings.ContainsAny(got, "\r\x1b") {
		t.Errorf("expected no animation for a non-terminal, got %q", got)
	}
	want := "cappy-corpus: reading the tenant\ncappy-corpus: publishing notes\n"
	if got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}

func TestSpinnerStopsWithoutHavingStarted(t *testing.T) {
	t.Parallel()
	// Every command defers Stop, including the paths that fail before the first
	// phase. Stop has to be a no-op there rather than a deadlock on a channel
	// that was never made.
	var buf bytes.Buffer
	theme.NewSpinner(&buf, "cappy-corpus").Stop()

	if buf.Len() != 0 {
		t.Errorf("expected nothing written, got %q", buf.String())
	}
}
