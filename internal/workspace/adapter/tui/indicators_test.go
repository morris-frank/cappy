package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

type stubBurn struct{ reading BurnReading }

func (s stubBurn) Burn(context.Context) (BurnReading, error) { return s.reading, nil }

// indicatorLine is the header's indicators as the frame drew them.
func indicatorLine(t *testing.T, m *Model) string {
	t.Helper()
	box, ok := m.screenFrame().Bounds(theme.RegionIndicators)
	if !ok {
		t.Fatalf("on %s the header drew no indicators:\n%s", m.tabName(), frame(m))
	}
	line := strings.Split(frame(m), "\n")[box.Min.Y]
	return strings.TrimSpace(ansi.Cut(line, box.Min.X, box.Max.X))
}

// Every tab draws the same indicators — live, the tasks to do
// and the loop's pace, in that order, right-aligned on the header's lower
// line — whatever its own badges are, and no tab draws a stats line of its
// own beside them.
func TestEveryTabDrawsTheSameIndicators(t *testing.T) {
	t.Parallel()
	m := tabbedBoard(120, 32)
	WithBurn(stubBurn{reading: BurnReading{Known: true, Ratio: 1.4, PacingKnown: true, Pacing: LoopPacing{Held: time.Hour}}})(m)
	run(t, m, m.readBurn())
	run(t, m, m.refreshLibrary())

	var want string
	for i := range tabs {
		key(m, string(rune('1'+i)))
		got := indicatorLine(t, m)
		box, _ := m.screenFrame().Bounds(theme.RegionIndicators)
		if box.Max.X != m.width {
			t.Errorf("on %s the indicators end at %d, want the right edge %d", m.tabName(), box.Max.X, m.width)
		}
		if title, _ := m.screenFrame().Bounds(theme.RegionTitle); box.Min.Y != title.Min.Y+1 {
			t.Errorf("on %s the indicators are on row %d, want the title's lower line %d", m.tabName(), box.Min.Y, title.Min.Y+1)
		}
		if _, ok := m.screenFrame().Bounds(theme.RegionStats); ok {
			t.Errorf("on %s the header draws a stats line", m.tabName())
		}
		if want == "" {
			want = got
			order := []string{"live", "to do 1", "hold 1.4×"}
			at := -1
			for _, part := range order {
				i := strings.Index(got, part)
				if i <= at {
					t.Fatalf("the indicators %q do not read %q in order", got, order)
				}
				at = i
			}
			continue
		}
		if got != want {
			t.Errorf("on %s the indicators are %q, want every tab's %q", m.tabName(), got, want)
		}
	}
}

// A reading nobody took is drawn unknown: an unread burn or pacing is not
// zero, and an unmeasured session is not idle.
func TestAReadingNobodyTookIsDrawnUnknown(t *testing.T) {
	t.Parallel()
	unmeasured := fixture()
	unmeasured.Repos[0].Branches[1].Agents[0].Live = domain.LivenessUnknown
	skipped := fixture()
	skipped.SetSource(domain.SourceState{Name: domain.SourceAgents, Skipped: true})
	for name, board := range map[string]domain.Board{"an unmeasured session": unmeasured, "the agents source off": skipped} {
		m := New(stubSource{}, WithBoard(board), WithClock(func() time.Time { return now }), WithSize(120, 32))
		got := indicatorLine(t, m)
		for _, want := range []string{"live ?", "to do ?", "unknown ?"} {
			if !strings.Contains(got, want) {
				t.Errorf("with %s the indicators %q do not say %q", name, got, want)
			}
		}
		if strings.Contains(got, "0.0×") || strings.Contains(got, "to do 0") {
			t.Errorf("with %s an unread reading is drawn as zero: %q", name, got)
		}
	}
}

