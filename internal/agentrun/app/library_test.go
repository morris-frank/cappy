package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

type memoryLibrary struct{ saved []domain.SavedTask }

func (m *memoryLibrary) Save(task domain.SavedTask) error {
	m.saved = append(m.saved, task)
	return nil
}
func (m *memoryLibrary) List() ([]domain.SavedTask, error) { return m.saved, nil }
func (m *memoryLibrary) Get(string) (domain.SavedTask, bool, error) {
	return domain.SavedTask{}, false, nil
}
func (m *memoryLibrary) Delete(string) error { return nil }

type projector struct {
	ref  string
	err  error
	seen []domain.SavedTask
}

func (p *projector) ProjectTask(_ context.Context, task domain.SavedTask) (string, error) {
	p.seen = append(p.seen, task)
	return p.ref, p.err
}

func TestASavedTaskIsProjectedAsItIsSaved(t *testing.T) {
	lib := &memoryLibrary{}
	tracker := &projector{ref: "ENG-1"}

	task, projection, err := app.SaveTask(context.Background(), lib, tracker, "", "rerun it", "", time.Unix(0, 0))
	if err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	if len(tracker.seen) != 1 || tracker.seen[0].ID != task.ID {
		t.Fatalf("the projector saw %v", tracker.seen)
	}
	if projection.Ref != "ENG-1" || !projection.Attempted {
		t.Fatalf("projection = %+v", projection)
	}
}

// The rule the whole optionality exists for: a token nobody configured must
// not cost somebody the words they wrote down.
func TestATaskIsSavedWithNoTrackerConfigured(t *testing.T) {
	lib := &memoryLibrary{}

	task, projection, err := app.SaveTask(context.Background(), lib, nil, "", "rerun it", "", time.Unix(0, 0))
	if err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	if len(lib.saved) != 1 || lib.saved[0].ID != task.ID {
		t.Fatalf("the library holds %v", lib.saved)
	}
	if projection.Attempted || projection.Note == "" {
		t.Fatalf("projection = %+v", projection)
	}
}

func TestATrackerThatRefusedIsSaidAndIsNotAFailedSave(t *testing.T) {
	lib := &memoryLibrary{}
	tracker := &projector{err: errors.New("linear: 401")}

	task, projection, err := app.SaveTask(context.Background(), lib, tracker, "", "rerun it", "", time.Unix(0, 0))
	if err != nil {
		t.Fatalf("a refused projection failed the save: %v", err)
	}
	if len(lib.saved) != 1 || lib.saved[0].ID != task.ID {
		t.Fatalf("the library holds %v", lib.saved)
	}
	if !projection.Attempted || !strings.Contains(projection.Note, "401") {
		t.Fatalf("projection = %+v", projection)
	}
}

// storedLibrary holds tasks by id and counts writes, so a test can tell a
// no-op from a rewrite.
type storedLibrary struct {
	tasks  map[string]domain.SavedTask
	writes int
}

func (s *storedLibrary) Save(task domain.SavedTask) error {
	s.tasks[task.ID] = task
	s.writes++
	return nil
}
func (s *storedLibrary) List() ([]domain.SavedTask, error) { return nil, nil }
func (s *storedLibrary) Get(id string) (domain.SavedTask, bool, error) {
	task, ok := s.tasks[id]
	return task, ok, nil
}

func (s *storedLibrary) Delete(id string) error {
	delete(s.tasks, id)
	s.writes++
	return nil
}

type stubRuns struct {
	ran bool
	err error
}

func (r stubRuns) Ran(context.Context, domain.SavedTask) (bool, error) { return r.ran, r.err }

func TestAnUnexecutedTaskIsDeleted(t *testing.T) {
	lib := libraryHolding("ship-it")
	deleted, err := app.DeleteTask(context.Background(), lib, noSchedules(), &memoryMarks{}, stubRuns{}, "ship-it")
	if err != nil || deleted.ID != "ship-it" {
		t.Fatalf("DeleteTask = %+v, %v", deleted, err)
	}
	if _, held := lib.tasks["ship-it"]; held {
		t.Error("the task is still in the library")
	}
}

