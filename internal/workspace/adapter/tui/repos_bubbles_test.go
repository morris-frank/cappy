package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The repos list is theme's: the selected row is marked by the one
// selection bar, which still reads with colour stripped.
func TestTheReposListMarksTheSelectionWithThemesBar(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	_, y := cellOf(t, m, "full-status")
	if line := ansi.Strip(strings.Split(frame(m), "\n")[y]); !strings.HasPrefix(line, theme.SelectionBar) {
		t.Errorf("the selected row = %q, want theme's selection bar first", line)
	}
	if strings.Contains(frame(m), "▸") {
		t.Errorf("the old cursor is still drawn:\n%s", frame(m))
	}
}

// A band's count in the legend is its number beside the band's mark or
// word, in theme's heading treatment and not a counter pill, and a click on it
// still narrows the board.
func TestTheLegendCountsArePlainNumbers(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	summary := strings.Split(frame(m), "\n")[m.summaryLine()]
	if !strings.Contains(summary, "blocked 1") {
		t.Errorf("the legend has no %q count: %q", "blocked 1", summary)
	}
	if pill := ansi.Strip(m.parts.Counter(1, theme.CounterNeutral).View); strings.Contains(summary, pill) {
		t.Errorf("the legend still draws %q, a counter pill: %q", pill, summary)
	}
	if !strings.Contains(m.summary(100), m.parts.Heading("1")) {
		t.Errorf("the legend's count is not theme's heading treatment: %q", m.summary(100))
	}
	click(m, chipColumn(t, m, "blocked"), m.summaryLine())
	if m.view.filter != filterForBand(domain.BandBlocked) {
		t.Errorf("a click on the blocked count left the filter at %s", m.view.filter)
	}
}

// The pull request is theme's link to its page, and a command theme's
// button; a badge the line has no room for is not drawn in part.
func TestThePaneBadgesAreThemesLinksAndButtons(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	selectBranch(t, m, "meetings-index")
	link := m.parts.Link("https://github.com/morris-frank/cappy/pull/218", m.glyphs.Badge("pull-request", "PR #218")).View
	if !strings.Contains(m.detail(), link) {
		t.Errorf("the pull request badge is not theme's link:\n%q", m.detail())
	}
	button := m.parts.Button(theme.Button{Label: m.glyphs.Badge("worktree", "cd worktree"), Kind: theme.ButtonText}).View
	if !strings.Contains(m.detail(), button) {
		t.Errorf("the worktree badge is not theme's button:\n%q", m.detail())
	}

	for _, width := range []int{50, 60, 80} {
		m := newModel(t, width, 32)
		key(m, "a")
		selectBranch(t, m, "full-status")
		for _, b := range m.badges() {
			if b.col+b.width > width {
				t.Errorf("at %d columns the %s badge runs to column %d", width, b.label, b.col+b.width)
			}
		}
	}
}

// Where the frame has no room for the pane, the selected row's reasons are
// a hover-card under it, so a narrow terminal still says why a row ranks
// where it does; where the pane is drawn, it says them and no card covers
// the list.
func TestAHoverCardCarriesTheRowsReasonsWhereThePaneCollapses(t *testing.T) {
	t.Parallel()
	reasons := "live · claude running · 7 uncommitted · 3 unpushed"
	narrow := newModel(t, 50, 32)
	_, row := cellOf(t, narrow, "full-status")
	_, card := cellOf(t, narrow, "live · claude")
	if card != row+1 {
		t.Errorf("the card is on row %d, want %d, under the selected row", card, row+1)
	}
	if hit := narrow.screenFrame().Hit(4, card); hit.Region != theme.RegionHover {
		t.Errorf("the reasons are in region %q, want the hover-card", hit.Region)
	}

	wide := newModel(t, 100, 32)
	if !strings.Contains(frame(wide), reasons) {
		t.Errorf("the pane does not give the reasons:\n%s", frame(wide))
	}
	if wide.overlays().Hover != nil {
		t.Error("a hover-card covers the list while the pane says the same")
	}
}

// x, p, v and t ask in theme's modal: the question is drawn over the board,
// the footer keeps its keys, only y goes ahead and any other key is the
// command's decline.
func TestEveryConfirmIsThemesModal(t *testing.T) {
	t.Parallel()
	remover := &stubRemover{}
	m := removable(remover)
	selectBranch(t, m, "object-store")
	key(m, "x")

	x, y := cellOf(t, m, "remove /code/acme-example/mario/.worktrees/object-store?")
	if hit := m.screenFrame().Hit(x, y); hit.Region != theme.RegionModal {
		t.Errorf("the question is in region %q, want the modal", hit.Region)
	}
	if !strings.Contains(frame(m), "y removes it · any other key cancels") {
		t.Errorf("the modal does not say how it is answered:\n%s", frame(m))
	}
	key(m, "n")
	if !m.Declined() || m.confirming.open() || remover.calls != 0 {
		t.Errorf("n: declined %v, open %v, removed %d", m.Declined(), m.confirming.open(), remover.calls)
	}
	if m.overlays().Modal != nil {
		t.Error("the modal outlived its answer")
	}
}

// Every line of every confirm fits the terminal it is read on.
func TestEveryConfirmModalFitsTheTerminal(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 60, 80} {
		m := New(stubSource{}, onRepos, WithBoard(fixture()), WithClock(func() time.Time { return now }),
			WithSize(width, 32), WithWorktreeRemover(&stubRemover{}))
		key(m, "a")
		selectBranch(t, m, "object-store")
		key(m, "x")
		for i, line := range strings.Split(strings.TrimRight(frame(m), "\n"), "\n") {
			if w := theme.Cells(line); w > width {
				t.Errorf("at %d columns line %d is %d wide: %q", width, i, w, line)
			}
		}
	}
}

// The cockpit's sections are theme's section headers, an absence theme's
// empty state, and a local-work mark theme's icon badge.
func TestTheCockpitDrawsOnThemesSections(t *testing.T) {
	t.Parallel()
	m := cockpitBoard(t, 100, 40)
	got := frame(m)
	for _, want := range []string{
		ansi.Strip(m.parts.SectionHeader("repos", "6 need you", "", m.width)),
		ansi.Strip(m.parts.SectionHeader("tasks", "", "", m.width)),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the cockpit has no section header %q:\n%s", want, got)
		}
	}
	if marks := m.localWorkBadges(&m.board.Repos[0]); len(marks) == 0 ||
		marks[0] != m.parts.IconBadge(m.glyphs.StatusMark("dirty"), theme.StatusWarning, theme.FillNone).View {
		t.Errorf("a dirty tree is not theme's icon badge: %q", marks)
	}

	unread := New(stubSource{}, WithClock(func() time.Time { return now }), WithSize(100, 32))
	if want := ansi.Strip(unread.parts.EmptyState(theme.EmptyReading, "the workspace has not been read yet").View); !strings.Contains(frame(unread), want) {
		t.Errorf("an unread workspace is not theme's empty state %q:\n%s", want, frame(unread))
	}
}

// The wheel over the repos list moves its selection, as it does over the
// sessions list.
func TestTheWheelMovesTheReposSelection(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	content := m.geometry().content
	start := m.cursor
	wheel(t, m, content.Min.X+4, content.Min.Y+1, 1)
	if m.cursor <= start || m.rows[m.cursor].kind == rowHeading {
		t.Errorf("a notch down over the list left the cursor on %d, from %d", m.cursor, start)
	}
}
