package tui

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/charmbracelet/x/ansi"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// headerRows is every row above the tab bar.
func headerRows(m *Model) []string {
	return strings.Split(frame(m), "\n")[:m.tabLine()]
}

// The header is theme's: the mark, and beside it "cappy-worker" with the version
// cmd/cappy-worker stamped — the tab bar, not the title, says which tab shows.
func TestTheHeaderIsWorkerAndItsVersionBesideTheMark(t *testing.T) {
	t.Parallel()
	m := markedModel(t)
	WithVersion("v1.2.3")(m)
	rows := headerRows(m)
	if !strings.HasPrefix(rows[0], "╭─╮ ✦") {
		t.Errorf("header = %q, want the mark first", rows)
	}
	title := strings.Join(rows, "\n")
	if !strings.Contains(title, "Cappy-worker v1.2.3") || strings.Contains(title, "· repos") {
		t.Errorf("header = %q, want Cappy-worker and its version, and no tab name", rows)
	}
}

// Source health, the watch's failure and the poll conflict are the header's
// right-aligned status slots, on every tab — not the repos tab's footer.
func TestHealthWatchAndThePollConflictAreTheStatusSlotsOnEveryTab(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 60, 80} {
		m := tabbedBoard(width, 32)
		board := fixture()
		board.SetSource(domain.SourceState{Name: domain.SourceGitHub, Skipped: true})
		WithBoard(board)(m)
		m.rebuild()
		WithWatch(&stubWatch{state: WatchState{Err: errors.New("bind: address in use"), Conflict: true, PollerPID: 4242}})(m)
		for _, tb := range tabs {
			showTab(m, tb.name)
			header := strings.Join(headerRows(m), "\n")
			for _, want := range []string{"github off", "watch failed", "pid 4242 polls chat"} {
				if !strings.Contains(header, want) {
					t.Errorf("at %d on %s the header does not say %q:\n%s", width, tb.name, want, header)
				}
			}
			lines := strings.Split(strings.TrimRight(frame(m), "\n"), "\n")
			if bar := lines[len(lines)-1]; strings.Contains(bar, "4242") {
				t.Errorf("at %d on %s the shortcut bar still carries the conflict: %q", width, tb.name, bar)
			}
		}
	}
}

// Help is theme's modal over the tab rather than a body swap: the tab still
// shows under its scrim, and a key the modal does not own does nothing.
func TestHelpIsAModalOverTheTab(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	cursor := m.cursor
	key(m, "?")
	got := frame(m)
	if !strings.Contains(got, "╭─ keys") {
		t.Fatalf("? drew no modal:\n%s", got)
	}
	if !strings.Contains(got, "↑↓ move · / find") {
		t.Errorf("the modal replaced the list rather than drawing over it:\n%s", got)
	}
	key(m, "down")
	if m.cursor != cursor || !m.helping {
		t.Errorf("j under the modal moved the cursor to %d (help %v)", m.cursor, m.helping)
	}
	key(m, "esc")
	if m.helping || strings.Contains(frame(m), "╭─ keys") {
		t.Error("esc left the modal open")
	}
}

// An error and a notice are toasts on every tab: the toast is a sentence
// cappy wrote and never the error's words, which the shortcut bar carries.
func TestErrorsAndNoticesAreToastsOnEveryTab(t *testing.T) {
	t.Parallel()
	for _, tb := range tabs {
		m := tabbedBoard(100, 32)
		showTab(m, tb.name)
		m.Update(boardMsg{err: errors.New("open /code/acme/atlas: permission denied")})
		lines := strings.Split(strings.TrimRight(frame(m), "\n"), "\n")
		toast := strings.Join(lines[:len(lines)-1], "\n")
		if !strings.Contains(toast, failedToast) || strings.Contains(toast, "permission denied") {
			t.Errorf("on %s the error's toast is wrong:\n%s", tb.name, toast)
		}
		if bar := lines[len(lines)-1]; !strings.Contains(bar, "permission denied") {
			t.Errorf("on %s the shortcut bar does not carry the error's words: %q", tb.name, bar)
		}
	}

	w := &stubWatch{state: WatchState{Conflict: true, PollerPID: 4242}}
	m := tabbedBoard(100, 32)
	WithWatch(w)(m)
	showTab(m, "repos")
	key(m, "t")
	key(m, "y")
	for _, tb := range tabs {
		showTab(m, tb.name)
		if got := frame(m); !strings.Contains(got, "stopped pid 4242") {
			t.Errorf("on %s the notice is no toast:\n%s", tb.name, got)
		}
	}
	m.Update(theme.ToastExpired{ID: 1})
	if got := frame(m); strings.Contains(got, "stopped pid 4242") {
		t.Errorf("the notice outlived its toast's expiry:\n%s", got)
	}
}

