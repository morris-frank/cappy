package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	agentrunadapter "github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/adapter/transcript"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// The third kind of claim on this board, and the weakest of the three. The
// subscriptions block is what a vendor said is left; the rotation block is what
// an operator configured; this is cappy counting what has already been spent,
// out of the agent CLI's own transcripts, and comparing it against this
// machine's own trailing median.
//
// It is here rather than under a verb of its own because it answers the same
// question the other two blocks do — what a launch is being paid for, and how
// much room there is — and a second verb would put one question in two places.
// What reads it is the work loop's pacing, which used to compute these four
// numbers in an embedded python3 heredoc over a single hardcoded
// ~/.claude/projects glob: on a machine running the rotation that reported one
// profile's burn and missed the rest, which reads exactly like a quiet
// afternoon.

// burnReading is the burn, or why there is none. The two are kept apart for the
// reason an unreadable quota is kept apart from a spent one: a caller handed
// zero units would pace as though the machine were free.
type burnReading struct {
	Burn agentrundomain.Burn
	Err  error
	// Codex is every codex home's burn together, nil where none is
	// configured. It is a line of its own: codex's tokens are not Claude's
	// units.
	Codex *burnReading
}

func (b burnReading) known() bool { return b.Err == nil && b.Burn.Known() }

// burnRows reads the transcripts under every configured profile directory.
func burnRows(ctx context.Context, getenv func(string) string) burnReading {
	return burnRowsFrom(ctx, getenv, nil)
}

// burnSources are the readers a burn is counted through, kept by a caller
// that reads again so each rescans only the files that moved.
type burnSources struct {
	claude *transcript.Reader
	codex  codexHomesUsage
}

// burnSourcesOf is a kept reader over every configured profile directory and
// codex home.
func burnSourcesOf(getenv func(string) string) *burnSources {
	s := &burnSources{claude: transcriptsOf(getenv)}
	for _, home := range agentrun.CodexHomes(getenv) {
		s.codex = append(s.codex, agentrunadapter.NewCodexUsage(home))
	}
	return s
}

// burnRowsFrom is burnRows through kept, readers kept across readings; nil
// reads afresh.
func burnRowsFrom(ctx context.Context, getenv func(string) string, kept *burnSources) burnReading {
	if kept == nil {
		kept = burnSourcesOf(getenv)
	}
	var codex *burnReading
	if len(kept.codex) > 0 {
		burn, err := agentrun.ReadBurn(ctx, kept.codex, time.Now())
		codex = &burnReading{Burn: burn, Err: err}
	}
	claude := kept.claude
	if claude == nil {
		return burnReading{Err: agentrun.ErrNoTranscriptSource, Codex: codex}
	}
	burn, err := agentrun.ReadBurn(ctx, claude, time.Now())
	return burnReading{Burn: burn, Err: err, Codex: codex}
}

// transcriptsOf is a reader over burnRoots, nil where there are none.
func transcriptsOf(getenv func(string) string) *transcript.Reader {
	roots := burnRoots(getenv)
	if len(roots) == 0 {
		return nil
	}
	return transcript.New(roots...)
}

// codexHomesUsage is the turns under every codex home, one burn: how fast
// this machine spends codex, whichever home paid.
type codexHomesUsage []agentrunadapter.CodexUsage

func (homes codexHomesUsage) Usage(ctx context.Context, since time.Time) ([]agentrundomain.Usage, error) {
	var out []agentrundomain.Usage
	for _, home := range homes {
		usage, err := home.Usage(ctx, since)
		if err != nil {
			return nil, err
		}
		out = append(out, usage...)
	}
	return out, nil
}

