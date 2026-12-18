package app

import (
	"context"
	"strings"
)

// Questions is the open questions, the worker's question-list row, newest
// first. Unread is why the row was not read, drawn in their place, since a
// list nobody read is not an empty one.
//
// Each is answered in place: an option's button or typed words post
// question-answer, Dismiss question-dismiss after an inline confirmation, and
// Open session focuses its session, session-focus, where one is known. An
// answer resumes the session that asked (the operator decided a press may,
// 2026-11-08), the field's Answer being its confirmation; the worker still
// refuses one while that session runs.
type Questions struct {
	Open    []Question
	Unread  string
	Answer  func(ctx context.Context, id, words string)
	Dismiss func(ctx context.Context, id string)
	Focus   func(ctx context.Context, session string)
}

// Question is one open question. Judged is cappy's reading of an unmarked
// ending, not the agent's own marker, and is said so.
type Question struct {
	ID, Text string
	// Lane is where it was asked, as the worker names it, and Age how long ago.
	Lane, Age string
	Judged    bool
	// Command is an access question's step for the operator to run.
	Command string
	// Session is the session that asked; empty where none is known.
	Session string
	// Options are the agent's numbered answers; none is a question in words.
	Options []string
	// Restarts is the asking session's directory measured gone: an answer
	// starts a new agent rather than resuming it.
	Restarts bool
}

// QuestionsView is the page's questions: Unread in their place, or Open.
type QuestionsView struct {
	Unread string         `json:"unread,omitempty"`
	Open   []QuestionView `json:"open"`
}

// QuestionView is one question as the page answers it: Answer is the action
// typed words and each option post, empty where nothing answers; Lands says
// what an answer does.
type QuestionView struct {
	ID      string   `json:"id"`
	Text    string   `json:"text"`
	Meta    string   `json:"meta"`
	Judged  bool     `json:"judged,omitempty"`
	Command string   `json:"command,omitempty"`
	Lands   string   `json:"lands"`
	Options []Button `json:"options,omitempty"`
	Answer  string   `json:"answer,omitempty"`
	Dismiss *Button  `json:"dismiss,omitempty"`
	Open    string   `json:"open,omitempty"`
}

// lands is what an answer to q does, said before the press.
func (q Question) lands() string {
	if q.Restarts {
		return "Its session's directory is gone, so a new agent starts with the answer."
	}
	return "The answer resumes the session that asked."
}

func (q Questions) view(a Actions) QuestionsView {
	v := QuestionsView{Unread: q.Unread, Open: []QuestionView{}}
	if q.Unread != "" {
		return v
	}
	for _, open := range q.Open {
		meta := []string{}
		for _, m := range []string{open.Lane, open.Age} {
			if m != "" {
				meta = append(meta, m)
			}
		}
		if open.Judged {
			meta = append(meta, "cappy's reading")
		}
		qv := QuestionView{ID: open.ID, Text: open.Text, Meta: strings.Join(meta, " · "), Judged: open.Judged, Command: open.Command, Lands: open.lands()}
		if q.Answer != nil {
			qv.Answer = a.add("question.answer/"+open.ID, func(ctx context.Context, words string) {
				if words = strings.TrimSpace(words); words != "" {
					q.Answer(ctx, open.ID, words)
				}
			})
			for _, option := range open.Options {
				qv.Options = append(qv.Options, Button{
					Label: option, Action: qv.Answer, Words: option,
					Confirm: &Confirmation{Question: "Answer “" + option + "”?", Detail: open.lands(), Answer: "Answer"},
				})
			}
		}
		if q.Dismiss != nil {
			qv.Dismiss = &Button{
				Label: "Dismiss", Action: a.add("question.dismiss/"+open.ID, func(ctx context.Context, _ string) { q.Dismiss(ctx, open.ID) }),
				Confirm: &Confirmation{Question: "Dismiss this question?", Detail: "It is marked dismissed on the worker, and nothing is resumed or answered.", Answer: "Dismiss"},
			}
		}
		if q.Focus != nil && open.Session != "" {
			qv.Open = a.add("question.open/"+open.ID, func(ctx context.Context, _ string) { q.Focus(ctx, open.Session) })
		}
		v.Open = append(v.Open, qv)
	}
	return v
}
