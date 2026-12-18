package main

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// meetingsProgress renders a refresh while it runs.
//
// It exists because a real tenant takes minutes: reading 38 organizers means
// several hundred Graph pages, and until this the command printed nothing at
// all until it was done. Silence and a hang look identical.
//
// This is the only part of the meetings path that knows a terminal exists. The
// port it satisfies is platform's and says only what happened, so nothing under
// internal/ had to learn about spinners, writers or verbosity — and because both
// sweeps report through that one port, this value is handed to each of them
// directly rather than to a wrapper standing in for one of them.
//
// Everything here goes to stderr: stdout carries the published paths.
//
// The live line names how far the sweeps have got, what they found and how
// many accounts failed, and is taken back when the run ends, leaving only the
// summary's funnel. Per-account rows printed afterwards were the same run
// described twice, the second time too late to act on, and on a real tenant
// sixty-odd lines between the operator and the summary. What they carried has
// three readers: -v says a failure or skip as it happens, the --json envelope
// carries every account, and every failure is one ERROR record whatever the
// profile.
type meetingsProgress struct {
	spinner *theme.Spinner
	// native is the terminal's own bar: accounts read of accounts counted
	// while the sweeps run, artifacts fetched of artifacts found after, and
	// indeterminate for a phase that counts nothing. Taken back by stop, which
	// every run defers — SIGINT included, since it ends the run's context.
	native  *theme.Progress
	out     io.Writer
	lines   theme.Components
	glyphs  theme.Glyphs
	verbose bool

	// mu guards the counters. Organizers are read concurrently, so this is
	// written from several goroutines at once.
	mu        sync.Mutex
	total     int
	read      int
	artifacts int
	failed    int
}

func newMeetingsProgress(w io.Writer, verbose bool, glyphs theme.Glyphs) *meetingsProgress {
	return &meetingsProgress{
		spinner: theme.NewSpinner(w, "cappy-corpus"),
		native:  theme.NewProgress(context.Background(), w),
		out:     theme.NewWriter(w),
		lines:   theme.CLIAt("cappy-corpus", theme.Appearance{}, theme.PlainWords(), theme.TerminalProfile()),
		glyphs:  glyphs,
		verbose: verbose,
	}
}

// count is done of total on both of the run's bars: the terminal's native
// one and theme's line progress at the head of the live line.
func (p *meetingsProgress) count(done, total int) {
	p.native.Count(done, total)
	p.spinner.Count(done, total)
}

// phase announces a step that has no per-item progress of its own.
func (p *meetingsProgress) phase(label string) {
	p.native.Busy()
	p.spinner.Count(0, 0)
	if p.verbose {
		// A spinner and a stream of lines fight over the same line of the
		// terminal, so verbose mode is lines only.
		p.line(label)
		return
	}
	p.spinner.Start(label)
	p.spinner.Label(label)
}

func (p *meetingsProgress) stop() {
	p.spinner.Stop()
	p.native.Clear()
}

// Accounts is progress.Sweep: a sweep now knows how much work it has.
//
// Added rather than assigned, because a run makes two sweeps over the same
// accounts — the Teams collections, then the drives — and the second one
// resetting the total would show the indicator counting backwards.
func (p *meetingsProgress) Accounts(total int) {
	p.mu.Lock()
	p.total += total
	running, read := p.total, p.read
	p.mu.Unlock()
	p.count(read, running)

	if p.verbose {
		p.line(fmt.Sprintf("reading %d accounts", total))
		return
	}
	p.spinner.Label(fmt.Sprintf("reading 0/%d accounts", running))
}

// AccountRead is progress.Sweep: one account is done. Both sweeps arrive here,
// which is the whole point of the port being platform's rather than each
// connector's own — this used to be a private helper two typed methods called,
// because the two ports could not name the same parameter type.
func (p *meetingsProgress) AccountRead(account progress.Account) {
	p.mu.Lock()
	p.read++
	p.artifacts += account.Found
	if account.Status == progress.StatusFailed {
		p.failed++
	}
	read, total, artifacts, failed := p.read, p.total, p.artifacts, p.failed
	p.mu.Unlock()
	p.count(read, total)

	if !p.verbose {
		p.spinner.Label(sweepLabel(read, total, artifacts, failed))
		return
	}

	// Verbose names the account and what it held. A failure is worth seeing as
	// it happens rather than in the summary, because it is the thing an
	// operator running with -v is usually looking for.
	detail := fmt.Sprintf("%d artifacts", account.Found)
	if account.Status != progress.StatusOK {
		detail = fmt.Sprintf("%s: %s", account.Status, account.Reason)
	}
	p.line(fmt.Sprintf("[%d/%d] %s — %s", read, total, account.UPN, detail))
}

