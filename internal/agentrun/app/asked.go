package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/idgen"
	"github.com/morris-frank/cappy/internal/platform/tail"
)

// QuestionStore keeps every question a launch asked, keyed by its id.
// MarkAnswered writes an answer once and refuses a second with
// domain.ErrQuestionAnswered, so one answer per question holds at the store
// and not only in the check AnswerQuestion makes before it.
type QuestionStore interface {
	Record(q domain.Question) error
	Get(id string) (domain.Question, bool, error)
	MarkAnswered(id, answer string, at time.Time) error
}

var (
	// ErrUnknownQuestion refuses answering a question nothing recorded.
	ErrUnknownQuestion = errors.New("agentrun: no such question")
	// ErrQuestionAnswered and ErrQuestionDismissed are domain's, for a
	// surface that answers or dismisses.
	ErrQuestionAnswered  = domain.ErrQuestionAnswered
	ErrQuestionDismissed = domain.ErrQuestionDismissed
	// ErrQuestionSessionRunning refuses an answer while the session that
	// asked is measured running: a resume of a running session is a second
	// process over one transcript.
	ErrQuestionSessionRunning = errors.New("agentrun: the session that asked is still running")
	// ErrQuestionWorkDirGone refuses an answer whose asking session ran in a
	// directory that no longer exists, typically a fence worktree removed
	// after its lane merged. Resuming elsewhere is not a way out: claude
	// 2.1.287 keeps a session under ~/.claude/projects/<its directory>, so
	// `claude -r` from the repository finds none, and codex-cli 0.159.3
	// resumes in whatever directory it is started in, which would be another
	// tree than the one the session's work is in.
	ErrQuestionWorkDirGone = errors.New("agentrun: the directory the asking session ran in has been removed")
)

// Answer is one answer to a recorded question. Launch starts the resumed
// session — the caller's, because where its output goes and who hears it
// ended is the caller's — and Running, when set, is the caller's measurement
// of whether the asking session is still running. Restart, when set, is how
// an answer lands where the asking session's directory is gone (Restarts):
// the caller saves title and prompt as a task and starts it now, outside the
// loop, as backlog-start does. A caller with none keeps the refusal.
type Answer struct {
	Question string
	Words    string
	At       time.Time
	Running  func(domain.QuestionSession) bool
	Launch   func(context.Context, SessionRequest) error
	Restart  func(ctx context.Context, title, prompt string) error
}

// Restarts is whether an answer to q starts a new agent rather than resuming
// or reopening the asking session: its directory is measured gone, typically
// a fence worktree removed after its lane merged. A surface says so before
// the press.
func Restarts(q domain.Question) bool { return workDirGone(q.Session.WorkDir) }

// AnswerQuestion marks the question answered and resumes the session that
// asked, with the words as its next turn: under its own subscription, and as
// a fresh session handed FreshPrompt where it cannot be reopened. Where its
// directory is gone the answer is a task started now through Restart. The
// mark comes first, so a second answer launches nothing even when the first
// launch failed; it answers the question as recorded, with its answer.
func AnswerQuestion(ctx context.Context, store QuestionStore, a Answer) (domain.Question, error) {
	q, found, err := store.Get(a.Question)
	switch {
	case err != nil:
		return domain.Question{}, err
	case !found:
		return domain.Question{}, fmt.Errorf("%w: %q", ErrUnknownQuestion, a.Question)
	case q.IsAnswered():
		return q, fmt.Errorf("%w: %s", domain.ErrQuestionAnswered, q.ID)
	case q.IsDismissed():
		return q, fmt.Errorf("%w: %s", domain.ErrQuestionDismissed, q.ID)
	case a.Running != nil && a.Running(q.Session):
		return q, fmt.Errorf("%w: %s", ErrQuestionSessionRunning, q.Session.ID)
	case Restarts(q) && a.Restart == nil:
		return q, fmt.Errorf("%w: %s no longer exists, so the session cannot be resumed there and the question stays open", ErrQuestionWorkDirGone, q.Session.WorkDir)
	}
	if err := store.MarkAnswered(q.ID, a.Words, a.At); err != nil {
		return q, err
	}
	q.Answer, q.Answered = a.Words, a.At
	if Restarts(q) {
		return q, a.Restart(ctx, restartTitle(q.Text), restartPrompt(q, a.Words))
	}
	return q, a.Launch(ctx, SessionRequest{
		Agent:            q.Session.Agent,
		WorkDir:          q.Session.WorkDir,
		Prompt:           a.Words,
		ResumeSession:    q.Session.ID,
		ResumeCredential: q.Session.Credential,
		FreshPrompt:      Question{Text: q.Text, Options: q.Options}.FreshPrompt(a.Words),
		// Only a launch that may ask records a question, so whoever reads
		// this one's answer reads the next.
		MayAsk: true,
	})
}

