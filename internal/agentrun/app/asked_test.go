package app_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// memoryQuestions is app.QuestionStore in memory, refusing a second answer as
// the file store does.
type memoryQuestions struct{ held map[string]domain.Question }

func newMemoryQuestions() *memoryQuestions {
	return &memoryQuestions{held: map[string]domain.Question{}}
}

func (m *memoryQuestions) Record(q domain.Question) error {
	if _, ok := m.held[q.ID]; ok {
		return fmt.Errorf("question %s already recorded", q.ID)
	}
	m.held[q.ID] = q
	return nil
}

func (m *memoryQuestions) Get(id string) (domain.Question, bool, error) {
	q, ok := m.held[id]
	return q, ok, nil
}

func (m *memoryQuestions) MarkAnswered(id, answer string, at time.Time) error {
	q, ok := m.held[id]
	switch {
	case !ok:
		return app.ErrUnknownQuestion
	case q.IsAnswered():
		return domain.ErrQuestionAnswered
	}
	q.Answer, q.Answered = answer, at
	m.held[id] = q
	return nil
}

func (m *memoryQuestions) MarkDismissed(id string, at time.Time) error {
	q, ok := m.held[id]
	switch {
	case !ok:
		return app.ErrUnknownQuestion
	case q.IsDismissed():
		return domain.ErrQuestionDismissed
	case q.IsAnswered():
		return domain.ErrQuestionAnswered
	}
	q.Dismissed = at
	m.held[id] = q
	return nil
}

const askingOutput = "Read the store.\nQUESTION: Which store should the sessions live in?\n1. SQLite\n2. the bucket\nEND QUESTION\n"

var askedAt = time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC)

func askingService(says string, questions app.QuestionStore) app.Service {
	return app.Service{
		Starter:   &fakeStarter{says: says},
		Runs:      &fakeRuns{},
		Questions: questions,
		Now:       func() time.Time { return askedAt },
	}
}

func TestAConcludedLaunchThatAskedRecordsTheQuestionBeforeItsCallerHearsItEnded(t *testing.T) {
	questions := newMemoryQuestions()
	var resume app.Resume
	var asked domain.Question
	var order []string
	err := askingService(askingOutput, questions).Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "move the sessions", WorkDir: "/x", MayAsk: true,
		OnResume: func(r app.Resume) { resume = r },
		OnAsked:  func(q domain.Question) { asked = q; order = append(order, "asked") },
		OnDone:   func(error) { order = append(order, "done") },
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if strings.Join(order, ",") != "asked,done" {
		t.Fatalf("callbacks = %q, want the question before the end", order)
	}
	held, found, _ := questions.Get(asked.ID)
	if !found || asked.ID == "" {
		t.Fatalf("question %+v was not recorded", asked)
	}
	want := domain.QuestionSession{ID: resume.Session, WorkDir: "/x", Agent: "claude"}
	if held.Session != want || resume.Session == "" {
		t.Errorf("session = %+v, want %+v", held.Session, want)
	}
	if held.Text != "Which store should the sessions live in?" || strings.Join(held.Options, "|") != "SQLite|the bucket" {
		t.Errorf("question = %q %q", held.Text, held.Options)
	}
	if held.Kind != domain.QuestionChoice || held.Source != domain.QuestionMarked || !held.Asked.Equal(askedAt) || held.IsAnswered() {
		t.Errorf("question = %+v, want a marked, unanswered choice asked now", held)
	}
}

