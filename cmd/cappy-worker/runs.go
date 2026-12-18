package main

import (
	"context"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

// defaultRunLimit is how much of the log a bare `cappy-worker account runs` shows. The store is
// append-only and never pruned, so an unbounded default would grow into a
// screenful of scrollback for the one question this command usually answers —
// "what did I just run, and did it work".
const defaultRunLimit = 20

// newRunsCmd is the run log's first reader. Every recording command has written
// runs since the run store landed, and internal/runlog/app.Finder has been
// tested against them, but nothing outside a test ever read one back: records
// accumulated in a directory no command opened. That is why `cappy-corpus ingest`
// looked like it did nothing — it recorded provenance no surface could show.
func newRunsCmd() *cobra.Command {
	var (
		tool  string
		hash  string
		limit int
	)

	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "account-runs")
	cmd.Long = "List what cappy has run, newest first.\n\n" +
		"With --hash, walk the artifact graph around one content hash instead: " +
		"which run produced those bytes, and which runs have read them since."
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if limit < 0 {
			return cli.InvalidInvocation(cmd, "--limit cannot be negative")
		}
		return runs(cmd.Context(), runsOptions{tool: tool, hash: hash, limit: limit}, cmd.OutOrStdout())
	}

	// --tool takes either the recorded name or its leaf, because the recorded
	// name is "mario meetings" while the thing an operator has in mind is
	// "meetings" — and the retired one-off importer left records with no
	// "mario " prefix at all, so neither form can be assumed.
	cmd.Flags().StringVar(&tool, "tool", "", `only runs of one capability ("meetings" or "mario meetings")`)
	cmd.Flags().StringVar(&hash, "hash", "", "show the runs that produced and that read one content hash")
	cmd.Flags().IntVar(&limit, "limit", defaultRunLimit, "how many runs to print; 0 prints all")
	return cmd
}

type runsOptions struct {
	tool  string
	hash  string
	limit int
}

// runs reads the store through the adapter rather than through a new
// application use case: listing, reversing and truncating a log are
// presentation, and there is no invariant here for an app layer to hold. The
// hash question is different — it is a graph traversal with a rule about which
// side of a run an edge sits on — so that one goes through Finder, which
// already owns it and already has tests.
func runs(ctx context.Context, opts runsOptions, stdout io.Writer) error {
	store, err := dataStore()
	if err != nil {
		return err
	}
	reader := runstore.New(store)
	out := theme.NewWriter(stdout)
	lines := cliLines(ctx, stdout).WithGlyphs(theme.GlyphsFrom(ctx))

	if opts.hash != "" {
		return runsForHash(ctx, runlogapp.NewFinder(reader), opts, out, lines)
	}

	recorded, err := reader.ListRuns(ctx)
	if err != nil {
		return err
	}
	selected := selectRuns(recorded, opts)

	if len(selected) == 0 {
		// Where cappy looked is part of the answer, not decoration: the store is
		// the data directory locally and a bucket when CAPPY_GCS_BUCKET is set,
		// so "nothing here" is only meaningful alongside which "here" was read.
		cli.Writef(out, "%s\n", lines.Muted(emptyReason(opts)+" in "+store.Location("runs")))
		return nil
	}

	renderRuns(out, lines, "", selected)
	return nil
}

// runsForHash answers the two questions the run log exists for, in the order a
// human asks them: where did these bytes come from, and what has been done with
// them since.
//
// It pays for two full scans of the store, one per direction. That is Finder's
// documented cost and it stays acceptable for the same reason: the whole dataset
// of a personal toolbox is what ListRuns already returns.
func runsForHash(ctx context.Context, finder *runlogapp.Finder, opts runsOptions, out io.Writer, lines theme.Components) error {
	producers, err := finder.FindProducers(ctx, opts.hash)
	if err != nil {
		return err
	}
	consumers, err := finder.FindConsumers(ctx, opts.hash)
	if err != nil {
		return err
	}
	producers, consumers = narrowToTool(producers, opts.tool), narrowToTool(consumers, opts.tool)

	if len(producers) == 0 && len(consumers) == 0 {
		cli.Writef(out, "%s\n", lines.Muted("no run references "+opts.hash))
		return nil
	}

	cli.Writef(out, "%s\n", lines.Heading("produced by"))
	if len(producers) == 0 {
		// Not the same as an empty result: bytes cappy only ever read — an
		// ingested recording, say — legitimately have no producing run, and
		// saying so is more useful than printing nothing under a heading.
		cli.Writef(out, "%s\n", lines.Muted("  nothing — these bytes were not written by mario"))
	}
	renderRuns(out, lines, "  ", producers)

	cli.Writef(out, "\n%s\n", lines.Heading("read by"))
	if len(consumers) == 0 {
		cli.Writef(out, "%s\n", lines.Muted("  nothing yet"))
	}
	renderRuns(out, lines, "  ", consumers)
	return nil
}

