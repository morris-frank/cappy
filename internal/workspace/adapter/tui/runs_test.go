package tui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/charmbracelet/x/ansi"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/okf"
	publish "github.com/morris-frank/cappy/internal/publish/app"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// stubTranscripts is the pane's one port, able to fail and able to find
// nothing, because "could not be read" and "there is none" are two answers the
// screen has to say differently.
type stubTranscripts struct {
	byRepo    map[string]Transcript
	bySession map[string]Transcript
	err       error
	asked     []string
}

// Session answers by the session's own id, and records the directory it was
// asked under, so a test can tell the id read from the run-window join.
func (s *stubTranscripts) Session(_ context.Context, dir, id string) (Transcript, error) {
	s.asked = append(s.asked, "session "+dir+" "+id)
	if s.err != nil {
		return Transcript{}, s.err
	}
	return s.bySession[id], nil
}

func (s *stubTranscripts) Transcript(_ context.Context, launch Launch) (Transcript, error) {
	s.asked = append(s.asked, launch.RepoPath)
	if s.err != nil {
		return Transcript{}, s.err
	}
	return s.byRepo[launch.RepoPath], nil
}

func recordedLaunch(repo, summary, pass string) Launch {
	return Launch{
		Summary:    summary,
		Branch:     "feat/" + pass,
		RepoPath:   repo,
		LoopPass:   pass,
		StartedAt:  now.Add(-30 * time.Minute),
		FinishedAt: now.Add(-10 * time.Minute),
	}
}

// noSessions is the fixture with no agent session on any branch, so the list
// is the launches alone.
func noSessions() domain.Board {
	b := fixture()
	for i := range b.Repos {
		for j := range b.Repos[i].Branches {
			b.Repos[i].Branches[j].Agents = nil
		}
	}
	return b
}

// runsBoard is the fixture board turned over to the agent runs, with the
// launches already read — which is what the sessions tab does.
func runsBoard(t testing.TB, launches []Launch, opts ...Option) *Model {
	t.Helper()

	m := New(stubSource{}, append([]Option{
		onRepos,
		WithBoard(noSessions()),
		WithClock(func() time.Time { return now }),
		WithSize(120, 32),
		WithLaunches(stubLaunches{rows: launches}),
	}, opts...)...)
	showTab(m, "sessions")
	drainRuns(m)
	return m
}

// drainRuns runs the reads the sessions tab asked for: the launches, then the pane the
// arriving launches ask for.
func drainRuns(m *Model) {
	if cmd := m.refreshWave(); cmd != nil {
		_, next := m.Update(cmd())
		if next != nil {
			m.Update(next())
		}
	}
}

// Up and down select a launch, and the pane and enter both follow the
// selection: the tab's copying keys answer about the row the cursor is on.
func TestUpAndDownSelectALaunchAndEnterCopiesTheSelectedOnesPath(t *testing.T) {
	t.Parallel()
	m := runsBoard(t, []Launch{
		recordedLaunch("/code/a", "mario agent claude a", ""),
		recordedLaunch("/code/b", "mario agent claude b", ""),
	}, WithTranscripts(&stubTranscripts{byRepo: map[string]Transcript{
		"/code/a": {Path: "/t/a.jsonl"},
		"/code/b": {Path: "/t/b.jsonl"},
	}}))

	for _, step := range []struct {
		code rune
		want int
	}{{tea.KeyDown, 1}, {tea.KeyUp, 0}, {tea.KeyDown, 1}} {
		deliver(t, m, pressSettle(t, m, step.code))
		if m.runsCursor != step.want {
			t.Fatalf("the selection is on launch %d, want %d", m.runsCursor, step.want)
		}
	}
	if got := clipboardOf(t, m, enterKey); got != "/t/b.jsonl" {
		t.Errorf("the clipboard got %q, want the selected launch's transcript path", got)
	}
}

