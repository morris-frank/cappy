package tui

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The tasks tab's first section: every question an agent ended on that
// nobody has answered, newest first under one "asking" heading above the
// library's groups — where it was asked, when, its kind and its words — and,
// on enter on one, a form answering it drawn where the list is: two buttons
// for yes/no, a radio list of a choice's options, a text area for an open
// question, and an "other" field of free text beside any options, which wins
// where it holds words. Enter is the one send; there is no question after it,
// because the form is the choice, and the form says before the press what it
// will do: resume the session, start a fresh one, or — where the asking
// session's directory is gone — start a new agent with the answer. A question waiting on its operator is
// work they owe, which is why it lives beside the tasks and not on a tab of
// its own.
//
// It writes through the Questions port's two writes and nothing else: the
// answer, which is agentrun's AnswerQuestion — resuming the session that
// asked, a fresh one told why, or the answer saved as a task and started now
// where the directory is gone; each closes the question — and x, after y in
// a modal, agentrun's DismissQuestion, which closes it and resumes nothing.
// The answer is written off the update loop, the form saying it is sending.
// A session still measured running is said on the form and sends nothing,
// and a session nothing measured is said "not measured", never "ended".
// While the form is open no key, click or wheel changes tab.

// QuestionKind is the shape of answer a question wants, in agentrun's words.
type QuestionKind string

const (
	QuestionYesNo  QuestionKind = "yes-no"
	QuestionChoice QuestionKind = "choice"
	QuestionOpen   QuestionKind = "open"
	// QuestionAccess is an agent blocked on a login or access the operator
	// grants: its kind column says so, its Command is drawn as a "run" row,
	// and its one option is Done.
	QuestionAccess QuestionKind = "access"
)

// OpenQuestion is one unanswered question as the tasks tab draws it. This
// package's own value, for the reason LibraryTask is.
type OpenQuestion struct {
	ID string
	// Scope is where it was asked, named under the workspace.
	Scope   string
	Asked   time.Time
	Text    string
	Options []string
	Kind    QuestionKind
	// Command is an access question's step for the operator to run.
	Command string
	// Inferred is cappy's reading of an unmarked ending, not the agent's own
	// marker, and is said as such.
	Inferred bool
	// Session is the agent session an answer resumes; empty where none is
	// known, and an answer is then a fresh session.
	Session string
	// Live is that session measured at the read; the zero value is unknown.
	Live domain.Liveness
	// Gone is the asking session's directory measured removed at the read:
	// an answer then starts a new agent rather than resuming (agentrun's
	// Restarts).
	Gone bool
}

// Questions reads the open questions and writes the section's two writes.
// Declared here beside its consumer; the composition root answers it with
// agentrun's question store, AnswerQuestion and DismissQuestion.
// Each write answers with one line saying what it did.
type Questions interface {
	OpenQuestions(ctx context.Context) ([]OpenQuestion, error)
	AnswerQuestion(ctx context.Context, id, answer string) (string, error)
	DismissQuestion(ctx context.Context, id string) (string, error)
}

// ErrSessionRunning is the refusal an AnswerQuestion wraps when the session
// that asked is measured running at the press: nothing was sent.
var ErrSessionRunning = errors.New("the session that asked is still running")

// WithQuestions wires the section. A board built without one draws none, and
// the cockpit says it is not wired rather than that nothing was asked.
func WithQuestions(q Questions) Option {
	return func(m *Model) { m.questionSource = q }
}

type questionsMsg struct {
	list []OpenQuestion
	err  error
}

// answeredMsg is the answer's write come back.
type answeredMsg struct {
	line string
	err  error
}

// answerForm is the answer being given to one question.
type answerForm struct {
	open bool
	q    OpenQuestion
	// choice is the chosen option; otherFocus is the other field taking keys.
	choice     int
	otherFocus bool
	other      textinput.Model
	area       theme.TextArea
	err        error
	// sending is the answer handed to the port and not yet back: keys wait.
	sending bool
}

func (m *Model) refreshQuestions() tea.Cmd {
	source := m.questionSource
	if source == nil {
		return nil
	}
	return func() tea.Msg {
		list, err := source.OpenQuestions(context.Background())
		return questionsMsg{list: list, err: err}
	}
}

// applyQuestions keeps the last list standing over a failed read, as the
// library does, and sorts a good one newest first.
func (m *Model) applyQuestions(msg questionsMsg) {
	m.questionsErr = msg.err
	if msg.err != nil {
		return
	}
	m.questions, m.questionsRead = msg.list, true
	sort.SliceStable(m.questions, func(i, j int) bool { return m.questions[i].Asked.After(m.questions[j].Asked) })
}

