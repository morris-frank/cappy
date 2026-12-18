package theme

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestNativeProgressWritesNothingToAPipeOrABuffer(t *testing.T) {
	t.Parallel()
	// OSC 9;4 is a control sequence and not prose: in a log it is bytes a
	// reader has to strip, so a destination that is not a terminal gets none.
	var buf bytes.Buffer
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()

	for _, out := range []interface{ Write([]byte) (int, error) }{&buf, w} {
		p := NewProgress(context.Background(), out)
		p.Busy()
		p.Count(3, 7)
		p.Clear()
	}
	_ = w.Close()
	piped := new(bytes.Buffer)
	_, _ = piped.ReadFrom(r)
	if buf.Len() != 0 || piped.Len() != 0 {
		t.Errorf("progress reached a non-terminal: buffer %q, pipe %q", buf.String(), piped.String())
	}
}

func TestNativeProgressIsClearedOnceItWasShown(t *testing.T) {
	t.Parallel()
	// Success and failure end the same way outside a program: the process is
	// about to exit, and a bar left set outlives it in the tab.
	var buf bytes.Buffer
	p := newProgress(context.Background(), &buf, true)
	p.Busy()
	p.Clear()
	p.Clear()
	if got, want := buf.String(), ansi.SetIndeterminateProgressBar+ansi.ResetProgressBar; got != want {
		t.Errorf("wrote %q, want %q", got, want)
	}

	var never bytes.Buffer
	newProgress(context.Background(), &never, true).Clear()
	if never.Len() != 0 {
		t.Errorf("a bar never shown was reset: %q", never.String())
	}
}

func TestNativeProgressIsClearedWhenItsContextIsCancelled(t *testing.T) {
	t.Parallel()
	// SIGINT cancels the command's context; the bar goes with it even where
	// the run is still unwinding.
	var buf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	p := newProgress(ctx, &buf, true)
	p.Count(1, 4)
	cancel()
	p.wait()
	if got := buf.String(); !strings.HasSuffix(got, ansi.ResetProgressBar) {
		t.Errorf("a cancelled run left its bar set: %q", got)
	}
	p.Count(2, 4)
	if got := buf.String(); strings.Count(got, "\x1b]9;4;1;") != 1 {
		t.Errorf("a cancelled run drew its bar again: %q", got)
	}
}

func TestNativeProgressDrawsAFractionOnlyFromACounter(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	p := newProgress(context.Background(), &buf, true)
	p.Count(0, 0)
	p.Count(3, 4)
	p.Count(3, 4)
	p.Count(9, 4)
	want := ansi.SetIndeterminateProgressBar + ansi.SetProgressBar(75) + ansi.SetProgressBar(100)
	if got := buf.String(); got != want {
		t.Errorf("wrote %q, want %q", got, want)
	}
}

func TestProgressBarForAProgramSaysRunningFailedOrNothing(t *testing.T) {
	t.Parallel()
	if NativeProgress(false, false) != nil {
		t.Error("idle work carries a bar")
	}
	if got := NativeProgress(true, true); got.State != tea.ProgressBarIndeterminate {
		t.Errorf("running work is %v, want indeterminate", got.State)
	}
	if got := NativeProgress(false, true); got.State != tea.ProgressBarError {
		t.Errorf("failed work is %v, want the error state", got.State)
	}
}

// wait is for a test: the context's clear has run.
func (p *Progress) wait() { <-p.stopped }