// sweepLabel is the one line a non-verbose run is read by while both sweeps
// run. A function rather than a Sprintf at the call site because it is the
// whole of what replaced the per-account rows, and the spinner only reaches a
// terminal — there is nowhere else to assert what it says.
//
// The failure count is absent at zero for the summary's reason: a clean sweep
// has nothing to say about failure. Present, it is what a non-verbose run now
// learns while the sweep is still running, where the rows it replaced were
// printed after the last account had already been read.
func sweepLabel(read, total, artifacts, failed int) string {
	label := fmt.Sprintf("reading %d/%d accounts, %d artifacts found", read, total, artifacts)
	if failed > 0 {
		label = fmt.Sprintf("%s, %d failed", label, failed)
	}
	return label
}

// fetching names the artifact the loop is about to pull, before it pulls it.
// Not part of the sweep port: fetching happens in the composition
// root, after discovery has handed back what there is.
//
// Announced before rather than after, because the artifact worth naming is the
// one that has not finished. A recording is hundreds of megabytes over a link
// cappy does not control, so "fetching 2/99" can stand for minutes; on a
// terminal the spinner counts the seconds this one has been going, and in a log
// the last line printed is the one that is stuck.
func (p *meetingsProgress) fetching(n, total int, upn string, artifact discovered) {
	// n is the one about to be fetched, so n-1 are done.
	p.count(n-1, total)
	// No parentheses around the id: the spinner appends the elapsed time in its
	// own pair, and two of them in a row read as one nested in the other.
	//
	// The source and the kind are the two categories on this line — the same
	// six answers on every fetch — so they are drawn in theme's vocabulary
	// rather than spelled out: what differs between two of these lines is the
	// account and the id, and ten columns of "onedrive recording" is what was
	// pushing them off the end of a narrow pane.
	label := fmt.Sprintf("fetching %d/%d artifacts: %s %s for %s %s",
		n, total,
		// The source in its own ink: the same brand this fetch line names is
		// the one the browser's column draws, and one vocabulary means one
		// colour for it too.
		theme.Brand(string(artifact.sourceKind)).Render(p.glyphs.Source(string(artifact.sourceKind))),
		p.glyphs.FileKind(artifact.kind),
		upn, tail(artifact.locator))

	if p.verbose {
		p.line(label)
		return
	}
	// Since this artifact rather than since the phase: cheap artifacts first
	// means the recordings are last, and one of them can hold the line for
	// minutes. The seconds this fetch has been going are the difference between
	// a slow fetch and a hang.
	p.spinner.LabelSince(label, time.Now())
}

// holding names the meeting a pull is about to take custody of, before it
// does, for fetching's reason: the last line printed is the one that is stuck.
// The id whole, unlike a Graph locator's tail: a Jamie id is short and all of it
// differs.
// A pull that lists meetings rather than accounts reports here and through
// phase, never through the sweep port, whose unit is an account.
func (p *meetingsProgress) holding(n, total int, source intakedomain.SourceKind, id string) {
	p.count(n-1, total)
	label := fmt.Sprintf("holding %d/%d meetings: %s %s",
		n, total, theme.Brand(string(source)).Render(p.glyphs.Source(string(source))), id)
	if p.verbose {
		p.line(label)
		return
	}
	p.spinner.LabelSince(label, time.Now())
}

// tail shortens a Graph artifact id for a human. The whole id is two hundred
// characters of base64 whose leading half is identical for every transcript in
// the tenant, so a prefix identifies nothing and the full thing wraps the
// terminal. What differs is at the end.
func tail(locator string) string {
	const keep = 12
	if len(locator) <= keep {
		return locator
	}
	return "…" + locator[len(locator)-keep:]
}

func (p *meetingsProgress) line(message string) {
	cli.Writef(p.out, "%s\n", p.lines.Note("cappy-corpus", message))
}