func TestALaunchBlockedOnAccessRecordsAnAccessQuestionWithItsCommand(t *testing.T) {
	questions := newMemoryQuestions()
	var asked domain.Question
	said := "QUESTION: Cappy's Entra app needs CallTranscripts.Read.All with admin consent.\n" +
		"ACCESS: grant CallTranscripts.Read.All to cappy's app registration in Entra, with admin consent\nEND QUESTION\n"
	err := askingService(said, questions).Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "subscribe to ad hoc calls", WorkDir: "/x", MayAsk: true,
		OnAsked: func(q domain.Question) { asked = q },
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	held, _, _ := questions.Get(asked.ID)
	if held.Kind != domain.QuestionAccess || !strings.HasPrefix(held.Command, "grant CallTranscripts.Read.All") ||
		strings.Join(held.Options, "|") != "Done" {
		t.Errorf("question = %+v, want an access question with its command, answered Done", held)
	}
}

func TestALaunchThatAskedNothingRecordsNothing(t *testing.T) {
	questions := newMemoryQuestions()
	called := false
	err := askingService("done: the tests pass\n", questions).Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "x", WorkDir: "/x", MayAsk: true,
		OnAsked: func(domain.Question) { called = true },
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if called || len(questions.held) != 0 {
		t.Fatalf("a launch with no marker recorded %v", questions.held)
	}
}

func heldQuestion(store *memoryQuestions) domain.Question {
	return heldQuestionIn(store, "/")
}

func heldQuestionIn(store *memoryQuestions, workDir string) domain.Question {
	q := domain.Question{
		ID:      "0199-q",
		Session: domain.QuestionSession{ID: "0199-session", WorkDir: workDir, Agent: "claude", Credential: "business"},
		Text:    "Which store?", Options: []string{"SQLite", "the bucket"}, Kind: domain.QuestionChoice,
		Asked: askedAt, Source: domain.QuestionMarked,
	}
	_ = store.Record(q)
	return q
}

func TestAnAnswerResumesTheAskingSessionAndMarksTheQuestionAnswered(t *testing.T) {
	store := newMemoryQuestions()
	q := heldQuestion(store)
	var launched []app.SessionRequest
	launch := func(_ context.Context, req app.SessionRequest) error { launched = append(launched, req); return nil }
	at := askedAt.Add(time.Hour)

	if _, err := app.AnswerQuestion(context.Background(), store, app.Answer{Question: q.ID, Words: "SQLite", At: at, Launch: launch}); err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	if len(launched) != 1 {
		t.Fatalf("launched %d, want one", len(launched))
	}
	req := launched[0]
	if req.Agent != "claude" || req.WorkDir != "/" || req.Prompt != "SQLite" ||
		req.ResumeSession != "0199-session" || req.ResumeCredential != "business" {
		t.Errorf("request = %+v, want the session resumed under its own subscription with the answer", req)
	}
	// It asked once, so somebody reads it: it may ask again.
	if !req.MayAsk {
		t.Errorf("the resumed session may not ask")
	}
	if !strings.Contains(req.FreshPrompt, "Which store?") || !strings.Contains(req.FreshPrompt, "SQLite") {
		t.Errorf("fresh prompt = %q, want the question and the answer quoted", req.FreshPrompt)
	}
	if held, _, _ := store.Get(q.ID); held.Answer != "SQLite" || !held.Answered.Equal(at) {
		t.Errorf("held = %+v, want it answered", held)
	}

	_, err := app.AnswerQuestion(context.Background(), store, app.Answer{Question: q.ID, Words: "the bucket", At: at, Launch: launch})
	if !errors.Is(err, domain.ErrQuestionAnswered) || len(launched) != 1 {
		t.Fatalf("second answer = %v with %d launched, want it refused and nothing launched", err, len(launched))
	}
}

func TestAnAnswerIsRefusedWhileTheAskingSessionIsMeasuredRunning(t *testing.T) {
	store := newMemoryQuestions()
	q := heldQuestion(store)
	launched := 0
	_, err := app.AnswerQuestion(context.Background(), store, app.Answer{
		Question: q.ID, Words: "SQLite", At: askedAt,
		Running: func(domain.QuestionSession) bool { return true },
		Launch:  func(context.Context, app.SessionRequest) error { launched++; return nil },
	})
	if !errors.Is(err, app.ErrQuestionSessionRunning) || launched != 0 {
		t.Fatalf("err = %v, launched %d, want refused with nothing launched", err, launched)
	}
	if held, _, _ := store.Get(q.ID); held.IsAnswered() {
		t.Fatalf("a refused answer marked the question answered")
	}
}

