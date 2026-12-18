package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

type questionsHarness struct {
	board    boardQuestions
	launched []agentrun.SessionRequest
	started  []string
	live     workspacedomain.Liveness
}

func newQuestionsHarness(t *testing.T) *questionsHarness {
	t.Helper()
	root := t.TempDir()
	// The asking session's worktree exists, or the answer is refused.
	if err := os.MkdirAll(filepath.Join(root, "morris-frank", "cappy"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := adapter.Questions{Dir: filepath.Join(t.TempDir(), "questions")}
	asked := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	for _, q := range []agentrundomain.Question{
		{
			ID: "q1", Session: agentrundomain.QuestionSession{ID: "s1", WorkDir: filepath.Join(root, "morris-frank", "cappy"), Agent: "claude", Credential: "milo"},
			Text: "Which store?", Options: []string{"SQLite", "the bucket"}, Kind: agentrundomain.QuestionChoice, Asked: asked, Source: agentrundomain.QuestionMarked,
		},
		{
			ID: "q2", Session: agentrundomain.QuestionSession{WorkDir: root, Agent: "claude"},
			Text: "Name it?", Kind: agentrundomain.QuestionOpen, Asked: asked.Add(time.Hour), Source: agentrundomain.QuestionInferred,
		},
		{
			ID: "q3", Session: agentrundomain.QuestionSession{ID: "s3", WorkDir: root, Agent: "claude"},
			Text: "Done already?", Options: []string{"yes", "no"}, Kind: agentrundomain.QuestionYesNo, Asked: asked, Source: agentrundomain.QuestionMarked,
		},
	} {
		if err := store.Record(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.MarkAnswered("q3", "yes", asked); err != nil {
		t.Fatal(err)
	}
	h := &questionsHarness{live: workspacedomain.LivenessDead}
	h.board = boardQuestions{
		store: store, root: root, now: func() time.Time { return asked.Add(2 * time.Hour) },
		live: func(context.Context, string, string) workspacedomain.Liveness { return h.live },
		launch: func(_ context.Context, req agentrun.SessionRequest) error {
			h.launched = append(h.launched, req)
			return nil
		},
		restart: func(_ context.Context, title, prompt string) (string, error) {
			h.started = append(h.started, title+"\n"+prompt)
			return "claude is on it", nil
		},
	}
	return h
}

// The tab reads every unanswered question the store holds, scoped under the
// workspace, with its kind, its session and that session measured.
func TestTheBoardReadsEveryOpenQuestionFromAgentrunsStore(t *testing.T) {
	h := newQuestionsHarness(t)
	got, err := h.board.OpenQuestions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("read %d questions, want the 2 open ones: %+v", len(got), got)
	}
	byID := map[string]tui.OpenQuestion{}
	for _, q := range got {
		byID[q.ID] = q
	}
	if q := byID["q1"]; q.Scope != "morris-frank/cappy" || q.Kind != tui.QuestionChoice || q.Session != "s1" || q.Live != workspacedomain.LivenessDead {
		t.Errorf("q1 read as %+v", q)
	}
	if q := byID["q2"]; q.Scope != "workspace root" || !q.Inferred || q.Session != "" || q.Live != workspacedomain.LivenessUnknown {
		t.Errorf("q2 read as %+v", q)
	}
}

// An answer is agentrun's AnswerQuestion: the question is marked and the
// session resumed under its own subscription, with a fresh prompt beside it.
func TestAnAnswerFromTheBoardIsAgentrunsAnswerQuestion(t *testing.T) {
	h := newQuestionsHarness(t)
	if _, err := h.board.AnswerQuestion(context.Background(), "q1", "SQLite"); err != nil {
		t.Fatal(err)
	}
	if len(h.launched) != 1 || h.launched[0].ResumeSession != "s1" || h.launched[0].ResumeCredential != "milo" ||
		h.launched[0].Prompt != "SQLite" || !strings.Contains(h.launched[0].FreshPrompt, "Which store?") {
		t.Fatalf("the answer launched %+v", h.launched)
	}
	if q, _, _ := h.board.store.Get("q1"); !q.IsAnswered() {
		t.Error("the question was not marked answered")
	}
}

// A session measured running at the press sends nothing, and says so in the
// tab's own refusal.
func TestARunningSessionRefusesTheBoardsAnswer(t *testing.T) {
	h := newQuestionsHarness(t)
	h.live = workspacedomain.LivenessRunning
	_, err := h.board.AnswerQuestion(context.Background(), "q1", "SQLite")
	if !errors.Is(err, tui.ErrSessionRunning) || len(h.launched) != 0 {
		t.Fatalf("a running session answered %v and launched %+v", err, h.launched)
	}
	if q, _, _ := h.board.store.Get("q1"); q.IsAnswered() {
		t.Error("a refused answer marked the question")
	}
}

// A question whose asking directory is gone is read so, and its answer is a
// task started now — the question answered, nothing resumed.
func TestAnAnswerWhoseDirectoryIsGoneStartsATaskAndAnswersTheQuestion(t *testing.T) {
	h := newQuestionsHarness(t)
	gone := filepath.Join(h.board.root, "fences", "fix-x", "morris-frank", "cappy")
	if err := h.board.store.Record(agentrundomain.Question{
		ID: "q4", Session: agentrundomain.QuestionSession{ID: "s4", WorkDir: gone, Agent: "claude"},
		Text: "Name it?", Kind: agentrundomain.QuestionOpen, Asked: h.board.now(), Source: agentrundomain.QuestionMarked,
	}); err != nil {
		t.Fatal(err)
	}
	open, err := h.board.OpenQuestions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range open {
		if q.Gone != (q.ID == "q4") {
			t.Errorf("%s read Gone = %v", q.ID, q.Gone)
		}
	}
	line, err := h.board.AnswerQuestion(t.Context(), "q4", "call it tui")
	if err != nil || !strings.Contains(line, "claude is on it") {
		t.Fatalf("AnswerQuestion = %q, %v", line, err)
	}
	if len(h.started) != 1 || !strings.Contains(h.started[0], "Name it?") || !strings.Contains(h.started[0], "call it tui") || len(h.launched) != 0 {
		t.Fatalf("started %q, launched %+v", h.started, h.launched)
	}
	if q, _, _ := h.board.store.Get("q4"); !q.IsAnswered() {
		t.Error("the question was left open")
	}
}

// A dismissal from the board is agentrun's DismissQuestion: the question
// leaves the open list, nothing is launched, and a second is refused.
func TestADismissalFromTheBoardClosesTheQuestionAndLaunchesNothing(t *testing.T) {
	h := newQuestionsHarness(t)
	line, err := h.board.DismissQuestion(t.Context(), "q1")
	if err != nil || !strings.Contains(line, "dismissed") {
		t.Fatalf("DismissQuestion = %q, %v", line, err)
	}
	if len(h.launched) != 0 {
		t.Fatalf("a dismissal launched %+v", h.launched)
	}
	open, err := h.board.OpenQuestions(t.Context())
	if err != nil || len(open) != 1 || open[0].ID != "q2" {
		t.Fatalf("open = %+v (%v), want only q2", open, err)
	}
	if _, err := h.board.DismissQuestion(t.Context(), "q1"); !errors.Is(err, agentrun.ErrQuestionDismissed) {
		t.Fatalf("second dismissal = %v, want ErrQuestionDismissed", err)
	}
}