// shownQuestions is the open questions narrowed by the tasks tab's find
// field, matched against their words and where they were asked.
func (m *Model) shownQuestions() []OpenQuestion {
	if strings.TrimSpace(m.taskQuery()) == "" {
		return m.questions
	}
	var shown []OpenQuestion
	for _, q := range m.questions {
		if fuzzyMatches(m.taskQuery(), q.Text, q.Scope) {
			shown = append(shown, q)
		}
	}
	return shown
}

// selectedQuestion is the question the tasks tab's selection is on, if it is
// on one.
func (m *Model) selectedQuestion() (OpenQuestion, bool) {
	rows := m.shownRows()
	if len(rows) == 0 {
		return OpenQuestion{}, false
	}
	r := rows[m.libraryIndex(rows)]
	if r.heading || !r.asking {
		return OpenQuestion{}, false
	}
	return r.question, true
}

// askToDismiss opens the confirmation for the selected question, and is the
// whole of what x does — nothing is dismissed here.
func (m *Model) askToDismiss() {
	q, ok := m.selectedQuestion()
	if !ok || m.questionSource == nil {
		return
	}
	m.err = nil
	m.confirming = question{kind: dismissQuestion, target: q.ID, chord: strings.Join(strings.Fields(q.Text), " ")}
}

// dismiss is y on that confirmation: the question closed through
// DismissQuestion, said in the footer, and the list read again.
func (m *Model) dismiss(id string) (tea.Model, tea.Cmd) {
	line, err := m.questionSource.DismissQuestion(context.Background(), id)
	m.err, m.notice = err, line
	m.declined = false
	return m, m.refreshQuestions()
}

// openAnswerForm is enter on a row: the form for the selected question.
func (m *Model) openAnswerForm() {
	q, ok := m.selectedQuestion()
	if !ok || m.questionSource == nil {
		return
	}
	width := max(1, m.width-formLabel)
	f := answerForm{open: true, q: q, other: m.parts.TextInput(theme.FieldNormal, width)}
	f.other.Placeholder = "an answer of your own"
	if q.Kind == QuestionOpen || len(q.Options) == 0 {
		f.area = m.parts.TextArea(theme.FieldFocus, width, 3)
	}
	m.err = nil
	m.answering = f
}

// openKind is whether the form is a text area rather than options.
func (f answerForm) openKind() bool { return f.q.Kind == QuestionOpen || len(f.q.Options) == 0 }

// focusOther moves the keys to the other field, or back to the options.
func (m *Model) focusOther(on bool) {
	f := &m.answering
	f.otherFocus = on
	state := theme.FieldNormal
	if on {
		state = theme.FieldFocus
		f.other.Focus()
	} else {
		f.other.Blur()
	}
	f.other.SetStyles(m.parts.TextInputStyles(state))
}

// handleAnswerKey is the form's keymap. Tab moves between the options and the
// other field rather than changing tab.
func (m *Model) handleAnswerKey(msg tea.KeyPressMsg, key string) (tea.Model, tea.Cmd) {
	f := &m.answering
	if f.sending {
		return m, nil
	}
	switch key {
	case "esc":
		m.answering = answerForm{}
		return m, nil
	case "enter":
		return m.sendAnswer()
	}
	switch {
	case f.openKind():
		f.area, _ = f.area.Update(msg)
	case f.otherFocus && (key == "tab" || key == "shift+tab" || key == "up"):
		m.focusOther(false)
	case f.otherFocus:
		f.other, _ = f.other.Update(msg)
	case key == "tab":
		m.focusOther(true)
	case f.q.Kind == QuestionYesNo && (key == "left"):
		f.choice = 0
	case f.q.Kind == QuestionYesNo && (key == "right"):
		f.choice = min(1, len(f.q.Options)-1)
	case key == "down":
		if f.q.Kind == QuestionYesNo || f.choice == len(f.q.Options)-1 {
			m.focusOther(true)
		} else {
			f.choice++
		}
	case key == "up":
		f.choice = max(0, f.choice-1)
	}
	return m, nil
}

// words is the answer the form holds: the text area's, or the other field's
// where it holds words, or the chosen option; empty where the other field has
// focus and nothing in it, since sending an option then would surprise.
func (f answerForm) words() string {
	if f.openKind() {
		return strings.TrimSpace(f.area.Value())
	}
	if other := strings.TrimSpace(f.other.Value()); other != "" || f.otherFocus {
		return other
	}
	return f.q.Options[f.choice]
}

