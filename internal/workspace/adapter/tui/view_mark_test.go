package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

func markedModel(t *testing.T) *Model {
	t.Helper()
	m := newModel(t, 100, 32)
	WithMark(testMark(t))(m)
	return m
}

func testMark(t *testing.T) *theme.MarkLoop {
	t.Helper()
	scheme, _ := theme.For("cappy-worker", theme.Appearance{})
	loop, err := theme.NewMarkLoop([]theme.MarkFrame{
		{Lines: []string{"╭─╮ ✦", "│●│", "╰┬╯"}},
		{Lines: []string{"╭─╮ ✧", "│˘│", "╰╷╯"}},
	}, nil, scheme.Roles.Ink)
	if err != nil {
		t.Fatal(err)
	}
	return loop
}

// TestAMarkedHeaderIsTheMarksHeightAndTheSummarySitsBelowIt: the title rides
// beside the mark, the tab bar sits a row under the mark, and the summary is
// the controls row under the tab bar.
func TestAMarkedHeaderIsTheMarksHeightAndTheSummarySitsBelowIt(t *testing.T) {
	t.Parallel()
	m := markedModel(t)
	lines := strings.Split(frame(m), "\n")

	if !strings.HasPrefix(lines[0], "╭─╮ ✦") || !strings.Contains(lines[0], "Cappy-worker") {
		t.Fatalf("header = %q, want the mark with the title beside its first row", lines[:3])
	}
	if got := m.summaryLine(); got != m.tabLine()+2 {
		t.Errorf("summaryLine = %d, want the controls row under the tab bar", got)
	}
	if got := m.tabLine(); got != 4 {
		t.Errorf("tabLine = %d, want a row under a three-row mark", got)
	}
	if !strings.Contains(lines[m.summaryLine()], "repos") {
		t.Errorf("row %d = %q, want the summary", m.summaryLine(), lines[m.summaryLine()])
	}
	if got := len(strings.Split(strings.TrimSuffix(frame(m), "\n"), "\n")); got != 32 {
		t.Errorf("frame is %d rows, want the terminal's 32", got)
	}
	for i, line := range lines {
		if w := theme.Cells(line); w > 100 {
			t.Errorf("line %d is %d cells, wider than the terminal: %q", i, w, line)
		}
	}
}

// TestTheHeaderMarkMovesOnlyOnItsOwnTick: a frame rendered without the
// program — --frame, a pipe — is one static phase, and only the mark's tick,
// which only Init starts, turns it over.
func TestTheHeaderMarkMovesOnlyOnItsOwnTick(t *testing.T) {
	t.Parallel()
	m := markedModel(t)
	still := frame(m)

	m.Update(frameTickMsg(now))
	if got := frame(m); strings.Split(got, "\n")[0] != strings.Split(still, "\n")[0] {
		t.Errorf("the repaint tick moved the mark: %q", strings.Split(got, "\n")[0])
	}

	m.Update(markTickMsg(now.Add(time.Second / 6)))
	if got := strings.Split(frame(m), "\n")[0]; !strings.HasPrefix(got, "╭─╮ ✧") {
		t.Errorf("header after a mark tick = %q, want the second frame", got)
	}
}

// TestABoardWithNoMarkKeepsItsTwoLineHeader: with no mark the header is the
// title and the indicators under it, and the tab bar a row below.
func TestABoardWithNoMarkKeepsItsTwoLineHeader(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	if got := m.summaryLine(); got != 5 {
		t.Errorf("summaryLine = %d, want 5, under the tab bar", got)
	}
	if got := m.tabLine(); got != 3 {
		t.Errorf("tabLine = %d, want 3", got)
	}
}