// Each tab's pane under its body is the frame's quickview, which a narrow
// terminal collapses — and then the body has the rows. The tasks tab's is the right column at this width, so it is not
// here.
func TestEachTabsPaneIsTheQuickview(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ tab, want string }{
		{"repos", "worktree"},
	} {
		m := tabbedBoard(100, 32)
		showTab(m, tc.tab)
		leaveTaskFind(m)
		if cmd := m.refreshLibrary(); cmd != nil && tc.tab == "tasks" {
			m.Update(cmd())
		}
		f := m.screenFrame()
		quick, ok := f.Bounds(theme.RegionQuickview)
		if !ok {
			t.Errorf("%s drew no quickview", tc.tab)
			continue
		}
		rows := strings.Split(ansi.Strip(f.View), "\n")[quick.Min.Y:quick.Max.Y]
		if !strings.Contains(strings.Join(rows, "\n"), tc.want) {
			t.Errorf("%s's quickview does not carry %q:\n%s", tc.tab, tc.want, strings.Join(rows, "\n"))
		}

		narrow := tabbedBoard(50, 32)
		showTab(narrow, tc.tab)
		if _, ok := narrow.screenFrame().Bounds(theme.RegionQuickview); ok || narrow.detailHeight() != 0 {
			t.Errorf("at 50 columns %s kept its quickview", tc.tab)
		}
	}
}

// With colour stripped and no glyphs, which tab shows and the modal still
// read, and nothing a toast or badge says is only a colour.
func TestTheFrameReadsWithNoColourAndNoGlyphs(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	m := New(stubSource{}, WithBoard(fixture()), WithClock(func() time.Time { return now }),
		WithSize(60, 32), WithGlyphs(theme.PlainWords()))
	showTab(m, "sessions")
	shown := frame(m)
	strip := strings.Split(shown, "\n")[m.tabLine()]
	if !underlined(shown, m.tabLine(), "5 sessions") {
		t.Errorf("the strip %q does not mark sessions as showing without colour", strip)
	}
	key(m, "?")
	if got := frame(m); !strings.Contains(got, "keys") || strings.Contains(got, "\x1b[") {
		t.Errorf("the modal did not read plainly:\n%s", got)
	}
}

// composed is s as the frame's compositor re-encodes it, which is how a
// styled string reads inside Render.
func composed(s string) string {
	return lipgloss.NewCanvas(theme.Cells(s), 1).Compose(lipgloss.NewLayer(s)).Render()
}

// answers is what cmd says at once: everything a batch's commands answer
// before the clock moves. It asks them inside a synctest bubble, so a command
// still waiting once every other is durably blocked is waiting on its timer —
// a toast's expiry, a tick — and is not counted, however slowly a loaded
// machine runs the rest. A wall-clock moment here dropped a stub answering
// slower than it under -race, and its goroutine raced the test.
func answers(t *testing.T, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	var msgs []tea.Msg
	synctest.Test(t, func(*testing.T) {
		var timers []chan tea.Msg
		msgs = answered(cmd, &timers)
		// Each timer fires as the bubble's clock jumps, so none outlives it.
		for _, timer := range timers {
			<-timer
		}
	})
	return msgs
}

// answered is answers inside the bubble, adding each command still waiting
// to timers.
func answered(cmd tea.Cmd, timers *[]chan tea.Msg) []tea.Msg {
	if cmd == nil {
		return nil
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	synctest.Wait()
	select {
	case msg := <-done:
		batch, ok := msg.(tea.BatchMsg)
		if !ok {
			if msg == nil {
				return nil
			}
			return []tea.Msg{msg}
		}
		var msgs []tea.Msg
		for _, c := range batch {
			msgs = append(msgs, answered(c, timers)...)
		}
		return msgs
	default:
		*timers = append(*timers, done)
		return nil
	}
}

// run feeds m what cmd answers, as the program would.
func run(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	for _, msg := range answers(t, cmd) {
		m.Update(msg)
	}
}
