package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

var frameNow = time.Date(2026, 9, 24, 9, 0, 0, 0, time.UTC)

type frameSource struct{}

func (frameSource) Collect(context.Context) (domain.Board, error) { return domain.Board{}, nil }
func (frameSource) Agents(context.Context, []string) (map[string][]domain.AgentSession, error) {
	return nil, nil
}

type frameTasks struct{}

func (frameTasks) TaskStates(context.Context) (tui.TaskList, error) {
	task := func(title string, state tui.TaskState) tui.LibraryTask {
		return tui.LibraryTask{ID: strings.ReplaceAll(title, " ", "-"), Title: title, Created: frameNow.Add(-time.Hour), State: state}
	}
	return tui.TaskList{Tasks: []tui.LibraryTask{
		task("write the cockpit down", tui.TaskSaved),
		task("draw the cockpit", tui.TaskRunning),
		task("open on the cockpit", tui.TaskDone),
	}}, nil
}

type frameSchedule struct{}

func (frameSchedule) ScheduleState(context.Context) (tui.ScheduleState, error) {
	return tui.ScheduleInstalled, nil
}

type frameLoop struct{}

func (frameLoop) LoopPacing(context.Context) (tui.LoopPacing, error) {
	return tui.LoopPacing{Held: 12 * time.Minute}, nil
}

func (frameLoop) LoopStep(context.Context) tui.LoopStep {
	return tui.LoopStep{Phase: tui.PhaseSupervising}
}

// frameBoard is one repository with a dirty branch a measured session is
// writing to, and a second session nobody could measure.
func frameBoard() domain.Board {
	return domain.Board{
		Sources: []domain.SourceState{
			{Name: domain.SourceGit, RefreshedAt: frameNow},
			{Name: domain.SourceGitHub, RefreshedAt: frameNow},
			{Name: domain.SourceAgents, RefreshedAt: frameNow},
		},
		Repos: []domain.Repo{{
			Name: "morris-frank/cappy", Path: "/code/acme-org/cappy",
			Remote:        &domain.Remote{Owner: "Acme", Name: "mario"},
			DefaultBranch: "main",
			Branches: []domain.Branch{
				{
					Name: "main", IsDefault: true,
					Head:     domain.Commit{Subject: "feat: the cockpit", At: frameNow.Add(-time.Hour)},
					Upstream: &domain.Upstream{Ref: "origin/main"},
					Worktree: &domain.Worktree{Path: "/code/acme-org/cappy", Main: true, DirtyKnown: true},
				},
				{
					Name:     "feat/launch-frame-renders-cockpit",
					Head:     domain.Commit{Subject: "feat(launch): --frame renders the cockpit", At: frameNow.Add(-5 * time.Minute)},
					Upstream: &domain.Upstream{Ref: "origin/feat/launch-frame-renders-cockpit", Ahead: 1},
					Worktree: &domain.Worktree{Path: "/code/fences/feat-launch-frame-renders-cockpit/morris-frank/cappy", Dirty: 2, DirtyKnown: true},
					Agents: []domain.AgentSession{
						{
							Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "610a6ecf"}, Path: "/code/fences/feat-launch-frame-renders-cockpit/morris-frank/cappy",
							LastWrite: frameNow.Add(-time.Minute), Live: domain.LivenessRunning,
						},
						{
							Identity: agentlog.Identity{Harness: agentlog.HarnessCodex, SessionID: "019ff265"}, Path: "/code/fences/feat-launch-frame-renders-cockpit/morris-frank/cappy",
							LastWrite: frameNow.Add(-2 * time.Minute), Live: domain.LivenessUnknown,
						},
					},
				},
			},
		}},
	}
}

func fixedFrame(width, height int) string {
	var buf bytes.Buffer
	_, _ = io.WriteString(theme.NewWriter(&buf), renderFrame(frameSource{}, frameBoard(), width, height,
		tui.WithClock(func() time.Time { return frameNow }),
		tui.WithTaskStates(frameTasks{}), tui.WithLoopSchedule(frameSchedule{}), tui.WithLoop(frameLoop{})))
	return buf.String()
}

