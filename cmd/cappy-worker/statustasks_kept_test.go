package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// askedClaims is finishedClaims counting the run log's answers: one a claim
// per TaskStates read.
type askedClaims struct {
	finishedClaims
	mu    sync.Mutex
	asked int
}

func (a *askedClaims) ConsumedBy(ctx context.Context, tool, location, hash string) (bool, error) {
	a.mu.Lock()
	a.asked++
	a.mu.Unlock()
	return a.finishedClaims.ConsumedBy(ctx, tool, location, hash)
}

func (a *askedClaims) times() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.asked
}

// settleTree moves every path under root an hour back, as a data root
// nobody has written lately is.
func settleTree(t *testing.T, root string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	if err := filepath.Walk(root, func(path string, _ os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, old, old)
	}); err != nil {
		t.Fatalf("settle: %v", err)
	}
}

// The tasks tab read the whole library and asked the run log about every
// claim on each board read. An unmoved library, queue and run log now answer
// the states held, and a saved task, a queue move or a run recorded between
// two reads is seen by the second.
func TestKeptTaskStatesReadAgainOnlyWhenTheLibraryQueueOrRunLogMoved(t *testing.T) {
	root, states := taskFixture(t)
	asked := &askedClaims{finishedClaims: states.queue.Outcomes.(finishedClaims)}
	states.queue.Outcomes = asked
	runs := filepath.Join(root, "runs")
	if err := os.MkdirAll(runs, 0o755); err != nil {
		t.Fatal(err)
	}
	kept := &keptTaskStates{}
	read := func() tui.TaskList {
		t.Helper()
		list, err := kept.states(t.Context(), states, filepath.Join(root, "tasks"), filepath.Join(root, "queue"), runs)
		if err != nil || list.StateErr != nil {
			t.Fatalf("states: %v, %v", err, list.StateErr)
		}
		return list
	}
	readsSoFar := func() int { return asked.times() / 2 } // two claims per read

	settleTree(t, root)
	read()
	read()
	if got := readsSoFar(); got != 1 {
		t.Fatalf("read %d times with nothing moved, want 1", got)
	}

	task, err := domain.NewSavedTask("a new one", "please", domain.OriginBoard, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := states.library.Save(task); err != nil {
		t.Fatal(err)
	}
	if got := len(read().Tasks); got != 4 {
		t.Fatalf("listed %d tasks after a save, want 4", got)
	}

	settleTree(t, root)
	read()
	started := filepath.Join(root, "queue", "started", "2026-09-20 fix-the-flake.md")
	if err := os.Rename(started, filepath.Join(root, "queue", "2026-09-20 fix-the-flake.md")); err != nil {
		t.Fatal(err)
	}
	if state := stateByID(t, read())["fix-the-flake"]; state != tui.TaskSaved {
		t.Errorf("fix-the-flake is %v after its claim left started, want saved", state)
	}

	settleTree(t, root)
	read()
	before := asked.times()
	if err := os.WriteFile(filepath.Join(runs, "a.run.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	read()
	if asked.times() == before {
		t.Error("a run recorded between two reads was not read by the second")
	}
}

// A run log that is not a directory on this disk cannot be stamped, so
// nothing is kept and every read asks it.
func TestKeptTaskStatesKeepNothingWhereTheRunLogIsNoDirectory(t *testing.T) {
	root, states := taskFixture(t)
	asked := &askedClaims{finishedClaims: states.queue.Outcomes.(finishedClaims)}
	states.queue.Outcomes = asked
	settleTree(t, root)
	kept := &keptTaskStates{}
	for range 2 {
		if _, err := kept.states(t.Context(), states, filepath.Join(root, "tasks"), filepath.Join(root, "queue"), ""); err != nil {
			t.Fatal(err)
		}
	}
	if got := asked.times(); got != 4 {
		t.Errorf("asked the run log %d times over two reads, want 4", got)
	}
}
