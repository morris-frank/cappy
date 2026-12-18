package domain

import (
	"errors"
	"strings"
	"time"
)

// Question is what an agent asked the operator at the end of a launch, kept
// as a record of its own rather than as a surface's copy of the text: the
// session that asked, what it asked, and — once somebody answered — what they
// said and when. A surface keeps which of its messages drew it, and nothing
// else. On disk it is schemas/question.schema.json, mapped by
// internal/agentrun/adapter.
type Question struct {
	ID      string
	Session QuestionSession
	Text    string
	// Options are the choices in order, without their numbers; none is a
	// question answered in words.
	Options []string
	Kind    QuestionKind
	// Command is an access question's exact command or step the operator
	// runs, as the agent wrote it; empty on every other kind.
	Command string
	Asked   time.Time
	// Answered and Answer are absent until the question is answered, and
	// then written once.
	Answered time.Time
	Answer   string
	// Dismissed is absent until somebody closed the question without an
	// answer, and then written once; nothing is resumed by it.
	Dismissed time.Time
	Source    QuestionSource
	// Member is the roster member whose launch asked, SessionRequest's;
	// empty is none, never a guessed one.
	Member string
}

// QuestionSession is the launch that asked, as an answer resumes it: the
// agent session id — empty where none is known, and the answer is then a
// fresh session — the directory it ran in, its agent, and the subscription
// it ran under, since another config directory holds no such session.
type QuestionSession struct {
	ID         string
	WorkDir    string
	Agent      string
	Credential string
}

// IsAnswered is whether an answer has been recorded.
func (q Question) IsAnswered() bool { return !q.Answered.IsZero() }

// IsDismissed is whether it was closed without an answer.
func (q Question) IsDismissed() bool { return !q.Dismissed.IsZero() }

// QuestionKind is what shape of answer a question wants, read from its
// options.
type QuestionKind string

const (
	QuestionYesNo  QuestionKind = "yes-no"
	QuestionChoice QuestionKind = "choice"
	QuestionOpen   QuestionKind = "open"
	// QuestionAccess is an agent blocked on a login or access only the
	// operator can grant (a gcloud re-auth, a token, a consent): asked rather
	// than refused before launch, the operator's decision, and answered Done
	// once they ran its Command, which resumes the agent to retry. Marked
	// only; the judge never infers one.
	QuestionAccess QuestionKind = "access"
)

// KindOf reads a question's kind from its options: none is open, exactly a
// yes and a no is yes-no, and anything else is a choice.
func KindOf(options []string) QuestionKind {
	if len(options) == 0 {
		return QuestionOpen
	}
	if len(options) == 2 {
		a, b := strings.ToLower(strings.TrimSpace(options[0])), strings.ToLower(strings.TrimSpace(options[1]))
		if (a == "yes" && b == "no") || (a == "no" && b == "yes") {
			return QuestionYesNo
		}
	}
	return QuestionChoice
}

// QuestionSource is how cappy knows the agent asked: marked — it ended on
// the QUESTION block it was told to write — or inferred, a model's reading of
// prose that merely sounds like one. A surface says which, because an
// inferred question is cappy's guess and never the agent's own words.
type QuestionSource string

const (
	QuestionMarked   QuestionSource = "marked"
	QuestionInferred QuestionSource = "inferred"
)

// Inferred is whether the question is a model's reading rather than a marker.
func (q Question) Inferred() bool { return q.Source == QuestionInferred }

// ErrQuestionAnswered refuses a second answer: the first is the record, and
// the session it resumed is already working on it.
var ErrQuestionAnswered = errors.New("agentrun: the question has already been answered")

// ErrQuestionDismissed refuses an answer or a second dismissal of a question
// somebody already dismissed.
var ErrQuestionDismissed = errors.New("agentrun: the question has been dismissed")
