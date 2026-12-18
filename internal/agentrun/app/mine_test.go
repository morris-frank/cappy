package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

type verdicts struct {
	by  map[string]app.TaskVerdict
	err error
}

func (v verdicts) Verdicts(context.Context) (map[string]app.TaskVerdict, error) { return v.by, v.err }

func ownedLibrary() *memoryLibrary {
	at := time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)
	return &memoryLibrary{saved: []domain.SavedTask{
		{ID: "mine-saved", Title: "mine", Created: at, Origin: domain.OriginAPI.By("me@acme.example")},
		{ID: "mine-running", Origin: domain.OriginTelegram.By("Me@Acme.example")},
		{ID: "mine-done", Origin: domain.OriginAPI.By("me@acme.example"), PullRequest: "https://github.com/morris-frank/cappy/pull/1", Done: at},
		{ID: "mine-shared", Origin: domain.OriginAPI.By("me@acme.example"), Shared: true},
		{ID: "theirs", Origin: domain.OriginAPI.By("them@acme.example")},
		{ID: "nobodys", Origin: domain.OriginTerminal},
	}}
}

// A caller's own tasks are those Owner() names them for, under any surface's
// origin and in any case: never a shared task nor another's, and none for a
// caller nobody named.
func TestMineIsTheCallersOwnTasksAndNoOtherOrShared(t *testing.T) {
	queue := verdicts{by: map[string]app.TaskVerdict{"mine-running": app.VerdictRunning, "theirs": app.VerdictRunning}}
	got, err := app.MineTasks(t.Context(), ownedLibrary(), queue, "me@acme.example")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]app.TaskVerdict{"mine-saved": app.VerdictSaved, "mine-running": app.VerdictRunning, "mine-done": app.VerdictDone}
	if len(got) != len(want) {
		t.Fatalf("MineTasks = %+v, want exactly %v", got, want)
	}
	for _, task := range got {
		if status, ok := want[task.ID]; !ok || task.Status != status {
			t.Errorf("%s is %v, want %v (listed: %t)", task.ID, task.Status, status, ok)
		}
		if (task.ID == "mine-done") != (task.PullRequest != "") {
			t.Errorf("%s carries pull request %q", task.ID, task.PullRequest)
		}
	}
	if none, err := app.MineTasks(t.Context(), ownedLibrary(), queue, " "); err != nil || len(none) != 0 {
		t.Errorf("an unnamed caller was answered %+v, %v; want nothing", none, err)
	}
}

// A queue nobody could read leaves a task's status unknown, never saved; a
// done mark is a recorded fact and needs no queue.
func TestAnUnreadQueueIsAnUnknownStatusAndADoneMarkStillDone(t *testing.T) {
	got, err := app.MineTasks(t.Context(), ownedLibrary(), verdicts{err: errors.New("no run log")}, "me@acme.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range got {
		want := app.VerdictUnknown
		if task.ID == "mine-done" {
			want = app.VerdictDone
		}
		if task.Status != want {
			t.Errorf("%s is %v with the queue unread, want %v", task.ID, task.Status, want)
		}
	}
}