// Each of the four things that means a task was acted on refuses the delete
// and writes nothing, and a question nobody could answer refuses it too.
func TestATaskSomethingActedOnIsNotDeleted(t *testing.T) {
	unreadable := errors.New("run log unreadable")
	for name, c := range map[string]struct {
		done      bool
		schedules *storedSchedules
		marks     *memoryMarks
		runs      stubRuns
		want      error
	}{
		"done":      {done: true, want: app.ErrTaskExecuted},
		"scheduled": {schedules: hourly("ship-it"), want: app.ErrTaskExecuted},
		"fired":     {marks: &memoryMarks{at: map[string]time.Time{"ship-it": fireCreated}}, want: app.ErrTaskExecuted},
		"launched":  {runs: stubRuns{ran: true}, want: app.ErrTaskExecuted},
		"unknown":   {runs: stubRuns{err: unreadable}, want: unreadable},
	} {
		t.Run(name, func(t *testing.T) {
			lib := libraryHolding("ship-it")
			if c.done {
				lib.tasks["ship-it"] = domain.SavedTask{ID: "ship-it", Done: fireCreated, PullRequest: finishingPR}
			}
			if c.schedules == nil {
				c.schedules = noSchedules()
			}
			if c.marks == nil {
				c.marks = &memoryMarks{}
			}
			_, err := app.DeleteTask(context.Background(), lib, c.schedules, c.marks, c.runs, "ship-it")
			if !errors.Is(err, c.want) {
				t.Fatalf("DeleteTask = %v, want %v", err, c.want)
			}
			if lib.writes != 0 {
				t.Error("a refused delete wrote to the library")
			}
		})
	}
}

func TestDeletingATaskTheLibraryDoesNotHoldIsRefused(t *testing.T) {
	_, err := app.DeleteTask(context.Background(), libraryHolding(), noSchedules(), &memoryMarks{}, stubRuns{}, "gone")
	if !errors.Is(err, app.ErrUnknownSavedTask) {
		t.Fatalf("DeleteTask = %v", err)
	}
}

const finishingPR = "https://github.com/morris-frank/cappy/pull/465"

func libraryHolding(ids ...string) *storedLibrary {
	lib := &storedLibrary{tasks: map[string]domain.SavedTask{}}
	for _, id := range ids {
		lib.tasks[id] = domain.SavedTask{ID: id, Title: id, Prompt: "do " + id}
	}
	return lib
}

func TestADoneTaskRecordsWhenAndThePullRequestThatFinishedIt(t *testing.T) {
	lib := libraryHolding("ship-it")
	at := time.Unix(1_800_000_000, 0)

	done, _, err := app.MarkTaskDone(context.Background(), lib, nil, "ship-it", finishingPR, at)
	if err != nil {
		t.Fatalf("MarkTaskDone: %v", err)
	}
	stored := lib.tasks["ship-it"]
	if !stored.Done.Equal(at) || stored.PullRequest != finishingPR || done != stored {
		t.Fatalf("stored %+v, answered %+v", stored, done)
	}
}

// The library holds ids longer than SavedTaskIDMaxLen, written before or
// around NewSavedTask; the corpus defines the contract, so they are found.
func TestATaskWithALongerIDThanNewSavedTaskMintsCanBeMarked(t *testing.T) {
	id := "plan-record-the-operator-s-answers-of-2026-09-25-third-round"
	lib := libraryHolding(id)
	if _, _, err := app.MarkTaskDone(context.Background(), lib, nil, id, finishingPR, time.Unix(0, 0)); err != nil {
		t.Fatalf("MarkTaskDone(%d-char id): %v", len(id), err)
	}
}

