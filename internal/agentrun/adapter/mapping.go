// The mapping between agentrun's records and the generated
// schemas/saved-task.schema.json, schemas/question.schema.json and
// schemas/quota-reading.schema.json types this adapter writes. Nothing here carries business behavior; it only translates.

package adapter

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/gen/contract/question"
	"github.com/morris-frank/cappy/internal/gen/contract/quotareading"
	gensavedtask "github.com/morris-frank/cappy/internal/gen/contract/savedtask"
)

// toSavedTask maps a saved task to its file. Done, pull request, origin,
// shared, idle and review are absent rather than empty or false, so a task not
// done, one saved before origins were recorded and one with no flag keep the
// shape they had.
func toSavedTask(task domain.SavedTask) gensavedtask.SavedTask {
	file := gensavedtask.SavedTask{Id: task.ID, Title: task.Title, Prompt: task.Prompt, Created: task.Created}
	if !task.Done.IsZero() {
		file.Done = &task.Done
	}
	file.PullRequest = present(task.PullRequest)
	file.Origin = present(string(task.Origin))
	file.Shared, file.Idle, file.Review = flag(task.Shared), flag(task.Idle), flag(task.Review)
	return file
}

// fromSavedTask maps a saved task's file back; an absent origin reads as
// domain.OriginUnknown and is never guessed at, and an absent flag as false.
func fromSavedTask(file gensavedtask.SavedTask) domain.SavedTask {
	task := domain.SavedTask{
		ID: file.Id, Title: file.Title, Prompt: file.Prompt, Created: file.Created,
		PullRequest: deref(file.PullRequest), Origin: domain.TaskOrigin(deref(file.Origin)),
		Shared: file.Shared != nil && *file.Shared, Idle: file.Idle != nil && *file.Idle,
		Review: file.Review != nil && *file.Review,
	}
	if file.Done != nil {
		task.Done = *file.Done
	}
	return task
}

// toQuestion maps a question as asked to its file; its answer and dismissal
// are files of their own, toAnswer's and toDismissal's.
func toQuestion(q domain.Question) question.Question {
	return question.Question{
		Id: q.ID, Session: present(q.Session.ID), WorkDir: q.Session.WorkDir, Agent: q.Session.Agent,
		Credential: present(q.Session.Credential), Text: q.Text, Options: q.Options,
		Kind: question.QuestionKind(q.Kind), Asked: q.Asked, Source: question.QuestionSource(q.Source),
		Member: present(q.Member), Command: present(q.Command),
	}
}

// fromQuestion maps a question's file back, unanswered and undismissed.
func fromQuestion(file question.Question) domain.Question {
	return domain.Question{
		ID:      file.Id,
		Session: domain.QuestionSession{ID: deref(file.Session), WorkDir: file.WorkDir, Agent: file.Agent, Credential: deref(file.Credential)},
		Text:    file.Text, Options: file.Options, Kind: domain.QuestionKind(file.Kind),
		Asked: file.Asked, Source: domain.QuestionSource(file.Source), Member: deref(file.Member),
		Command: deref(file.Command),
	}
}

// toAnswer is the answer file recording answer at at.
func toAnswer(answer string, at time.Time) question.Answer {
	return question.Answer{Answer: answer, Answered: at}
}

// toDismissal is the dismissal file recording a dismissal at at.
func toDismissal(at time.Time) question.Dismissal { return question.Dismissal{Dismissed: at} }

func present(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func flag(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// QuotaReadingJSON is account's reading q as schemas/quota-reading.schema.json
// holds it, taken at source: the windows, ReadAt and source, and nothing else
// of q, its spend included.
func QuotaReadingJSON(account, source string, q domain.Quota) ([]byte, error) {
	r := quotareading.QuotaReading{Account: account, ReadAt: q.ReadAt.UTC(), Source: quotareading.QuotaReadingSource(source)}
	for _, w := range q.Windows {
		elem := quotareading.QuotaReadingWindowsElem{
			Name: w.Name, Kind: quotareading.QuotaReadingWindowsElemKind(w.Kind), Model: present(w.Model), Utilization: w.Utilization,
		}
		if !w.ResetsAt.IsZero() {
			at := w.ResetsAt.UTC()
			elem.ResetsAt = &at
		}
		r.Windows = append(r.Windows, elem)
	}
	return json.Marshal(r)
}

// ParseQuotaReading reads a pushed reading back as its account and the Quota
// it states, its Source the reading's: never this machine's measurement.
func ParseQuotaReading(body []byte) (string, domain.Quota, error) {
	var r quotareading.QuotaReading
	if err := json.Unmarshal(body, &r); err != nil {
		return "", domain.Quota{}, err
	}
	if len(r.Windows) == 0 {
		return "", domain.Quota{}, errors.New("a reading states at least one window")
	}
	q := domain.Quota{ReadAt: r.ReadAt.UTC(), Source: string(r.Source)}
	for _, w := range r.Windows {
		window := domain.QuotaWindow{Name: w.Name, Kind: domain.QuotaWindowKind(w.Kind), Model: deref(w.Model), Utilization: w.Utilization}
		if w.ResetsAt != nil {
			window.ResetsAt = w.ResetsAt.UTC()
		}
		q.Windows = append(q.Windows, window)
	}
	return r.Account, q, nil
}
