package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

type stubDigest struct {
	record agentrun.DigestRecord
	err    error
}

func (s stubDigest) TaskDigest(context.Context) (agentrun.DigestRecord, error) {
	return s.record, s.err
}

// The summary card draws the finished tasks' recap marked as the inference
// it is, with its age; a record nobody could read is a question mark and
// none composed says so — never a blank card — at a narrow and a wide
// terminal alike.
func TestTheSummaryCardDrawsTheFinishedRecapMarkedInferred(t *testing.T) {
	t.Parallel()
	composed := agentrun.DigestRecord{
		ComposedAt: now.Add(-12 * time.Minute),
		Finished: agentrun.DigestSection{
			Text: "The cockpit gained a summary card.", Tasks: 2,
			Provenance: provenance.Block{Claim: provenance.Inferred},
		},
	}
	for _, c := range []struct {
		name   string
		digest stubDigest
		want   []string
	}{
		{"composed", stubDigest{record: composed}, []string{"summary", "inferred · 12m ago", "The cockpit gained a summary card."}},
		{"unreadable", stubDigest{err: errors.New("Digest: unexpected end of JSON input")}, []string{"summary", "?", "could not be read"}},
		{"none composed", stubDigest{}, []string{"summary", "no summary yet"}},
	} {
		for _, width := range []int{50, 140} {
			got := cardOf(t, cockpitBoard(t, width, 48, append(loopReadings(), WithDigest(c.digest))...), "summary")
			for _, want := range c.want {
				if !strings.Contains(got, want) {
					t.Errorf("%s at %d: the summary card does not say %q:\n%s", c.name, width, want, got)
				}
			}
			if c.name != "composed" && strings.Contains(got, "inferred") {
				t.Errorf("%s at %d: nothing inferred is drawn, yet it is marked so:\n%s", c.name, width, got)
			}
		}
	}
}

// loopReadings is every port the task-loop and quota cards read, answered:
// a boost with forty minutes left, two lanes in LAUNCH, an orchestrator pass
// an hour ago and three ended lanes, one failed.
func loopReadings() []Option {
	ran := func(ago, took time.Duration, failed bool, pass string) Launch {
		end := now.Add(-ago)
		return Launch{StartedAt: end.Add(-took), FinishedAt: end, Failed: failed, LoopPass: pass}
	}
	return []Option{
		WithBurn(stubBurn{reading: BurnReading{
			Known: true, Ratio: 1.4, PacingKnown: true,
			Pacing: LoopPacing{Boosted: 40 * time.Minute, BoostAgents: 3},
		}}),
		WithPacingDoor(&stubDoor{}),
		WithLoopFiles(stubLoopFiles{upcoming: []Upcoming{
			{Branch: "feat/a", Lane: "A"}, {Branch: "feat/a2", Lane: "A"}, {Branch: "feat/b", Lane: "B"},
		}}),
		WithLaunches(stubLaunches{rows: []Launch{
			ran(10*time.Minute, 25*time.Minute, false, ""),
			ran(time.Hour, 3*time.Minute, false, "work-orchestrator"),
			ran(2*time.Hour, 50*time.Minute, true, ""),
			ran(3*time.Hour, 12*time.Minute, false, ""),
		}}),
		WithQuota(&stubQuota{board: quotaFixture}),
		WithGlyphs(theme.PlainWords()),
	}
}

// cardOf is the frame's lines from the card titled title to its bottom edge,
// stripped; a card beside it on the same rows comes along.
func cardOf(t *testing.T, m *Model, title string) string {
	t.Helper()
	lines := strings.Split(ansi.Strip(frame(m)), "\n")
	for i, l := range lines {
		at := strings.Index(l, "╭─ "+title)
		if at < 0 {
			continue
		}
		col := len([]rune(l[:at]))
		var out []string
		for _, below := range lines[i:] {
			out = append(out, below)
			if r := []rune(below); col < len(r) && r[col] == '╰' {
				break
			}
		}
		return strings.Join(out, "\n")
	}
	t.Fatalf("no card titled %q:\n%s", title, ansi.Strip(frame(m)))
	return ""
}

// The task-loop card is first and draws the loop from the readings the board
// already takes: the library by state, the lanes in LAUNCH, the boost and
// when it ends, the burn's dots and number, the last plan, a histogram of
// what the run log's launches took, the boost and hold switches u flips, and
// the wave's outcomes, a loop pass not among them — at a narrow and a wide
// terminal alike.
func TestTheTaskLoopCardDrawsTheLoopFromTheBoardsReadings(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 140} {
		m := cockpitBoard(t, width, 48, loopReadings()...)
		got := cardOf(t, m, "task loop")
		for _, want := range []string{
			"1 saved · 1 running · 1 done", "lanes", "2 in LAUNCH",
			"boost", "on until 09:40", "hold", "off", "u",
			"burn", "1.4×", "plan", "08:00",
			"runs", "4 ended", "wave", "2 ok · 1 failed",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("at %d the task-loop card does not say %q:\n%s", width, want, got)
			}
		}
	}
}