var errNothingToSend = errors.New("nothing to send: type an answer, or choose an option")

// sendAnswer is enter on the form: the answer, through AnswerQuestion, off
// the update loop. A session measured running sends nothing, and a refusal
// keeps the form.
func (m *Model) sendAnswer() (tea.Model, tea.Cmd) {
	f := &m.answering
	if f.q.Live == domain.LivenessRunning {
		f.err = ErrSessionRunning
		return m, nil
	}
	words := f.words()
	if words == "" {
		f.err = errNothingToSend
		return m, nil
	}
	f.err, f.sending = nil, true
	source, id := m.questionSource, f.q.ID
	return m, func() tea.Msg {
		line, err := source.AnswerQuestion(context.Background(), id, words)
		return answeredMsg{line: line, err: err}
	}
}

// closeAnswer closes the form on a write and says what it did; a refusal
// stays on the form. Either way the list is read again.
func (m *Model) closeAnswer(msg answeredMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.answering.sending, m.answering.err = false, msg.err
		return m, m.refreshQuestions()
	}
	m.answering = answerForm{}
	m.err, m.notice = nil, msg.line
	return m, m.refreshQuestions()
}

// agoText is when something happened, from now.
func (m *Model) agoText(at time.Time) string {
	if at.IsZero() {
		return "unknown"
	}
	if d := domain.ShortDuration(m.now().Sub(at)); d != "now" {
		return d + " ago"
	}
	return "now"
}

// questionLine draws a question as a row of the tasks tab: its kind where a
// task's state is, where it was asked and its words, and when.
func (m *Model) questionLine(q OpenQuestion, width int) string {
	right := m.parts.Muted(m.agoText(q.Asked))
	room := width - 2 - libraryStateWidth - theme.Cells(m.agoText(q.Asked)) - 1
	scope := m.parts.RepoName(q.Scope, max(1, room))
	text := m.parts.InkStyle().Render(theme.Truncate(" · "+strings.Join(strings.Fields(q.Text), " "), max(0, room-theme.Cells(scope))))
	left := "  " + m.parts.Muted(theme.Pad(string(q.Kind), libraryStateWidth)) + scope + text
	return theme.Justify(left, right, width, theme.CutLeft)
}

// sessionText is what an answer would do to the asking session, in words.
func sessionText(q OpenQuestion) string {
	switch {
	case q.Live == domain.LivenessRunning:
		return "still running · enter sends nothing until it ends"
	case q.Gone:
		return "its directory is gone · enter starts a new agent with your answer"
	case q.Session == "":
		return "no session to resume · enter starts a fresh one, told why"
	case q.Live == domain.LivenessDead:
		return "ended · enter resumes it"
	}
	return "not measured · enter resumes it unless it runs"
}

// askedText is when and how cappy knows it was asked.
func (m *Model) askedText(q OpenQuestion) string {
	text := m.agoText(q.Asked) + " · " + string(q.Kind)
	if q.Inferred {
		text += " · inferred, cappy's reading"
	}
	return text
}

// openQuestionLines is the selected question whole at width, where the tasks
// tab previews a task.
func (m *Model) openQuestionLines(q OpenQuestion, width int) []string {
	lines := []string{m.parts.RepoName(q.Scope, width)}
	details := []theme.Detail{m.detailRow("asked", m.askedText(q)), m.detailRow("session", sessionText(q))}
	if q.Command != "" {
		details = append(details, m.detailRow("run", q.Command))
	}
	lines = append(lines, m.parts.DetailRows(details, width)...)
	for _, folded := range strings.Split(theme.Fold(strings.Join(strings.Fields(q.Text), " "), width), "\n") {
		lines = append(lines, m.parts.InkStyle().Render(folded))
	}
	return lines
}

