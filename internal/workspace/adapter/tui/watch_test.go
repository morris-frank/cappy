package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	lipgloss "charm.land/lipgloss/v2"
)

// stubWatch stands in for the composition root's watch: a reading, and the
// pids somebody agreed to stop.
type stubWatch struct {
	state   WatchState
	stopped []int
}

func (w *stubWatch) WatchState() WatchState { return w.state }

func (w *stubWatch) StopPoller(pid int) error {
	w.stopped = append(w.stopped, pid)
	w.state = WatchState{}
	return nil
}

func watchedBoard(w Watch, width int) *Model {
	return New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(width, 32),
		WithWatch(w),
	)
}

func TestAPollConflictIsSaidOnTheReposTabNamingThePid(t *testing.T) {
	t.Parallel()
	m := watchedBoard(&stubWatch{state: WatchState{Conflict: true, PollerPID: 4242}}, 100)
	if got := frame(m); !strings.Contains(got, "pid 4242 polls chat") {
		t.Errorf("the conflict was not said:\n%s", got)
	}

	nameless := watchedBoard(&stubWatch{state: WatchState{Conflict: true}}, 100)
	if got := frame(nameless); !strings.Contains(got, "chat polled, no pid") {
		t.Errorf("a conflict with no pid was not said:\n%s", got)
	}
	key(nameless, "t")
	if nameless.confirming.open() {
		t.Error("t asked about a pid nobody could name")
	}
}

func TestTheStopKeyAsksNamingThePidAndOnlyYSignals(t *testing.T) {
	t.Parallel()
	w := &stubWatch{state: WatchState{Conflict: true, PollerPID: 4242}}
	m := watchedBoard(w, 100)

	key(m, "t")
	if len(w.stopped) != 0 {
		t.Fatal("the first keystroke stopped something")
	}
	if got := frame(m); !strings.Contains(got, "stop pid 4242, polling chat?") {
		t.Fatalf("the question did not name the pid:\n%s", got)
	}
	m.Update(keyPress("y"))
	if len(w.stopped) != 1 || w.stopped[0] != 4242 {
		t.Fatalf("stopped %v, want [4242]", w.stopped)
	}
	if m.Declined() {
		t.Error("a stop that went ahead still reports a decline")
	}
	if got := frame(m); !strings.Contains(got, "stopped pid 4242") {
		t.Errorf("the board never said it stopped anything:\n%s", got)
	}
}

func TestDecliningTheStopSignalsNothingAndIsTheCommandsOutcome(t *testing.T) {
	t.Parallel()
	w := &stubWatch{state: WatchState{Conflict: true, PollerPID: 4242}}
	m := watchedBoard(w, 100)

	key(m, "t")
	key(m, "n")
	if len(w.stopped) != 0 {
		t.Fatal("a declined stop still signalled")
	}
	if !m.Declined() {
		t.Error("the decline is not the command's outcome")
	}
}

func TestAPidThatChangedUnderTheQuestionIsNotStopped(t *testing.T) {
	t.Parallel()
	w := &stubWatch{state: WatchState{Conflict: true, PollerPID: 4242}}
	m := watchedBoard(w, 100)

	key(m, "t")
	w.state.PollerPID = 5151
	m.Update(keyPress("y"))
	if len(w.stopped) != 0 {
		t.Fatalf("stopped %v, a pid the operator never read", w.stopped)
	}
	if m.err == nil {
		t.Error("the refusal was not said")
	}
}

func TestAHostedWatchThatStoppedIsNamedInTheHeader(t *testing.T) {
	t.Parallel()
	m := watchedBoard(&stubWatch{state: WatchState{Err: errors.New("no bot token")}}, 100)
	if got := frame(m); !strings.Contains(got, "watch failed") {
		t.Errorf("a stopped watch was not named:\n%s", got)
	}
}

func TestEveryWatchLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 60, 80} {
		for _, step := range []string{"conflict", "question", "stopped", "help"} {
			w := &stubWatch{state: WatchState{Conflict: true, PollerPID: 4194304, Err: errors.New("x")}}
			m := watchedBoard(w, width)
			switch step {
			case "question":
				key(m, "t")
			case "stopped":
				key(m, "t")
				m.Update(keyPress("y"))
			case "help":
				key(m, "?")
			}
			got := frame(m)
			for i, line := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
				if lw := lipgloss.Width(line); lw > width {
					t.Errorf("at %d columns, on the %s, line %d is %d cells wide: %q", width, step, i, lw, line)
				}
			}
		}
	}
}

func TestAVaultConflictCopyIsOnTheBoardUntilDeleted(t *testing.T) {
	t.Parallel()
	w := &stubWatch{state: WatchState{VaultCopies: []string{"plan (conflict 2026-10-04).md"}}}
	m := watchedBoard(w, 120)
	if got := frame(m); !strings.Contains(got, "vault conflict: plan (conflict 2026-10-04).md") {
		t.Fatalf("the copy was not shown:\n%s", got)
	}
	w.state.VaultCopies = append(w.state.VaultCopies, "b (conflict 2026-10-04).md")
	m.Update(frameTickMsg(now))
	if got := frame(m); !strings.Contains(got, "2 vault conflicts") {
		t.Fatalf("two copies were not counted:\n%s", got)
	}
	w.state.VaultCopies = nil
	m.Update(frameTickMsg(now))
	if got := frame(m); strings.Contains(got, "vault conflict") {
		t.Fatalf("a deleted copy is still shown:\n%s", got)
	}
}
