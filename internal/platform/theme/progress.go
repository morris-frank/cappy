package theme

import (
	"context"
	"io"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Native progress is OSC 9;4, the bar a terminal draws in its own tab or
// taskbar — Ghostty, WezTerm, Windows Terminal, iTerm2 — and silently ignores
// where it has none. It says work is running without a line of the screen,
// which is why it rides beside the spinner and the live line rather than
// replacing them.
//
// A fraction is drawn only from a real counter: done of a total somebody
// counted. Everything else is indeterminate, because a bar that guesses is a
// claim nothing measured.

// NativeProgress is a bubbletea View's ProgressBar for work a program runs:
// indeterminate while it runs, the error state for a failure still on the
// screen, and nil otherwise. Bubbletea resets the bar when the program ends,
// so a program owes nothing on exit.
func NativeProgress(running, failed bool) *tea.ProgressBar {
	switch {
	case running:
		return tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
	case failed:
		return tea.NewProgressBar(tea.ProgressBarError, 100)
	}
	return nil
}

// Progress is native progress outside a bubbletea program. It writes only to
// a terminal — asked of the raw writer, as the spinner asks — so a pipe, a
// file and a test's buffer get nothing at all.
type Progress struct {
	out io.Writer
	on  bool

	mu sync.Mutex
	// last is the sequence standing on the terminal, empty for none; done is
	// set once the context ended, after which nothing is drawn again.
	last    string
	done    bool
	stopped chan struct{}
}

// NewProgress returns native progress on w, cleared when ctx ends: SIGINT
// cancels a command's context, and the bar goes then rather than whenever
// the run finishes unwinding.
func NewProgress(ctx context.Context, w io.Writer) *Progress {
	return newProgress(ctx, w, isTerminal(w))
}

func newProgress(ctx context.Context, w io.Writer, on bool) *Progress {
	p := &Progress{out: w, on: on, stopped: make(chan struct{})}
	context.AfterFunc(ctx, func() {
		defer close(p.stopped)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.clear()
		p.done = true
	})
	return p
}

// Busy is work with no counter.
func (p *Progress) Busy() { p.set(ansi.SetIndeterminateProgressBar) }

// Count is done of total from a real counter; a total of zero is no counter.
func (p *Progress) Count(done, total int) {
	if total <= 0 {
		p.Busy()
		return
	}
	p.set(ansi.SetProgressBar(min(100, max(0, done*100/total))))
}

// Clear takes the bar back. Every run ends in it, succeeded or failed: the
// process is about to exit, and an error bar left set would outlive it in the
// tab, saying something about a run nobody is looking at any more.
func (p *Progress) Clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clear()
}

func (p *Progress) set(seq string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.on || p.done || seq == p.last {
		return
	}
	p.last = seq
	_, _ = io.WriteString(p.out, seq)
}

// clear is Clear with the lock held. A bar never shown is not reset, so a
// run that drew nothing writes nothing.
func (p *Progress) clear() {
	if p.last == "" {
		return
	}
	p.last = ""
	_, _ = io.WriteString(p.out, ansi.ResetProgressBar)
}