// answerFormBody is the form, drawn where the list is.
func (m *Model) answerFormBody() string {
	f := m.answering
	width := max(1, m.width-formLabel)
	height := m.contentHeight()
	lines := []string{
		m.parts.Heading(theme.Truncate("  answer · "+f.q.Scope, m.width)),
		m.formLine("asked", m.parts.InkStyle().Render(theme.Truncate(m.askedText(f.q), width))),
	}
	session := m.parts.InkStyle()
	if f.q.Live == domain.LivenessRunning && f.q.Session != "" {
		session = m.parts.ToneStyle(theme.StatusWarning)
	}
	lines = append(lines, m.formLine("session", session.Render(theme.Truncate(sessionText(f.q), width))))
	if f.q.Command != "" {
		lines = append(lines, m.formLine("run", m.parts.InkStyle().Render(theme.Truncate(f.q.Command, width))))
	}
	text := wrap(strings.Join(strings.Fields(f.q.Text), " "), width)
	for i, part := range text[:min(len(text), 4)] {
		name := ""
		if i == 0 {
			name = "question"
		}
		lines = append(lines, m.formLine(name, m.parts.InkStyle().Render(part)))
	}
	lines = append(lines, m.answerLines(width)...)
	if f.sending {
		lines = append(lines, m.formLine("", m.parts.Muted(theme.Truncate("sending…", width))))
	}
	if f.err != nil {
		reason := f.err.Error()
		if errors.Is(f.err, ErrSessionRunning) {
			reason = "the session is still running: nothing was sent"
		}
		lines = append(lines, m.formLine("refused", m.parts.Tone(theme.StatusNegative, theme.Truncate(reason, width))))
	}
	return strings.Join(padLines(lines, height), "\n") + "\n"
}

// answerLines are the answer's controls: two buttons, a radio list, or a
// text area, and the other field beside any options.
func (m *Model) answerLines(width int) []string {
	f := m.answering
	if f.openKind() {
		area := f.area
		area.SetWidth(max(1, width-2))
		var lines []string
		for i, line := range strings.Split(area.View(), "\n") {
			name := ""
			if i == 1 {
				name = "answer"
			}
			lines = append(lines, m.formLine(name, line))
		}
		return lines
	}
	var lines []string
	if f.q.Kind == QuestionYesNo {
		var buttons []string
		for i, option := range f.q.Options {
			b := theme.Button{Label: theme.Truncate(option, max(1, width/2-8)), Tone: theme.ToneSecondary}
			if i == f.choice {
				b.Tone = theme.TonePrimary
				if !f.otherFocus {
					b.State = theme.ControlFocus
				}
			}
			buttons = append(buttons, m.parts.Button(b).View)
		}
		lines = append(lines, m.formLine("answer", strings.Join(buttons, "")))
	} else {
		for i, option := range f.q.Options {
			state := theme.ControlNormal
			if i == f.choice && !f.otherFocus {
				state = theme.ControlFocus
			}
			name := ""
			if i == 0 {
				name = "answer"
			}
			lines = append(lines, m.formLine(name, m.parts.Radio(theme.Truncate(option, max(1, width-4)), i == f.choice, state).View))
		}
	}
	return append(lines, m.formLine("other", m.fieldView(f.other, false, width)))
}

// answerFooter names what the form's keys do now.
func (m *Model) answerFooter() string {
	f := m.answering
	pairs := [][2]string{{"enter", "send"}}
	if !f.openKind() {
		pairs = append(pairs, [2]string{"tab", "other"}, [2]string{"arrows", "choose"})
	}
	return m.keyLine(append(pairs, [2]string{"esc", "abandon"}))
}

// questionsHelp is the keys the tasks tab's questions add.
func questionsHelp() [][2]string {
	return [][2]string{
		{"asking", "open questions an agent ended on lead the list, newest first"},
		{"enter", "on a question, answer it: a form of buttons, options or text, and an other field"},
		{"", "enter again sends it, resuming the session that asked, or starting a new agent where its directory is gone; esc abandons"},
		{"tab / arrows", "in the form, the other field / choose an option"},
		{"x", "on a question, dismiss it after y in a modal: it closes, and nothing is resumed"},
	}
}

// questionsDetail is the cockpit's count of open questions, from the tasks
// tab's own reading, or which reading it does not have.
func (m *Model) questionsDetail() theme.Detail {
	d := theme.Detail{Label: "questions"}
	switch {
	case m.questionSource == nil:
		d.Value = m.parts.Muted("not wired")
	case m.questionsErr != nil:
		d.Value = m.parts.Tone(theme.StatusWarning, "unreadable")
	case !m.questionsRead:
		d.Value = m.parts.Muted("not read yet")
	default:
		d.Value = m.counter(len(m.questions), "open")
	}
	return d
}

// questionsStatus is the tasks tab's reading's count of open questions, or which
// reading it does not have; nothing where no source is wired.
func (m *Model) questionsStatus() string {
	switch {
	case m.questionSource == nil:
		return ""
	case m.questionsErr != nil:
		return m.parts.Tone(theme.StatusWarning, "questions unreadable")
	case !m.questionsRead:
		return m.parts.Muted("questions not read")
	}
	return m.counter(len(m.questions), "asking")
}