// A fence worktree is removed once its lane merges, and the question its
// session asked outlives it: the answer is refused in words naming the
// directory, before anything starts a process in it, and the question stays
// open.
func TestAnAnswerIsRefusedWhenTheAskingSessionsWorktreeIsGone(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "fences", "fix-x", "morris-frank", "cappy")
	store := newMemoryQuestions()
	q := heldQuestionIn(store, gone)
	launched := 0
	_, err := app.AnswerQuestion(context.Background(), store, app.Answer{
		Question: q.ID, Words: "SQLite", At: askedAt,
		// What the real starter meets in a directory that is gone.
		Launch: func(_ context.Context, req app.SessionRequest) error {
			launched++
			_, err := os.Stat(req.WorkDir)
			return fmt.Errorf("launch %q: chdir %s: %w", req.Agent, req.WorkDir, err)
		},
	})
	if !errors.Is(err, app.ErrQuestionWorkDirGone) || !strings.Contains(err.Error(), gone) || launched != 0 {
		t.Fatalf("err = %v, launched %d, want ErrQuestionWorkDirGone naming %s with nothing launched", err, launched, gone)
	}
	if held, _, _ := store.Get(q.ID); held.IsAnswered() {
		t.Fatalf("a refused answer marked the question answered")
	}
}

// Where the caller can start work, an answer whose asking session's
// directory is gone still lands: saved as a task and started now, outside the
// loop, told the question, the answer and where it was asked, and the
// question is answered, so it leaves every list.
func TestAnAnswerWhoseWorktreeIsGoneStartsTheAnswerAsATask(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "fences", "fix-x", "morris-frank", "cappy")
	store := newMemoryQuestions()
	q := heldQuestionIn(store, gone)
	launched := 0
	var title, prompt string
	_, err := app.AnswerQuestion(context.Background(), store, app.Answer{
		Question: q.ID, Words: "SQLite", At: askedAt,
		Launch: func(context.Context, app.SessionRequest) error { launched++; return nil },
		Restart: func(_ context.Context, t, p string) error {
			title, prompt = t, p
			return nil
		},
	})
	if err != nil || launched != 0 {
		t.Fatalf("err = %v, launched %d, want the answer started as a task and no resume", err, launched)
	}
	if !strings.Contains(title, "Which store?") {
		t.Errorf("title = %q, want the question", title)
	}
	for _, want := range []string{"Which store?", "SQLite", gone} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt = %q, want it to carry %q", prompt, want)
		}
	}
	if held, _, _ := store.Get(q.ID); held.Answer != "SQLite" {
		t.Errorf("held = %+v, want it answered", held)
	}
	if !app.Restarts(q) {
		t.Errorf("Restarts = false for a question whose directory is gone")
	}
}

// A session measured running is refused even where its directory is gone:
// the restart is for an ended session's answer, never a second worker.
func TestARunningSessionIsRefusedBeforeAnyRestart(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	store := newMemoryQuestions()
	q := heldQuestionIn(store, gone)
	restarted := 0
	_, err := app.AnswerQuestion(context.Background(), store, app.Answer{
		Question: q.ID, Words: "SQLite", At: askedAt,
		Running: func(domain.QuestionSession) bool { return true },
		Launch:  func(context.Context, app.SessionRequest) error { return nil },
		Restart: func(context.Context, string, string) error { restarted++; return nil },
	})
	if !errors.Is(err, app.ErrQuestionSessionRunning) || restarted != 0 {
		t.Fatalf("err = %v, restarted %d, want refused with nothing started", err, restarted)
	}
}