// The list is the run log's launches, newest first — which is the order the
// port hands them over in, and not one this screen re-derives.
func TestTheLaunchesAreListedInTheOrderTheRunLogHandsThemOver(t *testing.T) {
	t.Parallel()
	m := runsBoard(t, []Launch{
		recordedLaunch("/code/a", "mario agent claude newest", ""),
		recordedLaunch("/code/b", "mario agent claude oldest", ""),
	})

	got := frame(m)
	newest, oldest := strings.Index(got, "newest"), strings.Index(got, "oldest")
	if newest < 0 || oldest < 0 {
		t.Fatalf("both launches are not listed:\n%s", got)
	}
	if newest > oldest {
		t.Errorf("the list reordered the log:\n%s", got)
	}
}

// A pass names its agent definition and is marked with it. A launch that named
// nothing is drawn unmarked and NOT as "not the work loop" — a wave's lanes
// carry no About at all, so an unmarked row is a launch nothing said anything
// about.
func TestAWorkLoopPassIsMarkedAndAnUnmarkedLaunchClaimsNoOrigin(t *testing.T) {
	t.Parallel()
	m := runsBoard(t, []Launch{
		recordedLaunch("/code/a", "mario agent claude contract-drift", "contract-drift"),
		recordedLaunch("/code/b", "mario agent claude", ""),
	})

	got := frame(m)
	if !strings.Contains(got, "contract-drift") {
		t.Errorf("the pass is not named on its row:\n%s", got)
	}
	for _, claim := range []string{"not the work loop", "manual", "unknown origin"} {
		if strings.Contains(got, claim) {
			t.Errorf("an unmarked launch was given an origin nothing measured (%q):\n%s", claim, got)
		}
	}
}

// The pane is the selected launch's transcript, and moving the selection asks
// for the newly selected one rather than redrawing the old one.
func TestThePaneFollowsTheSelectionRatherThanStayingOnTheFirstLaunch(t *testing.T) {
	t.Parallel()
	transcripts := &stubTranscripts{byRepo: map[string]Transcript{
		"/code/a": {Path: "/t/a.jsonl", Turns: []agentlog.Turn{said("assistant", "the first launch said this")}},
		"/code/b": {Path: "/t/b.jsonl", Turns: []agentlog.Turn{said("assistant", "the second launch said this")}},
	}}
	m := runsBoard(t, []Launch{
		recordedLaunch("/code/a", "mario agent claude a", ""),
		recordedLaunch("/code/b", "mario agent claude b", ""),
	}, WithTranscripts(transcripts))

	if got := frame(m); !strings.Contains(got, "the first launch said this") {
		t.Errorf("the pane is not showing the selected launch:\n%s", got)
	}

	_, cmd := m.handleSessionsKey("down")
	if cmd == nil {
		t.Fatal("moving the selection asked for no transcript")
	}
	deliver(t, m, waited(t, cmd))

	got := frame(m)
	if !strings.Contains(got, "the second launch said this") {
		t.Errorf("the pane did not follow the selection:\n%s", got)
	}
	if strings.Contains(got, "the first launch said this") {
		t.Errorf("the pane is still showing the launch that was left:\n%s", got)
	}
}

// Each absence is its own answer. A pane that went blank for a transcript that
// could not be read, one nobody wired a reader for, and one that is genuinely
// not there would be three different facts drawn as the same nothing — and the
// first of them is a bug.
func TestEveryReasonThereIsNoTranscriptIsSaidDifferently(t *testing.T) {
	t.Parallel()
	launches := []Launch{recordedLaunch("/code/a", "mario agent claude", "")}

	unwired := runsBoard(t, launches)
	if got := frame(unwired); !strings.Contains(got, "no transcript reader") {
		t.Errorf("an unwired reader is not said:\n%s", got)
	}

	none := runsBoard(t, launches, WithTranscripts(&stubTranscripts{byRepo: map[string]Transcript{}}))
	if got := frame(none); !strings.Contains(got, "no session transcript was found") {
		t.Errorf("a transcript that is not there is not said:\n%s", got)
	}

	broken := runsBoard(t, launches, WithTranscripts(&stubTranscripts{err: errors.New("permission denied")}))
	if got := frame(broken); !strings.Contains(got, "permission denied") {
		t.Errorf("a transcript that would not read is not said:\n%s", got)
	}
}

