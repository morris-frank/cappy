package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// questionsEvery is how often the menu reads the open questions: a read is a
// request to the worker, so the menu's own poll never makes it.
const questionsEvery = 30 * time.Second

// deskQuestions is the menu's Questions section: the active worker's
// question-list row, its answers the question-answer row, its Dismiss the
// question-dismiss row and its Open session
// session-focus's path. A refused read is unread, never the last reading or
// none.
type deskQuestions struct {
	read    func(ctx context.Context) (answer, error)
	answer  func(ctx context.Context, id, words string) (answer, error)
	dismiss func(ctx context.Context, id string) (answer, error)
	focus   func(ctx context.Context, session string) error
	now     func() time.Time

	mu   sync.Mutex
	held menubar.Questions
}

func newDeskQuestions(w *worker, boards *boardReader) *deskQuestions {
	return &deskQuestions{
		read: func(ctx context.Context) (answer, error) { return w.read(ctx, "question-list") },
		answer: func(ctx context.Context, id, words string) (answer, error) {
			return w.write(ctx, "question-answer", id, words)
		},
		dismiss: func(ctx context.Context, id string) (answer, error) { return w.write(ctx, "question-dismiss", id) },
		focus:   func(ctx context.Context, session string) error { return focusSession(ctx, w, boards, session) },
		now:     time.Now,
	}
}

func (q *deskQuestions) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		d := desk()
		q.mu.Lock()
		d.Questions = q.held
		q.mu.Unlock()
		d.Questions.Answer, d.Questions.Dismiss, d.Questions.Focus = q.answered, q.dismissed, q.focused
		return d
	}
}

// serve refreshes the questions every questionsEvery until ctx ends.
func (q *deskQuestions) serve(ctx context.Context) {
	for {
		q.refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(questionsEvery):
		}
	}
}

func (q *deskQuestions) refresh(ctx context.Context) {
	held := menubar.Questions{Unread: "Questions unread"}
	a, err := q.read(ctx)
	var data struct {
		Questions []tui.OpenQuestion `json:"questions"`
	}
	if err == nil {
		err = json.Unmarshal(a.Data, &data)
	}
	if err == nil {
		held = menubar.Questions{}
		for _, o := range data.Questions {
			held.Open = append(held.Open, menubar.Question{
				ID: o.ID, Text: o.Text, Lane: o.Scope, Age: agentrundomain.Ago(q.now().Sub(o.Asked)),
				Judged: o.Inferred, Command: o.Command, Session: o.Session, Options: o.Options, Restarts: o.Gone,
			})
		}
	} else {
		slog.InfoContext(ctx, "desk: read the open questions", "err", err)
	}
	q.mu.Lock()
	q.held = held
	q.mu.Unlock()
}

func (q *deskQuestions) answered(ctx context.Context, id, words string) {
	a, err := q.answer(ctx, id, words)
	if err != nil {
		slog.WarnContext(ctx, "desk: menu answers a question", "question", id, "err", err)
		return
	}
	slog.InfoContext(ctx, "desk: menu answered a question", "question", id, "said", a.Summary)
	q.refresh(ctx)
}

func (q *deskQuestions) dismissed(ctx context.Context, id string) {
	a, err := q.dismiss(ctx, id)
	if err != nil {
		slog.WarnContext(ctx, "desk: menu dismisses a question", "question", id, "err", err)
		return
	}
	slog.InfoContext(ctx, "desk: menu dismissed a question", "question", id, "said", a.Summary)
	q.refresh(ctx)
}

func (q *deskQuestions) focused(ctx context.Context, session string) {
	if err := q.focus(ctx, session); err != nil {
		slog.WarnContext(ctx, "desk: menu opens a session", "session", session, "err", err)
	}
}