func TestAnAnswerToAQuestionNothingRecordedIsRefused(t *testing.T) {
	_, err := app.AnswerQuestion(context.Background(), newMemoryQuestions(), app.Answer{
		Question: "0199-none", Words: "x", Launch: func(context.Context, app.SessionRequest) error { return nil },
	})
	if !errors.Is(err, app.ErrUnknownQuestion) {
		t.Fatalf("err = %v, want ErrUnknownQuestion", err)
	}
}

// fakeQuestionJudge answers the unmarked-question judgment and counts what it was
// asked.
type fakeQuestionJudge struct {
	q        app.Question
	declined string
	asked    []string
}

func (f *fakeQuestionJudge) JudgeQuestion(_ context.Context, said string) (app.Question, string) {
	f.asked = append(f.asked, said)
	return f.q, f.declined
}

func TestAMarkedQuestionIsNeverJudged(t *testing.T) {
	questions := newMemoryQuestions()
	judge := &fakeQuestionJudge{q: app.Question{Text: "a question the judge made up"}}
	var asked domain.Question
	err := askingService(askingOutput, app.JudgedQuestions{QuestionStore: questions, Judge: judge}).Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "x", WorkDir: "/x", MayAsk: true,
		OnAsked: func(q domain.Question) { asked = q },
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(judge.asked) != 0 {
		t.Fatalf("the judge was asked %q about a marked question", judge.asked)
	}
	if asked.Source != domain.QuestionMarked || asked.Inferred() || asked.Text != "Which store should the sessions live in?" {
		t.Fatalf("recorded %+v, want the marked question", asked)
	}
}

func TestAnUnmarkedEndingTheJudgeReadsAsAQuestionIsRecordedInferred(t *testing.T) {
	questions := newMemoryQuestions()
	judge := &fakeQuestionJudge{q: app.Question{Text: "Shall I push it?", Options: []string{"Yes", "No"}}}
	var asked domain.Question
	err := askingService("the branch is ready.\n\nShall I push it?\n", app.JudgedQuestions{QuestionStore: questions, Judge: judge}).Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "x", WorkDir: "/x", MayAsk: true,
		OnAsked: func(q domain.Question) { asked = q },
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(judge.asked) != 1 || !strings.Contains(judge.asked[0], "Shall I push it?") {
		t.Fatalf("the judge was asked %q, want the session's last words once", judge.asked)
	}
	held, found, _ := questions.Get(asked.ID)
	if !found || !held.Inferred() || held.Kind != domain.QuestionYesNo || held.Text != "Shall I push it?" {
		t.Fatalf("recorded %+v, want an inferred yes-no question", held)
	}
}

func TestADeclinedOrFailedJudgmentRecordsNothingAndSaysWhyOnlyToItsLog(t *testing.T) {
	for _, tc := range []struct {
		name  string
		judge *fakeQuestionJudge
		exit  error
		heard string
	}{
		{"a declined judgment", &fakeQuestionJudge{q: app.Question{Text: "a guess"}, declined: "no OpenRouter key configured"}, nil, "no OpenRouter key configured"},
		{"a failed launch", &fakeQuestionJudge{q: app.Question{Text: "a guess"}}, errors.New("exit status 1"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			questions := newMemoryQuestions()
			var heard []string
			service := askingService("Shall I push it?\n", app.JudgedQuestions{
				QuestionStore: questions, Judge: tc.judge,
				OnDeclined: func(why string) { heard = append(heard, why) },
			})
			service.Starter = &fakeStarter{says: "Shall I push it?\n", exit: tc.exit}
			_ = service.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/x", MayAsk: true})

			if len(questions.held) != 0 {
				t.Fatalf("recorded %v, want nothing", questions.held)
			}
			if strings.Join(heard, "|") != tc.heard {
				t.Fatalf("the log heard %q, want %q", heard, tc.heard)
			}
		})
	}
}

