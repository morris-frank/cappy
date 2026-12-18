package app

import (
	"context"
	"strings"
)

// Typed is the capture bar's task modes: Task, saved as yours, and Shared,
// released to the team, each typed in place and submitted. **None starts an
// agent**: a line is backlog-add's typed words, drafted as `cappy launch`'s
// n drafts them, and several lines are Tasks, one task each, drafted as one
// set as its m drafts them. The zero value draws none.
type Typed struct {
	Task  func(ctx context.Context, words string, shared bool)
	Tasks func(ctx context.Context, lines []string)
	// The keys are the stored global chords, zero where one is cleared: each
	// opens the popover on its mode.
	TaskKey, SharedKey Key
}

// CaptureMode is one of the capture bar's modes: its Label on the switch,
// the field's Placeholder, the Key that opens the popover on it, and the
// Action its words post.
type CaptureMode struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder"`
	Key         string `json:"key,omitempty"`
	Action      string `json:"action"`
}

func (t Typed) modes(a Actions) []CaptureMode {
	if t.Task == nil {
		return nil
	}
	mode := func(id, label, placeholder string, shared bool, key Key) CaptureMode {
		return CaptureMode{ID: id, Label: label, Placeholder: placeholder, Key: keyLabel(key), Action: a.add("capture."+id, func(ctx context.Context, words string) {
			t.save(ctx, words, shared)
		})}
	}
	return []CaptureMode{
		mode("task", "Task", "New task for your library…", false, t.TaskKey),
		mode("shared", "Shared", "New task for the team…", true, t.SharedKey),
	}
}

// save is words saved: one line a task, several lines (yours only) one task
// each, nothing at all where they are blank.
func (t Typed) save(ctx context.Context, words string, shared bool) {
	var lines []string
	for _, line := range strings.Split(words, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	switch {
	case len(lines) == 0:
	case len(lines) == 1 || shared || t.Tasks == nil:
		t.Task(ctx, strings.Join(lines, "\n"), shared)
	default:
		t.Tasks(ctx, lines)
	}
}

// hotkeys are the stored chords, each its mode's id.
func (t Typed) hotkeys() map[Key]string {
	out := map[Key]string{}
	if t.Task == nil {
		return out
	}
	for k, mode := range map[Key]string{t.TaskKey: "task", t.SharedKey: "shared"} {
		if k != (Key{}) {
			out[k] = mode
		}
	}
	return out
}