// restartTitle is the restarted task's title: the question, on one line.
func restartTitle(text string) string {
	title := strings.Join(strings.Fields(text), " ")
	if len([]rune(title)) > 60 {
		title = string([]rune(title)[:59]) + "…"
	}
	return "Answer: " + title
}

// restartPrompt is the restarted task's prompt: the fresh session's words,
// told where the question was asked, since that directory is gone and the
// dispatch picks the repository from the words.
func restartPrompt(q domain.Question, answer string) string {
	return "The question was asked in " + q.Session.WorkDir + ", a worktree since removed; " +
		"do the work in the repository it was a worktree of.\n\n" +
		Question{Text: q.Text, Options: q.Options}.FreshPrompt(answer)
}

// workDirGone is whether dir is measured absent; any other answer, an empty
// dir included, is left for the launch to refuse in its own words.
func workDirGone(dir string) bool {
	if dir == "" {
		return false
	}
	_, err := os.Stat(dir)
	return errors.Is(err, fs.ErrNotExist)
}

// QuestionDismisser is what DismissQuestion needs of a store: MarkDismissed
// writes a dismissal once, refusing a second with domain.ErrQuestionDismissed
// and an answered question with domain.ErrQuestionAnswered. A port of its own
// rather than a fourth QuestionStore method, so a store that only records and
// answers is still one.
type QuestionDismisser interface {
	Get(id string) (domain.Question, bool, error)
	MarkDismissed(id string, at time.Time) error
}

// DismissQuestion closes a question nobody will answer: marked once, like an
// answer, and resuming no session — the asking session's work stays where it
// ended.
func DismissQuestion(store QuestionDismisser, id string, at time.Time) (domain.Question, error) {
	q, found, err := store.Get(id)
	switch {
	case err != nil:
		return domain.Question{}, err
	case !found:
		return domain.Question{}, fmt.Errorf("%w: %q", ErrUnknownQuestion, id)
	case q.IsAnswered():
		return q, fmt.Errorf("%w: %s", domain.ErrQuestionAnswered, q.ID)
	case q.IsDismissed():
		return q, fmt.Errorf("%w: %s", domain.ErrQuestionDismissed, q.ID)
	}
	if err := store.MarkDismissed(q.ID, at); err != nil {
		return q, err
	}
	q.Dismissed = at
	return q, nil
}

// QuestionJudge reads whether a concluded session's last words, which carry
// no QUESTION marker, asked the operator something anyway. A question that
// is not Asked is none; declined is why no judgment stands, for a log and
// never a surface, since it may carry a provider's words.
type QuestionJudge interface {
	JudgeQuestion(ctx context.Context, said string) (q Question, declined string)
}

// JudgedQuestions is a QuestionStore whose launches also infer the question
// nobody marked, recorded as domain.QuestionInferred. It is how a composition
// root turns the judge on — Service.Questions takes it where it takes a
// store — and OnDeclined, when set, hears each declined judgment's reason.
// A marked question always wins, and the judge is never asked about it.
type JudgedQuestions struct {
	QuestionStore
	Judge      QuestionJudge
	OnDeclined func(reason string)
}

// questionWindow is how much of what a session said is kept to be read for a
// question: the block is how the session ended, so it sits in the last lines.
const questionWindow = 8 << 10

