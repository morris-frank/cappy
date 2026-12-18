package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"

	"github.com/morris-frank/cappy/internal/platform/datadir"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// deskTasks is the Loop section's task row: the task library the active
// worker's board row carries, the read cappy launch's tasks tab draws, on the
// seat's cadence. It reads and presses nothing else, but for handing an open
// task's file to the desktop's opener where the worker is this machine's,
// writing nothing. A refused row, or a library the worker could not read, is
// unknown again, never zero.
type deskTasks struct {
	boards *boardReader
	// local is whether the active worker is on this machine.
	local func() bool
	// open hands a task's file to the desktop's opener; dir is the library
	// the file is in.
	open func(ctx context.Context, path string) error
	dir  func() (string, error)

	mu   sync.Mutex
	held menubar.Tasks
	// ids are held.Open's task ids, in its order.
	ids []string
}

func newDeskTasks(w *worker, boards *boardReader) *deskTasks {
	return &deskTasks{
		boards: boards, local: func() bool { return w.workers.active().local() }, open: openAudio,
		// cmd/cappy-worker's taskLibrary, which the desk does not link.
		dir: func() (string, error) { return datadir.Path("tasks") },
	}
}

func (t *deskTasks) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		d := desk()
		t.mu.Lock()
		d.Tasks = t.held
		d.Tasks.Open = append([]menubar.OpenTask(nil), t.held.Open...)
		ids := t.ids
		t.mu.Unlock()
		local := t.local()
		for i := range d.Tasks.Open {
			if !local {
				d.Tasks.Open[i].OpenWhy = "The task is on the worker's machine"
				continue
			}
			id := ids[i]
			d.Tasks.Open[i].Open = func(ctx context.Context) { t.openTask(ctx, id) }
		}
		return d
	}
}

func (t *deskTasks) openTask(ctx context.Context, id string) {
	dir, err := t.dir()
	if err == nil {
		// agentrun/adapter's Library.path.
		err = t.open(ctx, filepath.Join(dir, id+".json"))
	}
	if err != nil {
		slog.WarnContext(ctx, "desk: open task file", "task", id, "err", err)
	}
}

func (t *deskTasks) refresh(ctx context.Context) {
	b, err := t.boards.read(ctx)
	tasks, ids := menubar.Tasks{Unread: "Board unreadable"}, []string(nil)
	if err == nil {
		tasks, ids = tasksOf(b.Snapshot)
	}
	t.mu.Lock()
	t.held, t.ids = tasks, ids
	t.mu.Unlock()
}

// tasksOf is s's library as the row draws it, and each open task's id.
func tasksOf(s tui.Snapshot) (menubar.Tasks, []string) {
	if why, failed := s.Failed["Tasks"]; failed {
		return menubar.Tasks{Unread: "Library unreadable: " + why}, nil
	}
	c := s.Tasks.Counts()
	tasks := menubar.Tasks{Read: true, Saved: c.Saved, Running: c.Running, Done: c.Done, Unknown: c.Unknown}
	var ids []string
	for _, task := range s.Tasks.Tasks {
		if task.State == tui.TaskSaved || task.State == tui.TaskRunning {
			tasks.Open = append(tasks.Open, menubar.OpenTask{Title: task.Title, Running: task.State == tui.TaskRunning, Words: task.Prompt})
			ids = append(ids, task.ID)
		}
	}
	return tasks, ids
}