// The list is what the screen is for, so it is the pane that yields. Two
// unreadable columns are worse than one readable one.
func TestANarrowTerminalKeepsTheLaunchesAndLosesThePreview(t *testing.T) {
	t.Parallel()
	transcripts := &stubTranscripts{byRepo: map[string]Transcript{
		"/code/a": {Path: "/t/a.jsonl", Turns: []agentlog.Turn{said("assistant", "the transcript")}},
	}}
	launches := []Launch{recordedLaunch("/code/a", "mario agent claude widelaunch", "")}

	wide := runsBoard(t, launches, WithTranscripts(transcripts))
	if got := frame(wide); !strings.Contains(got, "the transcript") {
		t.Fatalf("a wide terminal has no preview:\n%s", got)
	}

	narrow := New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(runsPreviewFloor-1, 32),
		WithLaunches(stubLaunches{rows: launches}),
		WithTranscripts(transcripts),
	)
	showTab(narrow, "sessions")
	drainRuns(narrow)

	got := frame(narrow)
	if strings.Contains(got, "the transcript") {
		t.Errorf("a narrow terminal drew the preview anyway:\n%s", got)
	}
	if !strings.Contains(got, "widelaunch") {
		t.Errorf("a narrow terminal lost the launches instead of the preview:\n%s", got)
	}
}

// Every line has to fit the terminal it is read on, preview included: a pane
// joined to a list is two columns inside one line, and a fold that happened
// after the join would push the list out of alignment on every repaint.
func TestEveryAgentRunsLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	transcripts := &stubTranscripts{byRepo: map[string]Transcript{
		"/code/a": {Path: "/t/a.jsonl", Turns: []agentlog.Turn{
			said("assistant", strings.Repeat("a sentence that is much longer than any pane could ever be ", 6)),
		}},
	}}
	launches := []Launch{recordedLaunch("/code/a", "mario agent claude "+strings.Repeat("long ", 30), "")}

	for _, width := range []int{50, 60, 80, 100, 140} {
		m := New(stubSource{}, onRepos,
			WithBoard(fixture()),
			WithClock(func() time.Time { return now }),
			WithSize(width, 32),
			WithLaunches(stubLaunches{rows: launches}),
			WithTranscripts(transcripts),
		)
		showTab(m, "sessions")
		drainRuns(m)

		for i, line := range strings.Split(frame(m), "\n") {
			if got := lipgloss.Width(line); got > width {
				t.Errorf("at %d columns, line %d is %d cells wide:\n%s", width, i, got, line)
			}
		}
	}
}

// enter puts the transcript path alone on the clipboard and the board stays
// up, ending on nothing; a launch with no transcript copies nothing and says so.
func TestEnterCopiesTheTranscriptPathAloneAndNothingWhereThereIsNone(t *testing.T) {
	t.Parallel()
	launches := []Launch{recordedLaunch("/code/a", "mario agent claude", "")}

	m := runsBoard(t, launches, WithTranscripts(&stubTranscripts{byRepo: map[string]Transcript{
		"/code/a": {Path: "/t/a.jsonl", Turns: []agentlog.Turn{said("assistant", "words")}},
	}}))
	if got := clipboardOf(t, m, enterKey); got != "/t/a.jsonl" {
		t.Errorf("the clipboard got %q, want the transcript path alone", got)
	}
	if m.Copied() != "" || m.Chosen() != "" {
		t.Errorf("enter ended the board on %q / %q", m.Copied(), m.Chosen())
	}
	if !strings.Contains(m.notice, "/t/a.jsonl") {
		t.Errorf("the copy was not said: notice %q", m.notice)
	}

	none := runsBoard(t, launches, WithTranscripts(&stubTranscripts{byRepo: map[string]Transcript{}}))
	for _, k := range []tea.KeyPressMsg{enterKey, shiftEnterKey} {
		_, cmd := none.Update(k)
		for _, msg := range answers(t, cmd) {
			if reflect.TypeOf(msg).String() == "tea.setClipboardMsg" {
				t.Errorf("%s copied something where there is no transcript", k)
			}
		}
		if !strings.Contains(none.notice, "no transcript") {
			t.Errorf("%s on no transcript was silent: notice %q", k, none.notice)
		}
	}
}

