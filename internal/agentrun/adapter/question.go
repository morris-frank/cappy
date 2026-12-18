package adapter

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/gen/contract/question"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
)

// Questions stores each question an agent asked as one JSON file named by its
// id, beside the task library for Schedules' reason, its answer as a second
// file under Dir/answered, and a dismissal as one under Dir/dismissed. Each is
// written once through atomicfile.WriteNew: the question is what the agent
// said, and the answer's refusal of a second is what makes a second press
// launch nothing. An answer and a dismissal refuse each other by reading
// first, which two presses racing across processes could slip past; one
// board and one chat are not that race.
type Questions struct {
	Dir string // e.g. DataDir()/questions
}

// The on-disk shapes are schemas/question.schema.json's, mapped by
// mapping.go.

func (s Questions) path(dir, id string) (string, error) {
	if id == "" || strings.ContainsAny(id, `/\.`) {
		return "", fmt.Errorf("agentrun: %q is not a question id", id)
	}
	return filepath.Join(dir, id+".json"), nil
}

func writeOnce(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteNew(path, append(body, '\n'), 0o644)
}

// Record writes q as asked; an id already recorded is refused.
func (s Questions) Record(q domain.Question) error {
	path, err := s.path(s.Dir, q.ID)
	if err != nil {
		return err
	}
	if err := writeOnce(path, toQuestion(q)); err != nil {
		return fmt.Errorf("agentrun: record question %q: %w", q.ID, err)
	}
	return nil
}

// Get loads the question id with its answer or dismissal, if it has one.
func (s Questions) Get(id string) (domain.Question, bool, error) {
	path, err := s.path(s.Dir, id)
	if err != nil {
		return domain.Question{}, false, err
	}
	var file question.Question
	if found, err := readJSON(path, &file); err != nil || !found {
		return domain.Question{}, false, err
	}
	q := fromQuestion(file)
	answerPath, _ := s.path(filepath.Join(s.Dir, "answered"), id)
	var answer question.Answer
	if _, err := readJSON(answerPath, &answer); err != nil {
		return domain.Question{}, false, err
	}
	q.Answer, q.Answered = answer.Answer, answer.Answered
	dismissedPath, _ := s.path(filepath.Join(s.Dir, "dismissed"), id)
	var dismissal question.Dismissal
	if _, err := readJSON(dismissedPath, &dismissal); err != nil {
		return domain.Question{}, false, err
	}
	q.Dismissed = dismissal.Dismissed
	return q, true, nil
}

// MarkAnswered records answer as the answer to id, once: a second is
// domain.ErrQuestionAnswered, a dismissed question
// domain.ErrQuestionDismissed, and a question nothing recorded is refused.
func (s Questions) MarkAnswered(id, answer string, at time.Time) error {
	if q, found, err := s.Get(id); err != nil {
		return err
	} else if !found {
		return fmt.Errorf("%w: %q", app.ErrUnknownQuestion, id)
	} else if q.IsDismissed() {
		return fmt.Errorf("%w: %s", domain.ErrQuestionDismissed, id)
	}
	path, _ := s.path(filepath.Join(s.Dir, "answered"), id)
	switch err := writeOnce(path, toAnswer(answer, at)); {
	case errors.Is(err, atomicfile.ErrExists):
		return fmt.Errorf("%w: %s", domain.ErrQuestionAnswered, id)
	case err != nil:
		return fmt.Errorf("agentrun: answer question %q: %w", id, err)
	}
	return nil
}

// MarkDismissed records id as dismissed, once: a second is
// domain.ErrQuestionDismissed, an answered question domain.ErrQuestionAnswered,
// and a question nothing recorded is refused.
func (s Questions) MarkDismissed(id string, at time.Time) error {
	if q, found, err := s.Get(id); err != nil {
		return err
	} else if !found {
		return fmt.Errorf("%w: %q", app.ErrUnknownQuestion, id)
	} else if q.IsAnswered() {
		return fmt.Errorf("%w: %s", domain.ErrQuestionAnswered, id)
	}
	path, _ := s.path(filepath.Join(s.Dir, "dismissed"), id)
	switch err := writeOnce(path, toDismissal(at)); {
	case errors.Is(err, atomicfile.ErrExists):
		return fmt.Errorf("%w: %s", domain.ErrQuestionDismissed, id)
	case err != nil:
		return fmt.Errorf("agentrun: dismiss question %q: %w", id, err)
	}
	return nil
}

// readJSON decodes path into v; a file that is not there is not an error.
func readJSON(path string, v any) (bool, error) {
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("agentrun: read %s: %w", filepath.Base(path), err)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return false, fmt.Errorf("agentrun: parse %s: %w", filepath.Base(path), err)
	}
	return true, nil
}

// Questions implements app.QuestionStore and app.QuestionDismisser.
var (
	_ app.QuestionStore     = Questions{}
	_ app.QuestionDismisser = Questions{}
)