// TestTheFrameIsTheCockpitOverItsReadings pins --frame: the cockpit, every
// section drawn from the reading it was handed. UPDATE_GOLDEN=1 rewrites it.
func TestTheFrameIsTheCockpitOverItsReadings(t *testing.T) {
	lines := strings.Split(fixedFrame(frameWidth, frameHeight), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	got := strings.Join(lines, "\n")

	golden := filepath.Join("testdata", "launch-frame.txt")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if got != string(want) {
		t.Errorf("the frame drifted from the golden.\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// TestTheHeaderCarriesTheStampedVersion: the header's version is the one
// -X main.version stamped, handed to the board rather than read by it.
func TestTheHeaderCarriesTheStampedVersion(t *testing.T) {
	if got := strings.Join(strings.Split(fixedFrame(frameWidth, frameHeight), "\n")[:6], "\n"); !strings.Contains(got, "Cappy "+version) {
		t.Errorf("header = %q, want Cappy and %q", got, version)
	}
}

func TestEveryFrameLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	for _, width := range []int{50, 60, 80} {
		for i, line := range strings.Split(fixedFrame(width, frameHeight), "\n") {
			if w := ansi.StringWidth(line); w > width {
				t.Errorf("at %d columns, line %d is %d wide: %q", width, i, w, line)
			}
		}
	}
}

// TestTheFrameWiresEveryReadingTheCockpitDraws: the frame's own wiring, over
// a worker answering an empty board, leaves no cockpit source unwired or
// unread — an empty library is read, not absent.
func TestTheFrameWiresEveryReadingTheCockpitDraws(t *testing.T) {
	w := newFakeWorker(t)
	w.boards(tui.Snapshot{Board: frameBoard(), Schedule: tui.ScheduleInstalled}, deskQuotaStatus)
	boards := newBoardReader(w.worker)
	remote := tui.NewRemote(boards.snapshot, 0)

	got := renderFrame(remote, frameBoard(), frameWidth, frameHeight, cockpitReadings(remote, workerActs{w: w.worker, boards: boards, readings: remote})...)
	for _, unwired := range []string{"not wired", "not been read", "not read yet"} {
		if strings.Contains(got, unwired) {
			t.Errorf("the frame drew a cockpit source as %q:\n%s", unwired, got)
		}
	}
	if !strings.Contains(got, "loop ") {
		t.Errorf("the frame drew no schedule badge:\n%s", got)
	}
}

// TestTheBoardIsDrawnBeforeTheWorkerAnswers: a worker that never answers
// holds up no frame — the board is built, initialised and drawn while its
// read hangs, the worker drawn as unknown — and one that is not there is said
// in words once that is known.
func TestTheBoardIsDrawnBeforeTheWorkerAnswers(t *testing.T) {
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	hung := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hung }))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(hung) })
	w := mustWorker(t, srv.URL, "")

	drawn := make(chan string, 1)
	go func() {
		model, _ := liveBoard(w, newBoardReader(w), &eventLog{}, tui.WithSize(frameWidth, frameHeight))
		_ = model.Init()
		drawn <- model.Render()
	}()
	select {
	case got := <-drawn:
		if !strings.Contains(got, "cockpit") || !strings.Contains(got, "worker ?") {
			t.Errorf("the first frame drew no board, or no unknown worker:\n%s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the first frame waited on a worker that never answers")
	}

	gone := mustWorker(t, noWorker(t), "")
	model, _ := liveBoard(gone, newBoardReader(gone), &eventLog{}, tui.WithSize(frameWidth, frameHeight))
	firstFrame(model, model.Init(), 2)
	if got := model.Render(); !strings.Contains(got, "not answering") {
		t.Errorf("a worker that is not there is not said in words:\n%s", got)
	}
}

// firstFrame runs what a command answers at once, and what those answers ask
// for to depth; a tick, which answers later, is the next frame's.
func firstFrame(m tea.Model, cmd tea.Cmd, depth int) {
	if cmd == nil || depth < 0 {
		return
	}
	answered := make(chan tea.Msg, 1)
	go func() { answered <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-answered:
	case <-time.After(200 * time.Millisecond):
		return
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			firstFrame(m, c, depth)
		}
		return
	}
	if msg != nil {
		_, next := m.Update(msg)
		firstFrame(m, next, depth-1)
	}
}

// TestABoardDiagnosticIsCappysAndFitsTheWidth: a port the board could not
// wire is said on stderr as a caution under cappy's name — never cappy's —
// folded to the columns it is read in and unstyled to a buffer.
func TestABoardDiagnosticIsCappysAndFitsTheWidth(t *testing.T) {
	cause := errors.New("datadir: resolve home directory: $HOME is not defined, and XDG_DATA_HOME is empty too")
	for _, width := range []int{50, 60, 80} {
		t.Setenv("COLUMNS", strconv.Itoa(width))
		var stderr bytes.Buffer
		boardCaution(context.Background(), &stderr, "the board cannot read the task library", cause)

		got := stderr.String()
		if strings.Contains(got, "mario:") || !strings.HasPrefix(got, "cappy:") {
			t.Errorf("at %d columns the diagnostic is not cappy's: %q", width, got)
		}
		if strings.Contains(got, "\x1b") {
			t.Errorf("at %d columns a buffer received escapes: %q", width, got)
		}
		for i, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
			if w := ansi.StringWidth(line); w > width {
				t.Errorf("at %d columns, line %d is %d wide: %q", width, i, w, line)
			}
		}
	}
}

// The sessions pane reads a transcript from the worker by the session's id;
// a launch whose run recorded none is said, never inferred here.
func TestTheSessionsPaneReadsATranscriptFromTheWorker(t *testing.T) {
	f := newFakeWorker(t)
	text := "hello"
	f.answer("session-show/s-1", map[string]any{
		"path": "/srv/worker/.claude/projects/-r/s-1.jsonl", "turns": []agentlog.Turn{{Role: agentlog.TurnRoleUser, Text: &text}},
	})
	acts := workerActs{w: f.worker, boards: newBoardReader(f.worker)}

	got, err := acts.Session(t.Context(), "/elsewhere", "s-1")
	if err != nil || got.Path == "" || len(got.Turns) != 1 || *got.Turns[0].Text != text {
		t.Fatalf("Session = %+v, %v; want the worker's one turn", got, err)
	}
	if got, err := acts.Transcript(t.Context(), tui.Launch{Session: agentlog.Identity{SessionID: "s-1"}}); err != nil || len(got.Turns) != 1 {
		t.Errorf("Transcript of a recorded launch = %+v, %v", got, err)
	}
	if _, err := acts.Transcript(t.Context(), tui.Launch{RepoPath: "/r"}); !errors.Is(err, errNoRecordedSession) {
		t.Errorf("Transcript of a launch with no session = %v, want errNoRecordedSession", err)
	}
}