// A launch nobody answers — a loop pass reporting through NOTIFY — records no
// question: not the block it ended on, and not one the judge would infer.
func TestALaunchThatMayNotAskRecordsNoQuestionAndIsNeverJudged(t *testing.T) {
	for _, said := range []string{askingOutput, "the branch is ready.\n\nShall I push it?\n"} {
		questions := newMemoryQuestions()
		judge := &fakeQuestionJudge{q: app.Question{Text: "Shall I push it?"}}
		called := false
		err := askingService(said, app.JudgedQuestions{QuestionStore: questions, Judge: judge}).Launch(context.Background(), app.SessionRequest{
			Agent: "claude", Prompt: "x", WorkDir: "/x",
			OnAsked: func(domain.Question) { called = true },
		})
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if called || len(questions.held) != 0 || len(judge.asked) != 0 {
			t.Fatalf("a launch that may not ask recorded %v, judged %q", questions.held, judge.asked)
		}
	}
}

func TestADismissalMarksTheQuestionOnceAndResumesNothing(t *testing.T) {
	store := newMemoryQuestions()
	q := heldQuestion(store)
	at := askedAt.Add(time.Hour)

	got, err := app.DismissQuestion(store, q.ID, at)
	if err != nil {
		t.Fatalf("DismissQuestion: %v", err)
	}
	if !got.Dismissed.Equal(at) {
		t.Errorf("returned %+v, want it dismissed at %v", got, at)
	}
	if held, _, _ := store.Get(q.ID); !held.IsDismissed() || held.IsAnswered() {
		t.Errorf("held = %+v, want it dismissed and unanswered", held)
	}
	if _, err := app.DismissQuestion(store, q.ID, at); !errors.Is(err, app.ErrQuestionDismissed) {
		t.Errorf("second dismissal = %v, want ErrQuestionDismissed", err)
	}
	launched := 0
	_, err = app.AnswerQuestion(context.Background(), store, app.Answer{
		Question: q.ID, Words: "SQLite", At: at,
		Launch: func(context.Context, app.SessionRequest) error { launched++; return nil },
	})
	if !errors.Is(err, app.ErrQuestionDismissed) || launched != 0 {
		t.Errorf("an answer to a dismissed question = %v with %d launched, want it refused", err, launched)
	}
}

func TestAnAnsweredOrUnknownQuestionIsNotDismissed(t *testing.T) {
	store := newMemoryQuestions()
	q := heldQuestion(store)
	_ = store.MarkAnswered(q.ID, "SQLite", askedAt)
	if _, err := app.DismissQuestion(store, q.ID, askedAt); !errors.Is(err, app.ErrQuestionAnswered) {
		t.Errorf("dismissing an answered question = %v, want ErrQuestionAnswered", err)
	}
	if _, err := app.DismissQuestion(store, "0199-none", askedAt); !errors.Is(err, app.ErrUnknownQuestion) {
		t.Errorf("dismissing a question nothing recorded = %v, want ErrUnknownQuestion", err)
	}
}

// A launch a member caused records them on its run and on the question it
// ends on; a launch nobody named records no member on either.
func TestALaunchRecordsItsMemberOnItsRunAndItsQuestion(t *testing.T) {
	for _, member := range []string{"ada@example.com", ""} {
		questions, runs := newMemoryQuestions(), &fakeRuns{}
		service := askingService(askingOutput, questions)
		service.Runs = runs
		var asked domain.Question
		if err := service.Launch(context.Background(), app.SessionRequest{
			Agent: "claude", Prompt: "move the sessions", WorkDir: "/x", MayAsk: true, Member: member,
			OnAsked: func(q domain.Question) { asked = q },
		}); err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if len(runs.runs) != 1 || runs.runs[0].Member != member {
			t.Errorf("runs = %+v, want one recorded for %q", runs.runs, member)
		}
		if held, _, _ := questions.Get(asked.ID); held.Member != member {
			t.Errorf("question member = %q, want %q", held.Member, member)
		}
	}
}
