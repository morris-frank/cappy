package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func TestAQuestionsKindIsReadFromItsOptions(t *testing.T) {
	for _, c := range []struct {
		options []string
		want    domain.QuestionKind
	}{
		{nil, domain.QuestionOpen},
		{[]string{"Yes", "no"}, domain.QuestionYesNo},
		{[]string{"no", " yes "}, domain.QuestionYesNo},
		{[]string{"yes", "no", "later"}, domain.QuestionChoice},
		{[]string{"SQLite", "the bucket"}, domain.QuestionChoice},
	} {
		if got := domain.KindOf(c.options); got != c.want {
			t.Errorf("KindOf(%q) = %q, want %q", c.options, got, c.want)
		}
	}
}

func TestAQuestionIsAnsweredOnlyOnceSomethingRecordedAnAnswer(t *testing.T) {
	q := domain.Question{ID: "q1", Text: "Which store?", Asked: time.Unix(1, 0), Source: domain.QuestionMarked}
	if q.IsAnswered() {
		t.Fatalf("a question with no answer recorded reads answered")
	}
	q.Answered, q.Answer = time.Unix(2, 0), "SQLite"
	if !q.IsAnswered() {
		t.Fatalf("a question with an answer recorded reads unanswered")
	}
}