// The loop's pace is one mark and the burn: the mark says a boost, a written
// hold, the quota floor's hold or the clock, the boost winning as Pacing
// says; a window somebody wrote is bold, one measured is not; and either
// reading unread is a question mark.
func TestThePaceIndicatorsMarkSaysTheWindowAndItsWeightWhoWroteIt(t *testing.T) {
	t.Parallel()
	floor := func(m *Model) { m.paced, m.pacing.Floor.Held = true, true }
	for name, tc := range map[string]struct {
		reading BurnReading
		set     func(*Model)
		want    func(*Model) string
	}{
		"held": {
			BurnReading{Known: true, Ratio: 1, PacingKnown: true, Pacing: LoopPacing{Held: time.Hour}},
			nil,
			func(m *Model) string {
				return m.parts.Strong(theme.StatusWarning, "hold") + " " + m.parts.Muted("1.0×")
			},
		},
		"boosted": {
			BurnReading{Known: true, Ratio: 1, PacingKnown: true, Pacing: LoopPacing{Held: time.Hour, Boosted: time.Hour, BoostAgents: 3}},
			nil,
			func(m *Model) string {
				return m.parts.Strong(theme.StatusPositive, "boost") + " " + m.parts.Muted("1.0×")
			},
		},
		"floored": {
			BurnReading{Known: true, Ratio: 1, PacingKnown: true},
			floor,
			func(m *Model) string {
				return m.parts.Tone(theme.StatusWarning, "floor") + " " + m.parts.Muted("1.0×")
			},
		},
		"open": {
			BurnReading{Known: true, Ratio: 1, PacingKnown: true},
			nil,
			func(m *Model) string { return m.parts.Muted("clock") + " " + m.parts.Muted("1.0×") },
		},
		"the pacing unread": {
			BurnReading{Known: true, Ratio: 1},
			nil,
			func(m *Model) string { return m.parts.Faint("unknown") + " " + m.parts.Muted("1.0×") },
		},
		"the burn unread": {
			BurnReading{PacingKnown: true},
			nil,
			func(m *Model) string { return m.parts.Muted("clock") + " " + m.parts.Faint("?") },
		},
	} {
		m := tabbedBoard(120, 32)
		WithBurn(stubBurn{reading: tc.reading})(m)
		run(t, m, m.readBurn())
		if tc.set != nil {
			tc.set(m)
		}
		if got, want := m.paceIndicator(), tc.want(m); got != want {
			t.Errorf("%s: the pace indicator is %q, want %q", name, ansi.Strip(got), ansi.Strip(want))
		}
	}
	m := tabbedBoard(120, 32)
	if m.parts.Strong(theme.StatusWarning, "hold") == m.parts.Tone(theme.StatusWarning, "hold") {
		t.Error("a written hold draws in the weight a measured one does")
	}
}

// A written hold says why it was written where it is lifted: the header
// carries only its mark, and u's question names the reason.
func TestAHoldsReasonIsInTheQuestionThatLiftsIt(t *testing.T) {
	t.Parallel()
	m, _ := pacingBoard(t, LoopPacing{Held: time.Hour, HoldReason: "lunch"})
	if got := indicatorLine(t, m); strings.Contains(got, "lunch") {
		t.Errorf("the indicators %q carry the hold's reason", got)
	}
	m.askToPace()
	if q, _ := m.confirming.ask(); !strings.Contains(q, "lunch") {
		t.Errorf("u asks %q, which does not say why the loop is held", q)
	}
}

// On a narrow terminal the worker tag and the indicators still fold into the
// row rather than overrun it.
func TestTheWorkerTagFitsANarrowTerminal(t *testing.T) {
	t.Parallel()
	m, _ := workerBoard(t, WorkerReading{Active: "local", Next: "hosted", Reach: ReachAnswering, Chat: ChatReading{Known: true}})
	WithSize(50, 24)(m)
	for i := range tabs {
		key(m, string(rune('1'+i)))
		for _, line := range strings.Split(frame(m), "\n") {
			if w := ansi.StringWidth(line); w > m.width {
				t.Errorf("on %s a %d-cell line overruns %d: %q", m.tabName(), w, m.width, ansi.Strip(line))
			}
		}
	}
}
