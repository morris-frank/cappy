package app

import (
	"context"
	"strconv"
	"strings"
)

// Tasks is the saved-task library as the worker's board row says it: one
// line of counts spelled as the tasks tab's TaskCounts — saved, running,
// done, and unknown where any is — over the open tasks by title, in a frame
// of their own that scrolls, each pressed to open its file. Unread is why the
// row was not read, drawn "Tasks unknown" and never zero; the zero value
// draws nothing. Nothing in it writes or starts: a task is started from the
// board, never from the popover.
type Tasks struct {
	Read   bool
	Unread string
	// Saved, Running, Done and Unknown are TaskCounts' buckets.
	Saved, Running, Done, Unknown int
	// Open is the saved and running tasks, in the library's order.
	Open []OpenTask
}

// OpenTask is one task not yet done, by title, Words what a launch of it
// would be handed.
type OpenTask struct {
	Title   string
	Running bool
	Words   string
	// Open hands the task's file to the desktop's opener; nil draws it
	// unpressable, OpenWhy its tooltip.
	Open    func(context.Context)
	OpenWhy string
}

// TasksView is the page's tasks: Counts, or Unread in their place, and Open.
type TasksView struct {
	Shown  bool       `json:"shown"`
	Counts string     `json:"counts"`
	Unread string     `json:"unread,omitempty"`
	Open   []TaskView `json:"open"`
}

// TaskView is one open task's row, Words its tooltip.
type TaskView struct {
	Title   string `json:"title"`
	Running bool   `json:"running,omitempty"`
	Words   string `json:"words,omitempty"`
	Action  string `json:"action,omitempty"`
	Why     string `json:"why,omitempty"`
}

func (t Tasks) view(a Actions) TasksView {
	v := TasksView{Open: []TaskView{}}
	switch {
	case !t.Read && t.Unread == "":
		return v
	case !t.Read:
		v.Shown, v.Counts, v.Unread = true, "Tasks unknown", t.Unread
		return v
	}
	v.Shown, v.Counts = true, t.counts()
	for _, o := range t.Open {
		v.Open = append(v.Open, TaskView{Title: o.Title, Running: o.Running, Words: o.Words, Action: a.press("task.open/"+o.Title, o.Open), Why: o.OpenWhy})
	}
	return v
}

// counts is TaskCounts in words, as the tasks tab draws them: every task
// unknown is that bucket alone, since zero running is a claim nobody made.
func (t Tasks) counts() string {
	if t.Unknown > 0 && t.Saved+t.Running+t.Done == 0 {
		return strconv.Itoa(t.Unknown) + " unknown"
	}
	parts := []string{strconv.Itoa(t.Saved) + " saved", strconv.Itoa(t.Running) + " running", strconv.Itoa(t.Done) + " done"}
	if t.Unknown > 0 {
		parts = append(parts, strconv.Itoa(t.Unknown)+" unknown")
	}
	return strings.Join(parts, " · ")
}