// burnRoots is which profile directories hold transcripts to count.
//
// The configured rotation is the whole answer where there is one: those are the
// directories launches actually run under, so their transcripts are the work
// cappy did. Where nothing is configured a launch runs under the ambient login,
// whose transcripts are in the vendor's default directory — so that is what is
// read, and only then. Reading both would double-count a machine whose default
// directory is also a rotation member.
func burnRoots(getenv func(string) string) []string {
	var roots []string
	for _, dir := range filepath.SplitList(getenv(agentrun.EnvClaudeCredentials)) {
		if dir != "" {
			roots = append(roots, dir)
		}
	}
	if len(roots) > 0 {
		return roots
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return []string{filepath.Join(home, ".claude")}
}

// renderBurn draws the block, and draws no bar in it. A meter needs a ceiling
// and nobody knows this account's real one in units, which is exactly why the
// load-bearing line here is a ratio against this machine's own history rather
// than a share of anything.
func renderBurn(out io.Writer, c theme.Components, reading burnReading) {
	cli.Writef(out, "%s\n", c.Heading("burn"))
	rows := claudeBurnRows(reading)
	if len(rows) == 0 {
		// Said rather than drawn as zero: an unconfigured profile directory and
		// a genuinely idle week produce the same count, and only one of them
		// means there is room.
		cli.Writef(out, "%s\n", c.Tone(theme.StatusWarning,
			"no transcripts read; how fast this machine is spending is unknown"))
	}
	if x := reading.Codex; x != nil {
		cell := []theme.Cell{{Text: "codex five hours"}, {Text: "no rollouts read; unknown", Tone: theme.CellWarning}}
		switch {
		case x.known() && x.Burn.MedianFiveHours > 0:
			cell = append(cell[:1], theme.Cell{Text: units(x.Burn.LastFiveHours)}, theme.Cell{Text: fmt.Sprintf("%.2f× its median", x.Burn.Ratio), Tone: theme.CellMuted})
		case x.known():
			cell = append(cell[:1], theme.Cell{Text: units(x.Burn.LastFiveHours)}, theme.Cell{Text: "no comparable stretch yet", Tone: theme.CellMuted})
		}
		rows = append(rows, cell)
	}
	for _, record := range c.Records(rows, false) {
		cli.Writef(out, "%s\n", record)
	}
	cli.Writef(out, "\n")
}

// claudeBurnRows is the block's label and value rows, none where no
// transcript was read.
func claudeBurnRows(reading burnReading) [][]theme.Cell {
	if !reading.known() {
		return nil
	}
	burn := reading.Burn
	rows := [][]theme.Cell{
		{{Text: "last hour"}, {Text: units(burn.LastHour)}},
		{{Text: "last five hours"}, {Text: units(burn.LastFiveHours)}},
		{{Text: "median five"}, {Text: units(burn.MedianFiveHours)}, {Text: "over the last seven days, idle stretches excluded", Tone: theme.CellMuted}},
	}
	if burn.MedianFiveHours <= 0 {
		return append(rows, []theme.Cell{{Text: "vs median"}, {Text: "no comparable stretch yet", Tone: theme.CellMuted}})
	}
	return append(rows, []theme.Cell{{Text: "vs median"}, {Text: fmt.Sprintf("%.2f×", burn.Ratio)}})
}

// units groups a count into threes. These are weighted tokens and comparable to
// each other and to nothing else — no price, because a weighting is not one.
func units(n int64) string {
	digits := fmt.Sprintf("%d", n)
	var grouped strings.Builder
	for i, digit := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(digit)
	}
	return grouped.String()
}

// quotaBurn is the payload half, and it is ABSENT rather than zeroed when
// nothing was read. That absence is the contract the work loop's pacing reads:
// a consumer finding zeros would pace as though the machine were free, and the
// shell's own answer for a missing reading is `budget=unavailable`. An absent
// burn does not make the result partial, since cappy holds no credential for a
// transcript. `loop start batch --budget` reads it.
type quotaBurn struct {
	LastHourUnits       int64 `json:"lastHourUnits"`
	LastFiveHoursUnits  int64 `json:"lastFiveHoursUnits"`
	MedianFiveHourUnits int64 `json:"medianFiveHourUnits"`
	// FiveHourVsMedian is zero where there is no median to compare against,
	// which the human block says out loud and a consumer reads as "no
	// comparison" rather than as an idle desk — the three counts above it are
	// what say whether anything happened.
	FiveHourVsMedian float64 `json:"fiveHourVsMedian"`
}

func burnPayload(reading burnReading) *quotaBurn {
	if !reading.known() {
		return nil
	}
	return &quotaBurn{
		LastHourUnits:       reading.Burn.LastHour,
		LastFiveHoursUnits:  reading.Burn.LastFiveHours,
		MedianFiveHourUnits: reading.Burn.MedianFiveHours,
		FiveHourVsMedian:    round2(reading.Burn.Ratio),
	}
}

func codexBurnPayload(reading burnReading) *quotaBurn {
	if reading.Codex == nil {
		return nil
	}
	return burnPayload(*reading.Codex)
}

// round2 keeps the ratio at the two decimals it is read at. It is rounded in
// the payload rather than only in the rendering because the two must not
// disagree: the pacing decision is made from this number, and a board saying
// 1.42 beside an envelope saying 1.4199999 is one fact described twice.
func round2(ratio float64) float64 {
	return float64(int64(ratio*100+0.5)) / 100
}