func TestMarkingAnUnknownTaskOrANonURLIsRefused(t *testing.T) {
	for _, tt := range []struct {
		name, id, pr string
		want         error
	}{
		{"unknown slug", "nobody-saved-this", finishingPR, app.ErrUnknownSavedTask},
		{"not a slug", "../ship-it", finishingPR, app.ErrUnknownSavedTask},
		{"a number", "ship-it", "465", domain.ErrNotAPullRequestURL},
		{"no scheme", "ship-it", "github.com/morris-frank/cappy/pull/465", domain.ErrNotAPullRequestURL},
		{"not http", "ship-it", "ftp://example.com/pull/1", domain.ErrNotAPullRequestURL},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lib := libraryHolding("ship-it")
			_, _, err := app.MarkTaskDone(context.Background(), lib, nil, tt.id, tt.pr, time.Unix(0, 0))
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if lib.writes != 0 {
				t.Fatal("a refused mark wrote the library")
			}
		})
	}
}

func TestADoneTaskMarkedWithAnotherPullRequestIsAConflict(t *testing.T) {
	lib := libraryHolding("ship-it")
	if _, _, err := app.MarkTaskDone(context.Background(), lib, nil, "ship-it", finishingPR, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	_, _, err := app.MarkTaskDone(context.Background(), lib, nil, "ship-it", finishingPR+"0", time.Unix(2, 0))
	if !errors.Is(err, domain.ErrDoneByAnotherPullRequest) {
		t.Fatalf("err = %v, want ErrDoneByAnotherPullRequest", err)
	}
	if lib.tasks["ship-it"].PullRequest != finishingPR || lib.writes != 1 {
		t.Fatalf("the first mark was replaced: %+v", lib.tasks["ship-it"])
	}
}

func TestRemarkingWithTheSamePullRequestChangesNothing(t *testing.T) {
	lib := libraryHolding("ship-it")
	tracker := &fakeTracker{}
	if _, _, err := app.MarkTaskDone(context.Background(), lib, tracker, "ship-it", finishingPR, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.MarkTaskDone(context.Background(), lib, tracker, "ship-it", finishingPR, time.Unix(2, 0)); err != nil {
		t.Fatalf("re-marking with the same pull request: %v", err)
	}
	if lib.writes != 1 || !lib.tasks["ship-it"].Done.Equal(time.Unix(1, 0)) || len(tracker.seen) != 1 {
		t.Fatalf("a no-op wrote or projected: writes %d, %+v, projections %v", lib.writes, lib.tasks["ship-it"], tracker.seen)
	}
}

func TestADoneTaskMovesItsIssueToCompleted(t *testing.T) {
	lib := libraryHolding("ship-it")
	tracker := &fakeTracker{}
	_, projection, err := app.MarkTaskDone(context.Background(), lib, tracker, "ship-it", finishingPR, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(tracker.seen) != 1 || tracker.seen[0] != "finished ship-it" {
		t.Fatalf("projections = %v", tracker.seen)
	}
	if projection.Ref != "ENG-1" || !projection.Attempted {
		t.Fatalf("projection = %+v", projection)
	}
}

func TestADoneTaskWithNoTrackerOrARefusedOneIsStillDone(t *testing.T) {
	lib := libraryHolding("ship-it", "ship-that")

	_, silent, err := app.MarkTaskDone(context.Background(), lib, nil, "ship-it", finishingPR, time.Unix(1, 0))
	if err != nil || silent != (app.TaskProjection{}) {
		t.Fatalf("no tracker: err %v, projection %+v; want silence", err, silent)
	}

	refusing := &fakeTracker{finishErr: errors.New("linear: 401")}
	_, noted, err := app.MarkTaskDone(context.Background(), lib, refusing, "ship-that", finishingPR, time.Unix(1, 0))
	if err != nil {
		t.Fatalf("a refused projection failed the mark: %v", err)
	}
	if !noted.Attempted || !strings.Contains(noted.Note, "401") {
		t.Fatalf("projection = %+v", noted)
	}
	if !lib.tasks["ship-it"].IsDone() || !lib.tasks["ship-that"].IsDone() {
		t.Fatalf("library = %+v", lib.tasks)
	}
}

func TestSaveTaskRecordsTheOriginItsCallerNames(t *testing.T) {
	lib := &memoryLibrary{}
	task, _, err := app.SaveTask(context.Background(), lib, nil, "", "rerun it", app.OriginBoard, time.Unix(0, 0))
	if err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	if task.Origin != domain.OriginBoard || len(lib.saved) != 1 || lib.saved[0].Origin != domain.OriginBoard {
		t.Fatalf("origin = %q, stored %+v; want board", task.Origin, lib.saved)
	}
}

func TestTwoSavesWhoseTitlesSlugAlikeKeepBothTasks(t *testing.T) {
	lib := &storedLibrary{tasks: map[string]domain.SavedTask{}}
	now := time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)
	var ids []string
	for _, prompt := range []string{"Cappy signs in once, in the browser", "cappy signs in once in the browser!", "Cappy: signs in once in the browser?"} {
		task, _, err := app.SaveTask(context.Background(), lib, nil, "", prompt, app.OriginTerminal, now)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, task.ID)
	}
	want := []string{"cappy-signs-in-once-in-the-browser", "cappy-signs-in-once-in-the-browser-2", "cappy-signs-in-once-in-the-browser-3"}
	if strings.Join(ids, " ") != strings.Join(want, " ") || len(lib.tasks) != 3 {
		t.Fatalf("ids = %v, held %d", ids, len(lib.tasks))
	}
	if got := lib.tasks[want[0]].Prompt; got != "Cappy signs in once, in the browser" {
		t.Fatalf("the first task was replaced: %q", got)
	}
}

func TestAFreeIDForALongSlugStaysWithinTheMaximum(t *testing.T) {
	lib := &storedLibrary{tasks: map[string]domain.SavedTask{}}
	prompt := strings.Repeat("abcdefghi ", 8)
	first, _, _ := app.SaveTask(context.Background(), lib, nil, "", prompt, app.OriginTerminal, time.Now())
	second, _, err := app.SaveTask(context.Background(), lib, nil, "", prompt, app.OriginTerminal, time.Now())
	if err != nil || second.ID == first.ID || len(second.ID) > domain.SavedTaskIDMaxLen || !strings.HasSuffix(second.ID, "-2") {
		t.Fatalf("first %q, second %q, err %v", first.ID, second.ID, err)
	}
}

func TestASaveIsItsMembersUnlessAskedToBeShared(t *testing.T) {
	origin := app.OriginAPI.By("a@example.com")
	owned, _, err := app.SaveTask(context.Background(), &memoryLibrary{}, nil, "", "rerun it", origin, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	shared, _, err := app.SaveTask(context.Background(), &memoryLibrary{}, nil, "", "rerun it", origin, time.Unix(0, 0), app.Shared(true))
	if err != nil {
		t.Fatal(err)
	}
	if owned.Owner() != "a@example.com" || shared.Owner() != "" || !shared.Shared {
		t.Fatalf("owned by %q, shared by %q (%v); want a@example.com and nobody", owned.Owner(), shared.Owner(), shared.Shared)
	}
}

func TestASaveIsIdleOrHeldForReviewOnlyWhenAsked(t *testing.T) {
	origin := app.OriginAPI.By("a@example.com")
	plain, _, err := app.SaveTask(context.Background(), &memoryLibrary{}, nil, "", "rerun it", origin, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	asked, _, err := app.SaveTask(context.Background(), &memoryLibrary{}, nil, "", "rerun it", origin, time.Unix(0, 0), app.Idle(true), app.Review(true))
	if err != nil {
		t.Fatal(err)
	}
	if plain.Idle || plain.Review || !asked.Idle || !asked.Review {
		t.Fatalf("plain idle %v review %v, asked idle %v review %v", plain.Idle, plain.Review, asked.Idle, asked.Review)
	}
}
