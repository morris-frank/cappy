package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrunapp "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// finishedClaims is the run log as the queue asks it: a claim is finished when
// its file's location is one the log recorded a launch consuming.
type finishedClaims struct {
	done map[string]bool
	err  error
}

func (f finishedClaims) ConsumedBy(_ context.Context, _, location, _ string) (bool, error) {
	return f.done[location], f.err
}

// taskFixture is a data root holding three saved tasks — one never claimed,
// one claimed and still running, one claimed long ago and finished — and the
// run log's answer for the two claims.
func taskFixture(t *testing.T) (root string, states boardTaskStates) {
	t.Helper()
	root = t.TempDir()
	library := taskLibrary(root)
	created := time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC)
	origins := map[string]domain.TaskOrigin{"write the docs": domain.OriginBoard, "fix the flake": domain.OriginTelegram}
	for _, title := range []string{"write the docs", "fix the flake", "ship the board"} {
		task, err := domain.NewSavedTask(title, title+", please", origins[title], created)
		if err != nil {
			t.Fatal(err)
		}
		if err := library.Save(task); err != nil {
			t.Fatal(err)
		}
	}

	queueDir := filepath.Join(root, "queue")
	started := filepath.Join(queueDir, "started")
	if err := os.MkdirAll(started, 0o755); err != nil {
		t.Fatal(err)
	}
	finished := filepath.Join(started, "2026-08-01 ship-the-board.md")
	for _, path := range []string{filepath.Join(started, "2026-09-20 fix-the-flake.md"), finished} {
		if err := os.WriteFile(path, []byte("the prompt"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, boardTaskStates{
		library: library,
		queue:   adapter.Queue{Dir: queueDir, Outcomes: finishedClaims{done: map[string]bool{finished: true}}},
	}
}

func stateByID(t *testing.T, list tui.TaskList) map[string]tui.TaskState {
	t.Helper()
	out := map[string]tui.TaskState{}
	for _, task := range list.Tasks {
		out[task.ID] = task.State
	}
	return out
}

// Each state is the queue's verdict: a claim finished long ago is done and not
// running forever, one the run log has no outcome for is running, and a task
// nothing claimed is saved.
func TestEachSavedTaskIsInTheStateTheQueueReconciledItTo(t *testing.T) {
	_, states := taskFixture(t)
	list, err := states.TaskStates(t.Context())
	if err != nil || list.StateErr != nil {
		t.Fatalf("TaskStates: %v, %v", err, list.StateErr)
	}
	got := stateByID(t, list)
	want := map[string]tui.TaskState{
		"write-the-docs": tui.TaskSaved,
		"fix-the-flake":  tui.TaskRunning,
		"ship-the-board": tui.TaskDone,
	}
	for id, state := range want {
		if got[id] != state {
			t.Errorf("%s is %v, want %v", id, got[id], state)
		}
	}
}

// Each task reaches the tab with the origin the library recorded, and one
// saved before origins were recorded reaches it empty, which the tab draws
// as unknown.
func TestEachTaskReachesTheTabWithTheOriginTheLibraryRecorded(t *testing.T) {
	_, states := taskFixture(t)
	list, err := states.TaskStates(t.Context())
	if err != nil {
		t.Fatalf("TaskStates: %v", err)
	}
	want := map[string]string{"write-the-docs": "board", "fix-the-flake": "telegram", "ship-the-board": ""}
	for _, task := range list.Tasks {
		if task.Origin != want[task.ID] {
			t.Errorf("%s reached the tab from %q, want %q", task.ID, task.Origin, want[task.ID])
		}
	}
}

// Each task reaches the tab with the prompt a launch would be handed, so the
// preview draws it rather than saying none is recorded.
func TestEachTaskReachesTheTabWithItsPrompt(t *testing.T) {
	_, states := taskFixture(t)
	list, err := states.TaskStates(t.Context())
	if err != nil {
		t.Fatalf("TaskStates: %v", err)
	}
	for _, task := range list.Tasks {
		if want := task.Title + ", please"; task.Prompt != want {
			t.Errorf("%s reached the tab with prompt %q, want %q", task.ID, task.Prompt, want)
		}
	}
}

// The screen withholds Recover's drain; this pins that the verdict it reads is
// still the queue's own, and that the drain really was withheld.
func TestTheTaskLibraryScreenAgreesWithTheQueueAndDrainsNothing(t *testing.T) {
	root, states := taskFixture(t)
	before := snapshotTree(t, root)

	list, err := states.TaskStates(t.Context())
	if err != nil {
		t.Fatalf("TaskStates: %v", err)
	}
	if after := snapshotTree(t, root); !equalTrees(before, after) {
		t.Errorf("reading the task library wrote to the data root:\nbefore %v\nafter  %v", before, after)
	}

	recovered, err := states.queue.Recover(t.Context())
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	got := stateByID(t, list)
	for _, task := range recovered {
		want := tui.TaskRunning
		if task.Status == domain.StatusDone {
			want = tui.TaskDone
		}
		if got[task.ID] != want {
			t.Errorf("%s: the screen says %v and the queue says %v", task.ID, got[task.ID], want)
		}
	}
}

// A queue that could not consult the run log has decided nothing, so every
// task's state is unknown — never saved — and the list is still drawn.
func TestAQueueThatCouldNotAnswerLeavesEveryStateUnknown(t *testing.T) {
	for name, outcomes := range map[string]finishedClaims{
		"no run log":      {},
		"run log refused": {err: errors.New("the run log would not open")},
	} {
		t.Run(name, func(t *testing.T) {
			_, states := taskFixture(t)
			if outcomes.err == nil {
				states.queue.Outcomes = nil
			} else {
				states.queue.Outcomes = outcomes
			}
			list, err := states.TaskStates(t.Context())
			if err != nil {
				t.Fatalf("TaskStates: %v", err)
			}
			if list.StateErr == nil {
				t.Error("no reason is given for the states being unread")
			}
			if len(list.Tasks) != 3 {
				t.Fatalf("got %d tasks, want the library listed anyway", len(list.Tasks))
			}
			for _, task := range list.Tasks {
				if task.State != tui.TaskStateUnknown {
					t.Errorf("%s is %v, want unknown", task.ID, task.State)
				}
			}
		})
	}
}

// A task the library records done is done with its pull request, whether the
// queue never claimed it or could not answer at all.
func TestALibraryDoneMarkIsDoneWithItsPullRequestWhateverTheQueueSaid(t *testing.T) {
	const pr = "https://github.com/morris-frank/cappy/pull/466"
	for name, noRunLog := range map[string]bool{"queue answered": false, "queue could not answer": true} {
		t.Run(name, func(t *testing.T) {
			_, states := taskFixture(t)
			if _, _, err := agentrunapp.MarkTaskDone(t.Context(), states.library, nil, "write-the-docs", pr, time.Now()); err != nil {
				t.Fatal(err)
			}
			if noRunLog {
				states.queue.Outcomes = nil
			}
			list, err := states.TaskStates(t.Context())
			if err != nil {
				t.Fatalf("TaskStates: %v", err)
			}
			for _, task := range list.Tasks {
				if task.ID == "write-the-docs" && (task.State != tui.TaskDone || task.PullRequest != pr) {
					t.Errorf("write-the-docs is %v by %q, want done by %s", task.State, task.PullRequest, pr)
				}
				if task.ID != "write-the-docs" && task.PullRequest != "" {
					t.Errorf("%s carries a pull request nothing recorded: %q", task.ID, task.PullRequest)
				}
			}
		})
	}
}

func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			out[rel] = "dir"
			return nil
		}
		body, err := os.ReadFile(path)
		out[rel] = string(body)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func equalTrees(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A task is run when the queue holds a claim of its id or the run log holds an
// agent launch over its prompt's bytes, and only then; a run log that would
// not open is not an answer.
func TestATaskRanWhenTheQueueClaimedItOrALaunchConsumedItsPrompt(t *testing.T) {
	root, states := taskFixture(t)
	dir := filepath.Join(root, "runs")
	launched := seedArtifact(1, contenthash.String("write the docs, please"))
	seed(t, dir, completed(t, 1, agentrunapp.ToolAgentLaunch, "mario agent claude", launched))
	runs := boardTaskRuns{queue: states.queue, finder: runlogapp.NewFinder(runstore.New(localfs.New(dir)))}

	for id, want := range map[string]bool{"write-the-docs": true, "fix-the-flake": true} {
		task, _, _ := states.library.Get(id)
		if ran, err := runs.Ran(t.Context(), task); err != nil || ran != want {
			t.Errorf("%s: ran %v, %v; want %v", id, ran, err, want)
		}
	}
	if ran, err := runs.Ran(t.Context(), domain.SavedTask{ID: "never", Prompt: "never run"}); err != nil || ran {
		t.Errorf("an untouched task: ran %v, %v", ran, err)
	}
	runs.finder = nil
	if _, err := runs.Ran(t.Context(), domain.SavedTask{ID: "never", Prompt: "never run"}); err == nil {
		t.Error("an unopened run log answered")
	}
}