// shift+enter puts publish's session note on the clipboard: the bytes serve's
// /session and chat's transcript.md draw of the same session, held for all
// three by testdata/publish/session-note.golden.md.
func TestShiftEnterCopiesTheOneSessionNote(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "publish", "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	var facts publish.Session
	if err := json.Unmarshal(raw, &facts); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "publish", "session-note.golden.md"))
	if err != nil {
		t.Fatal(err)
	}
	b := noSessions()
	b.Repos[0].Branches[0].Name = facts.Branch
	b.Repos[0].Branches[0].Agents = []domain.AgentSession{{
		Identity: facts.Identity, Path: facts.Repository, LastWrite: now.Add(-time.Minute), Live: domain.LivenessUnknown,
	}}
	m := runsBoard(t, nil, WithBoard(b), WithTranscripts(&stubTranscripts{bySession: map[string]Transcript{
		facts.SessionID: {Path: "/t/s.jsonl", Turns: facts.Turns},
	}}))
	if got := clipboardOf(t, m, shiftEnterKey); got != string(want) {
		t.Errorf("the clipboard is not the one session note.\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	if m.Copied() != "" {
		t.Errorf("shift+enter ended the board on %q", m.Copied())
	}
}

// A recorded launch's note states what the run log recorded: its window, its
// outcome in the run log's word, and whom it ran for.
func TestALaunchsNoteStatesWhatTheRunLogRecorded(t *testing.T) {
	t.Parallel()
	launch := recordedLaunch("/code/a", "mario agent claude", "")
	launch.Failed, launch.Owner = true, "mara@acme.test"
	launch.Session = agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "s1"}
	m := runsBoard(t, []Launch{launch}, WithTranscripts(&stubTranscripts{byRepo: map[string]Transcript{
		"/code/a": {Path: "/t/a.jsonl", Turns: []agentlog.Turn{said("user", "fix the flaky sweep test")}},
	}}))
	got := clipboardOf(t, m, shiftEnterKey)
	for key, want := range map[string]string{
		"sessionId": "s1", "repository": "/code/a", "outcome": runlogapp.WordFailed, "owner": "mara@acme.test",
		"startedAt": launch.StartedAt.UTC().Format(time.RFC3339), "endedAt": launch.FinishedAt.UTC().Format(time.RFC3339),
	} {
		if v := okf.Value(got, key); v != want {
			t.Errorf("%s = %q, want %q:\n%s", key, v, want, got)
		}
	}
	if LaunchSession(Launch{}).Outcome != "" {
		t.Error("a launch the run log never recorded states an outcome")
	}
}

// A click on a session row selects it and gives the list focus, reading its
// transcript; a click on the transcript gives the pane focus.
func TestAClickOnASessionFocusesAndSelectsIt(t *testing.T) {
	t.Parallel()
	m := runsBoard(t, []Launch{
		recordedLaunch("/code/a", "mario agent claude first", ""),
		recordedLaunch("/code/b", "mario agent claude second", ""),
	}, WithTranscripts(&stubTranscripts{byRepo: map[string]Transcript{
		"/code/a": {Path: "/t/a.jsonl"},
		"/code/b": {Path: "/t/b.jsonl"},
	}}))
	_, y := cellOf(t, m, "second")
	m.runsFocus = true
	_, cmd := m.Update(clickAt(2, y))
	deliver(t, m, waited(t, cmd))
	if m.runsCursor != 1 || m.runsFocus {
		t.Fatalf("the click left the cursor on %d with the pane focused %v, want 1 and the list", m.runsCursor, m.runsFocus)
	}
	if m.transcriptFor != m.selectedKey() || m.transcript.Path != "/t/b.jsonl" {
		t.Errorf("the clicked session's transcript was not read: %q", m.transcript.Path)
	}

	_, cmd = m.Update(clickAt(m.runsListWidth()+5, y))
	run(t, m, cmd)
	if !m.runsFocus || m.runsCursor != 1 {
		t.Errorf("a click on the transcript left focus %v and cursor %d", m.runsFocus, m.runsCursor)
	}
}

