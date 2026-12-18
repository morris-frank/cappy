package adapter_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func askedQuestion() domain.Question {
	return domain.Question{
		ID:      "0199-q",
		Session: domain.QuestionSession{ID: "0199-session", WorkDir: "/x", Agent: "claude", Credential: "business"},
		Text:    "Which store?",
		Options: []string{"SQLite", "the bucket"},
		Kind:    domain.QuestionChoice,
		Asked:   time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC),
		Source:  domain.QuestionMarked,
	}
}

func TestAQuestionReadsBackAsItWasAsked(t *testing.T) {
	store := adapter.Questions{Dir: t.TempDir()}
	q := askedQuestion()
	if err := store.Record(q); err != nil {
		t.Fatalf("Record: %v", err)
	}
	got, found, err := store.Get(q.ID)
	if err != nil || !found {
		t.Fatalf("Get = %v, %v", found, err)
	}
	if !reflect.DeepEqual(got, q) {
		t.Fatalf("read back %+v, want %+v", got, q)
	}
	if err := store.Record(q); err == nil {
		t.Fatalf("a second record under one id was accepted, want it refused")
	}
}

func TestAQuestionIsAnsweredOnceAndTheSecondAnswerIsRefused(t *testing.T) {
	store := adapter.Questions{Dir: t.TempDir()}
	q := askedQuestion()
	if err := store.Record(q); err != nil {
		t.Fatalf("Record: %v", err)
	}
	at := time.Date(2026, 9, 26, 11, 0, 0, 0, time.UTC)
	if err := store.MarkAnswered(q.ID, "SQLite", at); err != nil {
		t.Fatalf("MarkAnswered: %v", err)
	}
	if err := store.MarkAnswered(q.ID, "the bucket", at.Add(time.Minute)); !errors.Is(err, domain.ErrQuestionAnswered) {
		t.Fatalf("second answer = %v, want ErrQuestionAnswered", err)
	}
	got, _, err := store.Get(q.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Answer != "SQLite" || !got.Answered.Equal(at) {
		t.Fatalf("answer = %q at %v, want the first one kept", got.Answer, got.Answered)
	}
}

func TestAQuestionNothingRecordedIsNotFound(t *testing.T) {
	store := adapter.Questions{Dir: t.TempDir()}
	if _, found, err := store.Get("0199-none"); err != nil || found {
		t.Fatalf("Get = %v, %v, want not found", found, err)
	}
	if err := store.MarkAnswered("0199-none", "x", time.Now()); err == nil {
		t.Fatalf("an answer to a question nothing recorded was accepted")
	}
	if _, _, err := store.Get("../escape"); err == nil {
		t.Fatalf("a path for an id was accepted")
	}
}

func TestAnInferredQuestionReadsBackInferred(t *testing.T) {
	store := adapter.Questions{Dir: t.TempDir()}
	q := askedQuestion()
	q.Source = domain.QuestionInferred
	if err := store.Record(q); err != nil {
		t.Fatalf("Record: %v", err)
	}
	got, _, err := store.Get(q.ID)
	if err != nil || !got.Inferred() || !reflect.DeepEqual(got, q) {
		t.Fatalf("read back %+v (%v), want it inferred as recorded", got, err)
	}
}

func TestAQuestionIsDismissedOnceAndThenTakesNoAnswer(t *testing.T) {
	store := adapter.Questions{Dir: t.TempDir()}
	q := askedQuestion()
	if err := store.Record(q); err != nil {
		t.Fatalf("Record: %v", err)
	}
	at := time.Date(2026, 9, 26, 11, 0, 0, 0, time.UTC)
	if err := store.MarkDismissed(q.ID, at); err != nil {
		t.Fatalf("MarkDismissed: %v", err)
	}
	if err := store.MarkDismissed(q.ID, at.Add(time.Minute)); !errors.Is(err, domain.ErrQuestionDismissed) {
		t.Fatalf("second dismissal = %v, want ErrQuestionDismissed", err)
	}
	if err := store.MarkAnswered(q.ID, "SQLite", at); !errors.Is(err, domain.ErrQuestionDismissed) {
		t.Fatalf("an answer after the dismissal = %v, want ErrQuestionDismissed", err)
	}
	got, _, err := store.Get(q.ID)
	if err != nil || !got.Dismissed.Equal(at) || got.IsAnswered() {
		t.Fatalf("read back %+v (%v), want dismissed at %v and unanswered", got, err, at)
	}

	answered := askedQuestion()
	answered.ID = "0199-answered"
	_ = store.Record(answered)
	_ = store.MarkAnswered(answered.ID, "SQLite", at)
	if err := store.MarkDismissed(answered.ID, at); !errors.Is(err, domain.ErrQuestionAnswered) {
		t.Fatalf("dismissing an answered question = %v, want ErrQuestionAnswered", err)
	}
}
