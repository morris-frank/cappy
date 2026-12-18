package main

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// The section is the worker's question-list row; an answer is its
// question-answer row and Dismiss its question-dismiss row, each read again
// after; a refused read is unread.
func TestTheQuestionsSectionIsTheWorkersQuestionRows(t *testing.T) {
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	f := newFakeWorker(t)
	f.answer("question-list", map[string]any{"questions": []tui.OpenQuestion{
		{ID: "q1", Scope: "morris-frank/cappy", Asked: now.Add(-90 * time.Minute), Text: "Merge now?", Options: []string{"Yes", "No"}, Inferred: true, Session: "s1"},
	}})
	f.answer("question-answer", map[string]any{})
	f.answer("question-dismiss", map[string]any{})
	q := newDeskQuestions(f.worker, newBoardReader(f.worker))
	q.now = func() time.Time { return now }
	q.refresh(t.Context())
	got := q.with(func() menubar.Desk { return menubar.Desk{} })().Questions
	want := menubar.Question{ID: "q1", Text: "Merge now?", Lane: "morris-frank/cappy", Age: "1h30m", Judged: true, Session: "s1", Options: []string{"Yes", "No"}}
	if len(got.Open) != 1 || !reflect.DeepEqual(got.Open[0], want) {
		t.Fatalf("questions = %+v, want %+v", got.Open, want)
	}
	got.Answer(context.Background(), "q1", "Yes")
	got.Dismiss(context.Background(), "q1")
	if a, d := f.calls("question-answer"), f.calls("question-dismiss"); len(a) != 1 || len(d) != 1 || len(f.calls("question-list")) != 3 {
		t.Errorf("answer heard %d, dismiss %d, list read %d times, want once, once and three times", len(a), len(d), len(f.calls("question-list")))
	} else if body := string(a[0].body); !strings.Contains(body, `"q1"`) || !strings.Contains(body, `"Yes"`) {
		t.Errorf("answer sent %s, want the question and its answer", body)
	}

	f.refuse("question-list", 503, "down")
	q.refresh(t.Context())
	if got := q.with(func() menubar.Desk { return menubar.Desk{} })().Questions; got.Unread == "" || got.Open != nil {
		t.Errorf("a refused read: %+v, want unread", got)
	}
}
