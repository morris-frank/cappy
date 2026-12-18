// Package domain holds agentrun's invariants, which are the invariants of two
// things that were filed apart and are one: running a task, and invoking the
// agent that runs it. Task identity, queue state transitions and
// project/worktree naming live here beside how a named agent is invoked —
// Binding and Registry, in binding.go.
//
// They merged without a single name colliding, which is the evidence they
// belonged together: a task is only ever work for an agent, and an agent is
// only ever invoked for a task. Adding a third agent is still a change to the
// registry and nothing else — no caller (the CLI, the TUI, the Telegram
// daemon) names an agent's argv, only its name.
//
// No filesystem, network, or subprocess access — see AGENTS.md's dependency
// law.
package domain

import (
	"fmt"
	"strings"
	"time"
)

// Task is one unit of queued work: a prompt to hand a harness verbatim.
type Task struct {
	ID      string
	Date    time.Time
	Prompt  string
	Project string // empty until resolved
	Harness string // empty until resolved
	Status  Status
}

// Status is the task's position in the queue lifecycle.
type Status int

const (
	// StatusQueued is a task file not yet claimed by any picker.
	StatusQueued Status = iota
	// StatusStarted is claimed and durably recorded; a harness may or may
	// not have launched yet. Crash-safe: a started task is recoverable,
	// never silently lost.
	StatusStarted
	// StatusDone recorded a terminal outcome that survives the process.
	StatusDone
)

// WorktreeName returns the worktree directory name for a task, always
// "tasks-<id>" so it is derivable without consulting the store.
func WorktreeName(taskID string) string {
	return "tasks-" + taskID
}

// ParseTaskFilename splits a queue filename "YYYY-MM-DD <id>.md" into its
// date and id. The id is everything after the date prefix, extension
// stripped, e.g. "2026-08-13 host-kestra.md" -> id "host-kestra".
func ParseTaskFilename(name string) (Task, error) {
	base := strings.TrimSuffix(name, extOf(name))
	if len(base) < len("2006-01-02 ") {
		return Task{}, fmt.Errorf("task filename %q: too short to hold a date prefix and id", name)
	}
	datePart := base[:10]
	rest := base[10:]
	date, err := time.Parse("2006-01-02", datePart)
	if err != nil {
		return Task{}, fmt.Errorf("task filename %q: invalid date prefix: %w", name, err)
	}
	id := strings.TrimSpace(rest)
	if id == "" {
		return Task{}, fmt.Errorf("task filename %q: empty id after date prefix", name)
	}
	return Task{ID: id, Date: date, Status: StatusQueued}, nil
}

func extOf(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}
