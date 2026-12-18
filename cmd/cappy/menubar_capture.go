package main

import (
	"context"
	"encoding/json"
	"log/slog"

	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	dictatedomain "github.com/morris-frank/cappy/internal/transform/dictate/domain"
)

// deskTyped is what the menu's typed entries save. A task is backlog-add's
// typed words, drafted on the worker as `cappy launch`'s n is, the team's
// where shared; tasks its lines, drafted as one set as its m's are. A failure
// is a log line.
type deskTyped struct {
	w    *worker
	keys map[dictatedomain.Target]menubar.Key
}

// newDeskTyped draws keys, the stored chords newDeskShortcuts read, beside
// its entries.
func newDeskTyped(w *worker, keys map[dictatedomain.Target]menubar.Key) deskTyped {
	return deskTyped{w: w, keys: keys}
}

func (t deskTyped) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		d := desk()
		d.Typed = menubar.Typed{
			Task: t.task, Tasks: t.tasks,
			TaskKey: t.keys[dictatedomain.Task], SharedKey: t.keys[dictatedomain.SharedTask],
		}
		return d
	}
}

func (t deskTyped) task(ctx context.Context, words string, shared bool) {
	var err error
	if shared {
		_, err = t.w.writeJSON(ctx, "backlog-add", map[string]any{"task": words, "shared": true})
	} else {
		_, err = t.w.write(ctx, "backlog-add", words)
	}
	if err != nil {
		slog.WarnContext(ctx, "desk: menu task not saved", "shared", shared, "err", err)
	}
}

// tasks saves each line as SaveTasks does, the worker saving the rest past a
// line that fails, which is its own log line.
func (t deskTyped) tasks(ctx context.Context, lines []string) {
	ans, err := t.w.writeJSON(ctx, "backlog-add", map[string][]string{"tasks": lines})
	if err != nil {
		slog.WarnContext(ctx, "desk: menu tasks not saved", "lines", len(lines), "err", err)
		return
	}
	var data struct {
		Lines []surfaceapi.BatchLine `json:"lines"`
	}
	if err := json.Unmarshal(ans.Data, &data); err != nil {
		slog.WarnContext(ctx, "desk: menu tasks' answer is not one", "err", err)
		return
	}
	for _, l := range data.Lines {
		if l.Error != "" {
			slog.WarnContext(ctx, "desk: menu task not saved", "line", l.Line, "err", l.Error)
		}
	}
}