// c, e and ctrl+f/ctrl+b are not this tab's keys, and its footer names
// neither them nor n, which every tab answers.
func TestTheSessionsTabHasNoCopyOpenOrPagingKeys(t *testing.T) {
	t.Parallel()
	m := runsBoard(t, []Launch{recordedLaunch("/code/a", "mario agent claude", "")}, WithTranscripts(longTranscripts()), WithSessionOpener(&stubOpener{}))
	for _, k := range []tea.KeyPressMsg{keyPress("c"), keyPress("e"), {Code: 'f', Mod: tea.ModCtrl}, {Code: 'b', Mod: tea.ModCtrl}} {
		if _, cmd := m.Update(k); cmd != nil {
			t.Errorf("%s did something on the sessions tab", k)
		}
	}
	if m.Copied() != "" || m.previewOffset != 0 {
		t.Errorf("the keys copied %q or scrolled to %d", m.Copied(), m.previewOffset)
	}
	for _, focused := range []bool{false, true} {
		m.runsFocus = focused
		footer := ansi.Strip(m.footer())
		for _, banned := range []string{"c copy path", "ctrl+f", "e open", "new task"} {
			if strings.Contains(footer, banned) {
				t.Errorf("the footer (pane focused %v) names %q: %s", focused, banned, footer)
			}
		}
	}
}

var (
	enterKey      = tea.KeyPressMsg{Code: tea.KeyEnter}
	shiftEnterKey = tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}
)

// clipboardOf presses k and answers what its command put on the clipboard:
// bubbletea's OSC 52 message is unexported, so it is found by its type's name
// among the command's answers and read as the string it is.
func clipboardOf(t *testing.T, m *Model, k tea.KeyPressMsg) string {
	t.Helper()
	_, cmd := m.Update(k)
	if cmd == nil {
		t.Fatalf("%s set no clipboard", k)
	}
	for _, msg := range answers(t, cmd) {
		if v := reflect.ValueOf(msg); v.Type().String() == "tea.setClipboardMsg" {
			return v.String()
		}
	}
	t.Fatalf("%s answered no clipboard write", k)
	return ""
}

// The screen has no acting key at all: it reads a log and it reads another
// program's files. Nothing on it removes, launches or opens anything, which is
// what lets it carry a selection with no confirmation behind it.
func TestTheAgentRunsScreenStartsAndRemovesNothing(t *testing.T) {
	t.Parallel()
	remover, reviewer := &stubRemover{}, &stubReviewer{}
	m := runsBoard(t, []Launch{recordedLaunch("/code/a", "mario agent claude", "")},
		WithWorktreeRemover(remover), WithReviewStarter(reviewer))

	for _, k := range []string{"x", "v", "w", "y", "enter"} {
		key(m, k)
	}
	if remover.calls > 0 {
		t.Errorf("the agent-runs screen removed %d worktree(s)", remover.calls)
	}
	if reviewer.calls > 0 {
		t.Errorf("the agent-runs screen started %d review(s)", reviewer.calls)
	}
	if m.confirming.open() {
		t.Error("the agent-runs screen opened one of the board's questions")
	}
}

// The separator has to sit in the same column on every row. It did not: the
// selected row and a failed one carry a style the unselected ones do not, and
// padding a rendered column by its rune count counts escape sequences that
// occupy no column at all — which bends the pane around whichever row happens
// to be styled.
func TestTheSeparatorSitsInTheSameColumnOnEveryRow(t *testing.T) {
	t.Parallel()
	m := runsBoard(t, []Launch{
		recordedLaunch("/code/a", "mario agent claude selected", ""),
		recordedLaunch("/code/b", "mario agent claude plain", ""),
		{
			Summary: "mario agent claude failed", RepoPath: "/code/c", Failed: true,
			StartedAt: now.Add(-time.Hour), FinishedAt: now.Add(-time.Hour),
		},
	}, WithTranscripts(&stubTranscripts{byRepo: map[string]Transcript{
		"/code/a": {Path: "/t/a.jsonl", Turns: []agentlog.Turn{said("assistant", "words")}},
	}}))

	column := -1
	for _, line := range strings.Split(frame(m), "\n") {
		plain := []rune(ansi.Strip(line))
		at := -1
		for i, r := range plain {
			if r == '│' {
				at = i
				break
			}
		}
		if at < 0 {
			continue
		}
		if column < 0 {
			column = at
		}
		if at != column {
			t.Fatalf("the separator moved from column %d to %d:\n%s", column, at, frame(m))
		}
	}
	if column < 0 {
		t.Fatal("no row drew a separator at all")
	}
}

