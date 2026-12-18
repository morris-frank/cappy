package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// A failure travels as its words: a desk drawing a source that failed as one
// that was fine would be the board lying about what it consulted.
func TestASnapshotCarriesItsFailuresAcrossTheWire(t *testing.T) {
	t.Parallel()
	sent := Snapshot{
		Board: domain.Board{
			Repos:   []domain.Repo{{Name: "mario"}, {Name: "broken", Err: errors.New("not a repository")}},
			Sources: []domain.SourceState{{Name: domain.SourceGit}, {Name: domain.SourceGitHub, Err: errors.New("rate limited")}},
		},
		Tasks:  TaskList{Tasks: []LibraryTask{{ID: "t1", State: TaskSaved}}, StateErr: errors.New("run log unreadable")},
		Quota:  "quota board",
		Failed: map[string]string{"Plan": "PLAN is absent"},
	}
	raw, err := json.Marshal(sent)
	if err != nil {
		t.Fatal(err)
	}
	var got Snapshot
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Board.Repos[0].Err != nil || got.Board.Repos[1].Err == nil || got.Board.Repos[1].Err.Error() != "not a repository" {
		t.Errorf("repos = %+v", got.Board.Repos)
	}
	if got.Board.Sources[0].Err != nil || got.Board.Sources[1].Err == nil || got.Board.Sources[1].Err.Error() != "rate limited" {
		t.Errorf("sources = %+v", got.Board.Sources)
	}
	if got.Tasks.StateErr == nil || got.Tasks.Tasks[0].ID != "t1" || got.Quota != "quota board" {
		t.Errorf("tasks = %+v, quota %q", got.Tasks, got.Quota)
	}
}

// One frame's reads are one fetch, a failed reading is its own words, and an
// unreachable holder is every port's error rather than an empty board.
func TestARemoteReadsOneSnapshotAndSaysWhatFailed(t *testing.T) {
	t.Parallel()
	fetches := 0
	var down error
	r := NewRemote(func(context.Context) (Snapshot, error) {
		fetches++
		return Snapshot{Quota: "q", Failed: map[string]string{"Plan": "PLAN is absent"}}, down
	}, time.Minute)
	ctx := context.Background()
	if q, err := r.QuotaBoard(ctx); err != nil || q != "q" {
		t.Errorf("QuotaBoard = %q, %v", q, err)
	}
	if _, err := r.Plan(ctx); err == nil || err.Error() != "Plan: PLAN is absent" {
		t.Errorf("Plan error = %v", err)
	}
	if fetches != 1 {
		t.Errorf("fetched %d times for one frame", fetches)
	}
	down = errors.New("the worker at http://127.0.0.1:17082 is not answering")
	r.Invalidate()
	if _, err := r.Collect(ctx); !errors.Is(err, down) {
		t.Errorf("Collect error = %v, want the worker's", err)
	}
	if step := r.LoopStep(ctx); step.Phase != PhaseUnknown {
		t.Errorf("an unreachable worker's phase = %q, want unknown", step.Phase)
	}
}

// A seed is the first frame and no longer: the next frame, or an
// invalidation, reads anew.
func TestASeedAnswersTheFirstFrameOnly(t *testing.T) {
	t.Parallel()
	fetches := 0
	r := NewRemote(func(context.Context) (Snapshot, error) {
		fetches++
		return Snapshot{Quota: "fetched"}, nil
	}, 0)
	now := time.Date(2026, 10, 6, 9, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	ctx := context.Background()
	quota := func() string { q, _ := r.QuotaBoard(ctx); return q }

	r.Seed(Snapshot{Quota: "seeded"})
	if a, b := quota(), quota(); a != "seeded" || b != "seeded" || fetches != 0 {
		t.Errorf("the first frame read %q, %q with %d fetches, want the seed twice", a, b, fetches)
	}
	now = now.Add(FrameInterval)
	if q := quota(); q != "fetched" || fetches != 1 {
		t.Errorf("the next frame read %q with %d fetches, want one fetch", q, fetches)
	}
	r.Seed(Snapshot{Quota: "seeded"})
	r.Invalidate()
	if q := quota(); q != "fetched" {
		t.Errorf("after Invalidate read %q, want a fetch", q)
	}
}

// A fetch held the lock every port reads through, so a tab whose reading the
// worker had in hand waited on whichever fetch was running. A read arriving
// during one is answered by the snapshot held; only the first waits.
func TestARemoteReadDuringAFetchIsAnsweredByTheSnapshotHeld(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	fetches := 0
	r := NewRemote(func(context.Context) (Snapshot, error) {
		fetches++
		if fetches > 1 {
			<-release
		}
		return Snapshot{Plan: fmt.Sprint("plan ", fetches)}, nil
	}, 0)
	ctx := context.Background()
	if plan, err := r.Plan(ctx); err != nil || plan != "plan 1" {
		t.Fatalf("Plan = %q, %v", plan, err)
	}

	slow := make(chan string)
	go func() { plan, _ := r.Plan(ctx); slow <- plan }()
	for {
		r.mu.Lock()
		running := r.fetching != nil
		r.mu.Unlock()
		if running {
			break
		}
		time.Sleep(time.Millisecond)
	}
	answered := make(chan string, 1)
	go func() { plan, _ := r.Plan(ctx); answered <- plan }()
	select {
	case plan := <-answered:
		if plan != "plan 1" {
			t.Errorf("a read during the fetch drew %q, want the snapshot held", plan)
		}
	case <-time.After(5 * time.Second):
		t.Error("a read waited on the fetch running")
	}
	close(release)
	if plan := <-slow; plan != "plan 2" {
		t.Errorf("the fetching read drew %q, want its own", plan)
	}
}