// selectRuns narrows by tool, reverses, then truncates. Newest-first is the
// reversal: ListRuns sorts by RunID, and a RunID is a UUIDv7 whose leading bits
// are a timestamp, so ascending id order is chronological order. The limit
// applies after the filter so `--tool speak --limit 5` means five speak runs
// and not "whichever speak runs are among the five most recent".
func selectRuns(recorded []domain.Run, opts runsOptions) []domain.Run {
	matched := narrowToTool(recorded, opts.tool)

	reversed := make([]domain.Run, 0, len(matched))
	for i := len(matched) - 1; i >= 0; i-- {
		reversed = append(reversed, matched[i])
	}
	if opts.limit > 0 && len(reversed) > opts.limit {
		reversed = reversed[:opts.limit]
	}
	return reversed
}

func narrowToTool(recorded []domain.Run, tool string) []domain.Run {
	if tool == "" {
		return recorded
	}
	matched := make([]domain.Run, 0, len(recorded))
	for _, run := range recorded {
		if run.Tool == tool || run.Tool == "mario "+tool {
			matched = append(matched, run)
		}
	}
	return matched
}

// emptyReason distinguishes "mario has never recorded anything" from "nothing
// matched what you asked for". Collapsing the two would let a typo in --tool
// read as an empty run log.
func emptyReason(opts runsOptions) string {
	if opts.tool != "" {
		return "no runs recorded for " + opts.tool
	}
	return "no runs recorded"
}

// renderRuns prints one line per run: when it started, whether it worked, how
// long it took, and what was invoked.
//
// It does not print run ids. Nothing today reads a run by id — there is no
// `cappy-worker account runs <id>` — and a 36-character identifier no command accepts is
// decoration in every line. A detail view, or a --json output, brings the
// column with it.
func renderRuns(out io.Writer, lines theme.Components, indent string, recorded []domain.Run) {
	rows := make([][]theme.Cell, len(recorded))
	for i, run := range recorded {
		rows[i] = []theme.Cell{
			{Text: indent + run.StartedAt.UTC().Format(time.RFC3339), Tone: theme.CellMuted},
			statusCell(lines.Glyphs(), run),
			{Text: elapsed(run), Tone: theme.CellMuted, Right: true},
			{Text: run.Invocation.Summary + triggerNote(run) + failureNote(run)},
		}
	}
	for _, record := range lines.Records(rows, false) {
		cli.Writef(out, "%s\n", record)
	}
}

// statusCell is runlog's word for the run, under its mark where the font has
// one, in the positive tone where it worked and the negative where not.
func statusCell(glyphs theme.Glyphs, run domain.Run) theme.Cell {
	word := runlogapp.StatusWord(string(run.Status))
	if word == runlogapp.WordOK {
		return theme.Cell{Text: glyphs.Status(word), Tone: theme.CellPositive}
	}
	return theme.Cell{Text: glyphs.Status(word), Tone: theme.CellNegative}
}

// triggerNote appends what started a work-loop pass. A pass recorded before
// the field existed says unknown, never manual; a run that is no pass says
// nothing, having no trigger to lack.
func triggerNote(run domain.Run) string {
	if run.Trigger == "" && loopPassOf(run.Launch) == "" {
		return ""
	}
	return "  trigger " + run.Trigger.Word()
}

// failureNote appends the failure's own code, which is the difference between
// "it failed" and "it failed because it could not read the file".
func failureNote(run domain.Run) string {
	if run.Error == nil || run.Error.Code == "" {
		return ""
	}
	return "  (" + run.Error.Code + ")"
}

// elapsed reports how long a run took, rounded to whatever precision is
// legible at its scale. A run whose record has no finish after its start —
// which NewRun rejects, so only a hand-edited store produces one — reports
// nothing rather than a negative duration.
//
// The sub-millisecond case is not hypothetical: hashing a small file is
// genuinely faster than that, and rounding it to "0s" reads as a run that never
// happened.
func elapsed(run domain.Run) string {
	if run.FinishedAt.Before(run.StartedAt) {
		return ""
	}
	took := run.FinishedAt.Sub(run.StartedAt)
	switch {
	case took < time.Millisecond:
		return took.Round(time.Microsecond).String()
	case took < time.Second:
		return took.Round(time.Millisecond).String()
	default:
		return took.Round(100 * time.Millisecond).String()
	}
}
