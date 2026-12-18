package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// fakeTracker records each projection in the order it happened, as "started
// <slug>" or "finished <slug>", so a test asserts the lifecycle and its order.
type fakeTracker struct {
	seen        []string
	startErr    error
	finishErr   error
	runsAtStart int
	runs        *fakeRuns
}

func (f *fakeTracker) ProjectStarted(_ context.Context, task domain.Task) (string, error) {
	f.seen = append(f.seen, "started "+task.ID)
	if f.runs != nil {
		f.runsAtStart = len(f.runs.runs)
	}
	return "ENG-1", f.startErr
}

func (f *fakeTracker) ProjectFinished(_ context.Context, task domain.Task) (string, error) {
	f.seen = append(f.seen, "finished "+task.ID)
	return "ENG-1", f.finishErr
}

func trackedLaunch(svc app.Service, notes *[]app.TaskProjection) error {
	return svc.Launch(context.Background(), app.SessionRequest{
		Agent:       "claude",
		Prompt:      "rerun the ci matrix",
		WorkDir:     "/tmp/wt",
		SavedTask:   "rerun-the-ci-matrix",
		OnProjected: func(p app.TaskProjection) { *notes = append(*notes, p) },
	})
}

func TestALaunchedSavedTaskIsProjectedAsStartedBeforeItsRunIsWritten(t *testing.T) {
	runs := &fakeRuns{}
	tracker := &fakeTracker{runs: runs}
	var notes []app.TaskProjection
	if err := trackedLaunch(app.Service{Starter: &fakeStarter{}, Runs: runs, Tracker: tracker}, &notes); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(tracker.seen) == 0 || tracker.seen[0] != "started rerun-the-ci-matrix" {
		t.Fatalf("projections = %v", tracker.seen)
	}
	if tracker.runsAtStart != 0 {
		t.Fatal("the start was projected after the run was written, so a finish could overtake it")
	}
	if len(notes) == 0 || notes[0].Ref != "ENG-1" || !notes[0].Attempted {
		t.Fatalf("notes = %+v", notes)
	}
}

func TestARunThatEndedOkIsProjectedAsFinished(t *testing.T) {
	runs := &fakeRuns{}
	tracker := &fakeTracker{}
	var notes []app.TaskProjection
	if err := trackedLaunch(app.Service{Starter: &fakeStarter{}, Runs: runs, Tracker: tracker}, &notes); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	want := []string{"started rerun-the-ci-matrix", "finished rerun-the-ci-matrix"}
	if strings.Join(tracker.seen, "|") != strings.Join(want, "|") {
		t.Fatalf("projections = %v, want %v", tracker.seen, want)
	}
	if len(runs.runs) != 1 {
		t.Fatalf("runs = %d, want exactly one", len(runs.runs))
	}
	if len(notes) != 2 || notes[1].Ref != "ENG-1" {
		t.Fatalf("notes = %+v", notes)
	}
}

func TestAFailedRunIsLeftStartedAndSaysSo(t *testing.T) {
	tracker := &fakeTracker{}
	var notes []app.TaskProjection
	svc := app.Service{Starter: &fakeStarter{exit: errors.New("exit status 1")}, Runs: &fakeRuns{}, Tracker: tracker}
	if err := trackedLaunch(svc, &notes); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(tracker.seen) != 1 || tracker.seen[0] != "started rerun-the-ci-matrix" {
		t.Fatalf("a failed run was projected past started: %v", tracker.seen)
	}
	if len(notes) != 2 || !strings.Contains(notes[1].Note, "left started") || !strings.Contains(notes[1].Note, "exit status 1") {
		t.Fatalf("notes = %+v", notes)
	}
}

func TestAnAgentThatNeverStartedIsLeftStartedAndSaysSo(t *testing.T) {
	tracker := &fakeTracker{}
	var notes []app.TaskProjection
	svc := app.Service{Starter: &fakeStarter{err: errors.New("no such binary")}, Runs: &fakeRuns{}, Tracker: tracker}
	if err := trackedLaunch(svc, &notes); err == nil {
		t.Fatal("expected the start's own error")
	}
	if len(tracker.seen) != 1 || len(notes) != 2 || !strings.Contains(notes[1].Note, "left started") {
		t.Fatalf("projections = %v, notes = %+v", tracker.seen, notes)
	}
}

// The run log is the record and the issue a copy: a run the log refused is not
// marked done downstream.
func TestARunTheLogRefusedIsNotProjectedAsFinished(t *testing.T) {
	tracker := &fakeTracker{}
	var notes []app.TaskProjection
	svc := app.Service{Starter: &fakeStarter{}, Runs: &fakeRuns{err: errors.New("disk full")}, Tracker: tracker}
	if err := trackedLaunch(svc, &notes); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(tracker.seen) != 1 || len(notes) != 2 || !strings.Contains(notes[1].Note, "not recorded") {
		t.Fatalf("projections = %v, notes = %+v", tracker.seen, notes)
	}
}

// An absent credential is no tracker, and no tracker is silence: the launch
// runs, its one run is written, and nobody is told anything.
func TestALaunchWithNoTrackerConfiguredProjectsAndSaysNothing(t *testing.T) {
	runs := &fakeRuns{}
	var notes []app.TaskProjection
	if err := trackedLaunch(app.Service{Starter: &fakeStarter{}, Runs: runs}, &notes); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(runs.runs) != 1 {
		t.Fatalf("runs = %d, want exactly one", len(runs.runs))
	}
	if len(notes) != 0 {
		t.Fatalf("an unconfigured tracker said %+v", notes)
	}
}

func TestATrackerThatRefusedIsANoteAndNeverAFailedLaunch(t *testing.T) {
	runs := &fakeRuns{}
	tracker := &fakeTracker{startErr: errors.New("linear: 401"), finishErr: errors.New("linear: 401")}
	var notes []app.TaskProjection
	if err := trackedLaunch(app.Service{Starter: &fakeStarter{}, Runs: runs, Tracker: tracker}, &notes); err != nil {
		t.Fatalf("a refused projection failed the launch: %v", err)
	}
	if len(runs.runs) != 1 || runs.runs[0].Err != nil {
		t.Fatalf("runs = %+v", runs.runs)
	}
	if len(notes) != 2 || !strings.Contains(notes[0].Note, "401") || !strings.Contains(notes[1].Note, "401") {
		t.Fatalf("notes = %+v", notes)
	}
}

// A launch that carries no saved task is not the tracker's business.
func TestALaunchWithNoSavedTaskIsNeverProjected(t *testing.T) {
	tracker := &fakeTracker{}
	svc := app.Service{Starter: &fakeStarter{}, Runs: &fakeRuns{}, Tracker: tracker}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(tracker.seen) != 0 {
		t.Fatalf("projections = %v", tracker.seen)
	}
}
