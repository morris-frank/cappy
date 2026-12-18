package main

import (
	"encoding/json"
	"strings"
	"testing"

	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

func typedBar(t deskTyped) menubar.Bar {
	return menubar.For(t.with(func() menubar.Desk { return menubar.Desk{} })())
}

func TestThePopoversTypedTaskIsBacklogAddAndSharedSaysSo(t *testing.T) {
	w := newFakeWorker(t)
	w.answer("backlog-add", map[string]any{})
	capturedLog(t)
	bar := typedBar(deskTyped{w: w.worker})

	bar.Actions.Run(t.Context(), "capture.task", "write the trial summary")
	bar.Actions.Run(t.Context(), "capture.shared", "ask the team")

	got := w.calls("backlog-add")
	if len(got) != 2 || len(w.heard) != 2 {
		t.Fatalf("the worker heard %+v, want two backlog-adds and nothing else", w.heard)
	}
	for i, want := range []map[string]any{{"task": "write the trial summary"}, {"task": "ask the team", "shared": true}} {
		var body map[string]any
		if err := json.Unmarshal(got[i].body, &body); err != nil {
			t.Fatal(err)
		}
		if len(body) != len(want) || body["task"] != want["task"] || body["shared"] != want["shared"] {
			t.Errorf("backlog-add %d = %v, want %v", i, body, want)
		}
	}
}

func TestThePopoversNewTasksIsOneBacklogAddAndAFailedLineIsLogged(t *testing.T) {
	w := newFakeWorker(t)
	w.answer("backlog-add", map[string]any{"lines": []map[string]any{
		{"line": "write the trial summary", "task": "t1", "title": "Write the trial summary"},
		{"line": "ask the team", "error": "the library refused it"},
		{"line": "book the lab", "task": "t3", "title": "Book the lab"},
	}})
	log := capturedLog(t)
	bar := typedBar(deskTyped{w: w.worker})

	bar.Actions.Run(t.Context(), "capture.task", "write the trial summary\n\nask the team\n  book the lab  ")

	got := w.calls("backlog-add")
	if len(got) != 1 || len(w.heard) != 1 {
		t.Fatalf("the worker heard %+v, want one backlog-add and nothing else", w.heard)
	}
	var body map[string][]string
	if err := json.Unmarshal(got[0].body, &body); err != nil {
		t.Fatal(err)
	}
	if want := []string{"write the trial summary", "ask the team", "book the lab"}; len(body) != 1 || strings.Join(body["tasks"], "|") != strings.Join(want, "|") {
		t.Errorf("backlog-add = %v, want tasks %q", body, want)
	}
	if out := log.String(); strings.Count(out, "menu task not saved") != 1 || !strings.Contains(out, "ask the team") {
		t.Errorf("log = %q, want one line for the failed line alone", out)
	}
}