// entryBoard is the full fixture — one session measured running — with an
// unmeasured session beside it and one recorded launch, so every kind of row
// the list holds is present.
func entryBoard(t *testing.T, width int, opts ...Option) *Model {
	t.Helper()
	b := fixture()
	b.Repos[0].Branches[2].Agents = []domain.AgentSession{{
		Identity:  agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "unmeasured-1"},
		Path:      "/code/acme-example/mario",
		LastWrite: now.Add(-time.Minute), Live: domain.LivenessUnknown,
	}}
	return runsBoard(t, []Launch{recordedLaunch("/code/a", "mario agent claude ended", "")},
		append([]Option{WithBoard(b), WithSize(width, 32)}, opts...)...)
}

// Every session that can be entered is a row: the one measured running, the
// one nobody could measure — listed as unknown, never running, and not
// counted — and the launch that ended. Each is selectable.
func TestEverySessionThatCanBeEnteredIsListedAndSelectable(t *testing.T) {
	t.Parallel()
	m := entryBoard(t, 120)
	got := frame(m)

	if !strings.Contains(got, "running now (1)") || !strings.Contains(got, "1 unmeasured, not counted") {
		t.Errorf("the heading does not count the measured session alone:\n%s", got)
	}
	for _, want := range []struct{ badge, branch string }{
		{"running", "full-status"},
		{"unknown", "meetings-index"},
		{"ok", "feat/"},
	} {
		line := rowLine(t, got, want.badge, want.branch)
		if want.badge == "unknown" && strings.Contains(line, "running") {
			t.Errorf("an unmeasured session is drawn running: %q", line)
		}
	}
	for i := 1; i < 3; i++ {
		_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		if cmd != nil {
			m.Update(cmd())
		}
		if m.runsCursor != i {
			t.Fatalf("the selection is on row %d, want %d", m.runsCursor, i)
		}
	}
}

// A live session's transcript is its own file, found by the registry's id
// under the directory it started in — never the run-window join a recorded
// launch needs — and enter copies that file's path.
func TestALiveSessionsTranscriptIsReadByItsRegistryID(t *testing.T) {
	t.Parallel()
	transcripts := &stubTranscripts{bySession: map[string]Transcript{
		"610a6ecf": {Path: "/t/610a6ecf.jsonl", Turns: []agentlog.Turn{said("assistant", "the live session said this")}},
	}}
	m := entryBoard(t, 120, WithTranscripts(transcripts))

	if len(transcripts.asked) == 0 || transcripts.asked[0] != "session /code/acme-example/mario/.claude/worktrees/full-status/internal 610a6ecf" {
		t.Fatalf("the live session was not read by its id and directory: %q", transcripts.asked)
	}
	if got := frame(m); !strings.Contains(got, "the live session said this") {
		t.Errorf("the pane is not the live session's transcript:\n%s", got)
	}
	if got := clipboardOf(t, m, enterKey); got != "/t/610a6ecf.jsonl" {
		t.Errorf("the clipboard got %q, want the live session's transcript path", got)
	}
}

// A session with no file under its id says so in its own words, not the
// launch join's.
func TestALiveSessionWithNoTranscriptSaysItIsNotFiledUnderItsID(t *testing.T) {
	t.Parallel()
	m := entryBoard(t, 120, WithTranscripts(&stubTranscripts{}))
	if got := frame(m); !strings.Contains(got, "no transcript is filed under this session's id") {
		t.Errorf("a missing session transcript is not said:\n%s", got)
	}
}

func longTranscripts() *stubTranscripts {
	var turns []agentlog.Turn
	for i := 0; i < 40; i++ {
		turns = append(turns, said("assistant", "a turn"))
	}
	return &stubTranscripts{bySession: map[string]Transcript{"610a6ecf": {Path: "/t/l.jsonl", Turns: turns}}}
}

