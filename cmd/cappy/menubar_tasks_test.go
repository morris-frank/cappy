package main

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// The Loop section's task row is the board row's library, counted as TaskCounts counts
// it and listing the saved and running tasks; a refused row, a failed
// library or undecided states are unknown, never zero. An open task's words
// are drawn whole, and its file opens only for a worker on this machine.
func TestTheTasksSectionIsReadFromTheWorkersBoardRow(t *testing.T) {
	f := newFakeWorker(t)
	f.answer("board", map[string]any{surfaceapi.BoardSnapshot: tui.Snapshot{Tasks: tui.TaskList{Tasks: []tui.LibraryTask{
		{ID: "add-a-tab", Title: "Add a tab", State: tui.TaskSaved, Prompt: "Add a tab"},
		{Title: "Fix the sweep", State: tui.TaskRunning},
		{Title: "Shipped", State: tui.TaskDone},
	}}}})
	var opened []string
	local := false
	tasks := &deskTasks{
		boards: newBoardReader(f.worker), local: func() bool { return local }, dir: func() (string, error) { return "/data/tasks", nil },
		open: func(_ context.Context, path string) error { opened = append(opened, path); return nil },
	}
	read := func() menubar.Tasks { return tasks.with(func() menubar.Desk { return menubar.Desk{} })().Tasks }
	tasks.refresh(t.Context())
	remote := "The task is on the worker's machine"
	want := menubar.Tasks{Read: true, Saved: 1, Running: 1, Done: 1, Open: []menubar.OpenTask{
		{Title: "Add a tab", Words: "Add a tab", OpenWhy: remote},
		{Title: "Fix the sweep", Running: true, OpenWhy: remote},
	}}
	if got := read(); !reflect.DeepEqual(got, want) {
		t.Errorf("tasks = %+v, want %+v", got, want)
	}

	local = true
	got := read()
	if got.Open[0].OpenWhy != "" || got.Open[0].Open == nil {
		t.Fatalf("a local worker's task: %+v, want its file pressable", got.Open[0])
	}
	got.Open[0].Open(t.Context())
	if want := []string{filepath.Join("/data/tasks", "add-a-tab.json")}; !slices.Equal(opened, want) {
		t.Errorf("opened %q, want %q", opened, want)
	}

	if got, _ := tasksOf(tui.Snapshot{Failed: map[string]string{"Tasks": "no library"}}); got.Read || got.Unread == "" {
		t.Errorf("a failed library: %+v, want unread", got)
	}
	undecided := tui.Snapshot{Tasks: tui.TaskList{Tasks: []tui.LibraryTask{{Title: "a"}}, StateErr: errors.New("queue down")}}
	if got, _ := tasksOf(undecided); got.Unknown != 1 || got.Saved != 0 || got.Open != nil {
		t.Errorf("undecided states: %+v, want one unknown and none open", got)
	}

	f.refuse("board", 503, "no board")
	tasks.boards = newBoardReader(f.worker)
	tasks.refresh(t.Context())
	if got := read(); got.Read || got.Unread == "" {
		t.Errorf("a refused board: %+v, want unread", got)
	}
}