// asking is one launch's question on its way to the store: what the session
// said, and which session said it. The nil value is a service with no store,
// or a launch that may not ask, and every method on it is then silence.
type asking struct {
	store   QuestionStore
	judged  JudgedQuestions
	said    *tail.Writer
	onAsked func(domain.Question)
	mu      sync.Mutex
	session domain.QuestionSession
	member  string
}

func (s Service) asking(req SessionRequest, slot domain.Slot) *asking {
	// A launch nobody answers asks nothing, marked or judged: its report has
	// another reader — a loop pass's is NOTIFY — and a question recorded for
	// it would wait on the tasks tab for an answer nothing resumes into.
	if s.Questions == nil || !req.MayAsk {
		return nil
	}
	judged, _ := s.Questions.(JudgedQuestions)
	return &asking{
		store: s.Questions, judged: judged, said: tail.New(questionWindow), onAsked: req.OnAsked,
		session: domain.QuestionSession{WorkDir: req.WorkDir, Agent: slot.Agent, Credential: slot.Credential.Name},
		member:  req.Member,
	}
}

// hear tees w into what the session said, as the caller's sink receives it.
func (a *asking) hear(w io.Writer) io.Writer {
	if a == nil {
		return w
	}
	return watched(a.said, w)
}

// resumed records the session id the launch reported, then passes it on.
func (a *asking) resumed(next func(Resume)) func(Resume) {
	if a == nil || next == nil {
		return next
	}
	return func(r Resume) {
		a.mu.Lock()
		a.session.ID = r.Session
		a.mu.Unlock()
		next(r)
	}
}

// done records the question as the launch ends, then passes the end on.
func (a *asking) done(next func(error), now func() time.Time) func(error) {
	if a == nil {
		return next
	}
	return func(err error) {
		a.record(now(), err)
		if next != nil {
			next(err)
		}
	}
}

// record writes the question the session ended on, if it ended on one, and
// tells the caller. A store that refused is swallowed for record's reason —
// there is no caller left to return it to — and costs the question its record
// and nothing else: the report still carries it.
func (a *asking) record(at time.Time, exit error) {
	if a == nil {
		return
	}
	source := domain.QuestionMarked
	parsed, ok := ParseQuestion(a.said.Text())
	if !ok {
		source = domain.QuestionInferred
		parsed, ok = a.infer(exit)
	}
	if !ok {
		return
	}
	id, err := idgen.New()
	if err != nil {
		return
	}
	a.mu.Lock()
	session := a.session
	a.mu.Unlock()
	q := domain.Question{
		ID: id, Session: session, Text: parsed.Text, Options: parsed.Options,
		Kind: domain.KindOf(parsed.Options), Asked: at, Source: source, Member: a.member,
	}
	if parsed.Access != "" {
		q.Kind, q.Command = domain.QuestionAccess, parsed.Access
	}
	if a.store.Record(q) != nil {
		return
	}
	if a.onAsked != nil {
		a.onAsked(q)
	}
}

// infer asks the judge about a concluded launch's unmarked ending. A failed
// launch is not judged: its last words are why it failed. The launch's own
// context has ended with it, so the call is bounded by the provider client's
// timeouts rather than by a context nobody is holding.
func (a *asking) infer(exit error) (Question, bool) {
	if a.judged.Judge == nil || exit != nil {
		return Question{}, false
	}
	q, declined := a.judged.Judge.JudgeQuestion(context.Background(), a.said.Text())
	if declined != "" && a.judged.OnDeclined != nil {
		a.judged.OnDeclined(declined)
	}
	return q, declined == "" && q.Asked()
}

// AskedQuestion and AskedSession are the recorded question and its session,
// named here so a surface holding a QuestionStore reaches them through this
// package's API, as TaskOrigin is.
type (
	AskedQuestion  = domain.Question
	AskedSession   = domain.QuestionSession
	QuestionSource = domain.QuestionSource
)

const (
	QuestionMarked   = domain.QuestionMarked
	QuestionInferred = domain.QuestionInferred
)