// Right focuses the transcript and up and down then scroll it, bounded at its
// ends, while the selection stays; left gives the list back. Focus is drawn on
// the divider. The wheel needs no focus: see
// TestTheWheelScrollsTheSessionsPaneUnderThePointer.
func TestRightFocusesTheTranscriptAndUpDownScrollWhicheverPaneHasFocus(t *testing.T) {
	t.Parallel()
	m := entryBoard(t, 120, WithTranscripts(longTranscripts()))
	divider := func() string {
		line := []rune(ansi.Strip(strings.Split(frame(m), "\n")[m.geometry().content.Min.Y+2]))
		return string(line[m.runsListWidth()+1])
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if !m.paneFocused() {
		t.Fatal("right did not focus the transcript")
	}
	if got := frame(m); divider() != "┃" || !strings.Contains(got, "back to the list") {
		t.Errorf("the focused transcript is not drawn as focused:\n%s", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.previewOffset != 1 || m.runsCursor != 0 {
		t.Errorf("down with the transcript focused: offset %d cursor %d, want 1 and 0", m.previewOffset, m.runsCursor)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.previewOffset != 0 {
		t.Errorf("the transcript scrolled past its top: offset %d", m.previewOffset)
	}
	for i := 0; i < 500; i++ {
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if max := m.paneLineCount() - m.runsHeight(); m.previewOffset != max {
		t.Errorf("the transcript scrolled past its end: offset %d, want %d", m.previewOffset, max)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.paneFocused() {
		t.Fatal("left did not give the list back")
	}
	if got := frame(m); divider() != "│" {
		t.Errorf("the list has focus and the pane is still drawn focused:\n%s", got)
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if cmd != nil {
		m.Update(cmd())
	}
	if m.runsCursor != 1 {
		t.Errorf("down with the list focused left the cursor on %d", m.runsCursor)
	}
}

// A terminal too narrow for the pane has none to focus.
func TestANarrowTerminalHasNoTranscriptToFocus(t *testing.T) {
	t.Parallel()
	m := entryBoard(t, runsPreviewFloor-1, WithTranscripts(longTranscripts()))
	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if m.paneFocused() {
		t.Error("right focused a pane the terminal does not draw")
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if cmd != nil {
		m.Update(cmd())
	}
	if m.runsCursor != 1 {
		t.Errorf("down moved nothing on a narrow terminal: cursor %d", m.runsCursor)
	}
}

// Every line fits, with every kind of row listed and with the pane focused.
func TestEverySessionsLineFitsWithThePaneFocused(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 60, 80, 100, 140} {
		m := entryBoard(t, width, WithTranscripts(longTranscripts()))
		for _, focus := range []bool{false, true} {
			if focus {
				m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
			}
			for i, line := range strings.Split(frame(m), "\n") {
				if got := lipgloss.Width(line); got > width {
					t.Errorf("at %d columns (focus %v), line %d is %d cells wide:\n%s", width, focus, i, got, line)
				}
			}
		}
	}
}

// A launch the rotation steered past a seatless or spend-capped account says
// whom and why on its own row, and whole above the transcript where the row
// is cut short; every line still fits.
func TestALaunchSaysWhomTheRotationSkippedAndWhy(t *testing.T) {
	t.Parallel()
	skipping := recordedLaunch("/code/a", "mario agent claude@milo [session 12%]", "")
	skipping.Skipped = "fraser spend-capped"
	for _, width := range []int{50, 60, 80, 120} {
		m := runsBoard(t, []Launch{skipping, recordedLaunch("/code/b", "mario agent claude@milo", "")}, WithSize(width, 32))
		got := frame(m)
		if !strings.Contains(got, "skipped fraser") {
			t.Errorf("at %d columns the skip is not on the launch's row:\n%s", width, got)
		}
		if width != 50 && width != 60 && !strings.Contains(got, "skipped fraser spend-capped") {
			t.Errorf("at %d columns the skip is never said whole:\n%s", width, got)
		}
		for _, line := range strings.Split(got, "\n") {
			if lipgloss.Width(line) > width {
				t.Errorf("at %d columns a line is %d wide: %q", width, lipgloss.Width(line), line)
			}
		}
	}
}
