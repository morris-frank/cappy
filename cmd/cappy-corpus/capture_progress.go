package main

import (
	"fmt"
	"io"
	"time"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// captureProgress renders a capture while it runs.
//
// One type for the HubSpot conversations inbox and Slack's channels. A portal's
// inbox is thousands of small requests, so the sweep alone takes minutes and
// says nothing on its own. It is a spinner and two labels rather than
// platform/progress' Sweep port: that port reports per *account*, and neither
// an inbox nor a channel is one — reporting a thread id as a UPN would put
// this source's vocabulary into a port built to hold none.
//
// Everything here goes to stderr.
type captureProgress struct {
	spinner *theme.Spinner
	out     io.Writer
	lines   theme.Components
	verbose bool
}

func newCaptureProgress(w io.Writer, verbose bool) *captureProgress {
	return &captureProgress{
		spinner: theme.NewSpinner(w, "cappy-corpus"),
		out:     theme.NewWriter(w),
		lines:   theme.CLIAt("cappy-corpus", theme.Appearance{}, theme.PlainWords(), theme.TerminalProfile()),
		verbose: verbose,
	}
}

// phase announces a step that has no per-item progress of its own.
func (p *captureProgress) phase(label string) {
	if p.verbose {
		// A spinner and a stream of lines fight over the same line of the
		// terminal, so verbose mode is lines only.
		p.line(label)
		return
	}
	p.spinner.Start(label)
	p.spinner.Label(label)
}

// storing names the message the loop is about to take custody of, before it
// does. Announced before rather than after, so the last line printed is the one
// that is stuck.
func (p *captureProgress) storing(n, total int, locator string) {
	label := fmt.Sprintf("storing %d/%d messages: %s", n, total, locator)
	if p.verbose {
		p.line(label)
		return
	}
	p.spinner.LabelSince(label, time.Now())
}

func (p *captureProgress) stop() { p.spinner.Stop() }

func (p *captureProgress) line(message string) {
	cli.Writef(p.out, "%s\n", p.lines.Note("cappy-corpus", message))
}