// The burn's sparkline is the burn readings this board has taken, oldest
// first: one reading is a number and no line, and each further one a dot.
func TestTheBurnSparklineIsTheReadingsThisBoardTook(t *testing.T) {
	t.Parallel()
	m := cockpitBoard(t, 140, 48, loopReadings()...)
	if len(m.burnSeen) != 1 {
		t.Fatalf("one read kept %d burn readings", len(m.burnSeen))
	}
	for _, r := range []float64{0.8, 1.1, 2.0} {
		m.Update(burnMsg{reading: BurnReading{Known: true, Ratio: r}})
	}
	got := cardOf(t, m, "task loop")
	if !strings.Contains(got, "2.0×") || !strings.ContainsAny(got, "⡀⣀⣠⣤⣴⣶⣾⣿⢀⢠⢰⢸⡄⡆⡇⣄⣆⣇") {
		t.Errorf("the burn is not dots and its last number:\n%s", got)
	}
}

// An unread reading on the task-loop card is a question mark, never zero: no
// lanes, burn, plan, runs, wave or switch is drawn as an empty loop.
func TestAnUnreadTaskLoopReadingIsAQuestionMark(t *testing.T) {
	t.Parallel()
	m := New(stubSource{}, WithBoard(fixture()), WithClock(func() time.Time { return now }), WithSize(140, 48),
		WithTaskStates(stubTaskStates{}), WithLoop(stubLoop{}), WithGlyphs(theme.PlainWords()))
	got := cardOf(t, m, "task loop")
	for _, label := range []string{"lanes", "boost", "hold", "burn", "plan", "runs", "wave"} {
		var line string
		for _, l := range strings.Split(got, "\n") {
			if strings.Contains(l, "│ "+label+" ") {
				line = l
			}
		}
		if !strings.Contains(line, "?") {
			t.Errorf("unread %s is not a question mark: %q\n%s", label, line, got)
		}
	}
	for _, zero := range []string{"0 in LAUNCH", "0.0×", "0 ended", "0 ok"} {
		if strings.Contains(got, zero) {
			t.Errorf("an unread reading is drawn as %q:\n%s", zero, got)
		}
	}
}

// One repo card replaces the repos and sessions blocks: the local work, what
// needs you ranked, and what is measured running, under one title.
func TestOneRepoCardReplacesTheReposAndSessionsBlocks(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 140} {
		m := cockpitBoard(t, width, 48, loopReadings()...)
		got := cardOf(t, m, "repos")
		for _, want := range []string{"6 need you", "dirty unpushed mario", "full-status", "intake-converge", "1 measured running"} {
			if !strings.Contains(got, want) {
				t.Errorf("at %d the repo card does not say %q:\n%s", width, want, got)
			}
		}
		if f := ansi.Strip(frame(m)); strings.Contains(f, "sessions ·") || strings.Contains(f, "╭─ sessions") {
			t.Errorf("at %d a sessions block is still drawn:\n%s", width, f)
		}
	}
}

// The quota card draws each rotation entry's meter as the quota board drew
// it, naming the entry and the window the meter is — an unmeasured entry
// keeps its dots and names none — and none of the details under it.
func TestTheQuotaCardDrawsEachRotationEntrysMeter(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 140} {
		m := cockpitBoard(t, width, 48, loopReadings()...)
		got := cardOf(t, m, "quota")
		for _, want := range []string{"team-a", "████░░░░░░", "40% left of 5h", ".codex", "··········", "unmeasured"} {
			if !strings.Contains(got, want) {
				t.Errorf("at %d the quota card does not say %q:\n%s", width, want, got)
			}
		}
		for _, absent := range []string{"ops@example.com", "old-slot", "claude/default", "resets"} {
			if strings.Contains(got, absent) {
				t.Errorf("at %d the quota card draws %q:\n%s", width, absent, got)
			}
		}
	}
	for _, c := range []struct {
		name string
		opt  Option
		want string
	}{
		{"not wired", WithGlyphs(theme.PlainWords()), "no quota reading is wired"},
		{"failed", WithQuota(&stubQuota{err: errors.New("boom")}), "quota could not be read"},
	} {
		got := cardOf(t, cockpitBoard(t, 140, 48, c.opt), "quota")
		if !strings.Contains(got, c.want) || strings.Contains(got, "░") {
			t.Errorf("%s: the quota card does not say %q:\n%s", c.name, c.want, got)
		}
	}
}

// Every cockpit line fits, with every card read, at narrow and wide widths.
func TestEveryCockpitCardFitsTheTerminal(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 80, 120, 160} {
		for _, height := range []int{18, 32, 48} {
			digest := WithDigest(stubDigest{record: agentrun.DigestRecord{
				ComposedAt: now.Add(-time.Hour),
				Finished:   agentrun.DigestSection{Text: strings.Repeat("a long recap of finished work ", 12), Tasks: 3, Provenance: provenance.Block{Claim: provenance.Inferred}},
			}})
			m := cockpitBoard(t, width, height, append(loopReadings(), digest)...)
			lines := strings.Split(strings.TrimRight(frame(m), "\n"), "\n")
			if len(lines) > height {
				t.Errorf("at %dx%d the cockpit is %d lines tall", width, height, len(lines))
			}
			for _, line := range lines {
				if got := lipgloss.Width(line); got > width {
					t.Errorf("at %dx%d a line is %d wide: %q", width, height, got, ansi.Strip(line))
				}
			}
		}
	}
}
