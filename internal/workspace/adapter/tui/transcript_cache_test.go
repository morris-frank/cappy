package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// waited is what cmd answers once its timer has run, on a synctest clock, so
// a test can hold a settle tick and deliver it when the selection has moved on.
func waited(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	var msg tea.Msg
	synctest.Test(t, func(*testing.T) { msg = cmd() })
	return msg
}

// pressSettle is a key the sessions tab takes, and the settle it asks for, unrun.
func pressSettle(t *testing.T, m *Model, code rune) tea.Msg {
	t.Helper()
	_, cmd := m.Update(tea.KeyPressMsg{Code: code})
	return waited(t, cmd)
}

// deliver hands m msg and runs whatever read it asks for.
func deliver(t *testing.T, m *Model, msg tea.Msg) {
	t.Helper()
	if msg == nil {
		return
	}
	if _, cmd := m.Update(msg); cmd != nil {
		m.Update(waited(t, cmd))
	}
}

// Scrolling past rows reads none of them: each row's settle is overtaken by
// the next move, and only the row the selection rests on is read.
func TestScrollingPastSessionsReadsNoneUntilTheSelectionSettles(t *testing.T) {
	t.Parallel()
	repos := []string{"/code/a", "/code/b", "/code/c", "/code/d", "/code/e"}
	stub := &stubTranscripts{byRepo: map[string]Transcript{}}
	var launches []Launch
	for _, repo := range repos {
		stub.byRepo[repo] = Transcript{Path: "/t" + repo + ".jsonl", Turns: []agentlog.Turn{said("assistant", repo+" said this")}}
		launches = append(launches, recordedLaunch(repo, "mario agent claude", ""))
	}
	m := runsBoard(t, launches, WithTranscripts(stub))
	stub.asked = nil

	var settles []tea.Msg
	for range repos[1:] {
		settles = append(settles, pressSettle(t, m, tea.KeyDown))
	}
	for _, msg := range settles {
		deliver(t, m, msg)
	}

	if len(stub.asked) != 1 || stub.asked[0] != "/code/e" {
		t.Fatalf("scrolling read %q, want the settled row alone", stub.asked)
	}
	if got := frame(m); !strings.Contains(got, "/code/e said this") {
		t.Errorf("the settled row is not drawn:\n%s", got)
	}
}

// A session already read is drawn from what the board holds the moment the
// selection returns to it, and an ended launch's is not read again.
func TestReturningToAViewedSessionDrawsWhatIsHeld(t *testing.T) {
	t.Parallel()
	stub := &stubTranscripts{byRepo: map[string]Transcript{
		"/code/a": {Path: "/t/a.jsonl", Turns: []agentlog.Turn{said("assistant", "the first launch said this")}},
		"/code/b": {Path: "/t/b.jsonl", Turns: []agentlog.Turn{said("assistant", "the second launch said this")}},
	}}
	m := runsBoard(t, []Launch{
		recordedLaunch("/code/a", "mario agent claude a", ""),
		recordedLaunch("/code/b", "mario agent claude b", ""),
	}, WithTranscripts(stub))
	deliver(t, m, pressSettle(t, m, tea.KeyDown))
	stub.asked = nil

	settle := pressSettle(t, m, tea.KeyUp)
	if got := frame(m); !strings.Contains(got, "the first launch said this") {
		t.Errorf("returning to a read launch does not draw what is held:\n%s", got)
	}
	deliver(t, m, settle)
	if len(stub.asked) != 0 {
		t.Errorf("returning to a read launch read it again: %q", stub.asked)
	}
}

// A live session's held transcript is read again when the board says the
// session wrote since, and not while it says nothing moved.
func TestALiveSessionIsReadAgainOnlyWhenTheBoardSaysItWrote(t *testing.T) {
	t.Parallel()
	stub := &stubTranscripts{bySession: map[string]Transcript{
		"610a6ecf": {Path: "/t/610a6ecf.jsonl", Turns: []agentlog.Turn{said("assistant", "the live session said this")}},
	}}
	m := entryBoard(t, 120, WithTranscripts(stub))
	stub.asked = nil

	board := m.board
	deliver(t, m, boardMsg{board: board})
	if len(stub.asked) != 0 {
		t.Fatalf("a board that says nothing moved read the session again: %q", stub.asked)
	}

	for i := range board.Repos {
		for j := range board.Repos[i].Branches {
			for k := range board.Repos[i].Branches[j].Agents {
				board.Repos[i].Branches[j].Agents[k].LastWrite = now.Add(time.Second)
			}
		}
	}
	deliver(t, m, boardMsg{board: board})
	if len(stub.asked) != 1 {
		t.Errorf("a session the board says wrote was read %d times, want once: %q", len(stub.asked), stub.asked)
	}
}
