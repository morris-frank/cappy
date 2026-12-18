package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// stubQuestions is the port, recording every write it is handed.
type stubQuestions struct {
	list     []OpenQuestion
	err      error
	answered []string // "id=words"
	answer   error
	dismiss  []string
}

func (s *stubQuestions) OpenQuestions(context.Context) ([]OpenQuestion, error) { return s.list, s.err }

func (s *stubQuestions) AnswerQuestion(_ context.Context, id, words string) (string, error) {
	if s.answer != nil {
		return "", s.answer
	}
	s.answered = append(s.answered, id+"="+words)
	return "answered · resuming the session", nil
}

// DismissQuestion closes id and drops it from the list, as a store would.
func (s *stubQuestions) DismissQuestion(_ context.Context, id string) (string, error) {
	s.dismiss = append(s.dismiss, id)
	kept := s.list[:0:0]
	for _, q := range s.list {
		if q.ID != id {
			kept = append(kept, q)
		}
	}
	s.list = kept
	return "dismissed · nothing was resumed", nil
}

func openQuestions() []OpenQuestion {
	return []OpenQuestion{
		{
			ID: "q-old", Scope: "acme/hub", Asked: now.Add(-3 * time.Hour), Text: "Ship the migration tonight?",
			Options: []string{"yes", "no"}, Kind: QuestionYesNo, Session: "s1", Live: domain.LivenessDead,
		},
		{
			ID: "q-new", Scope: "morris-frank/cappy", Asked: now.Add(-5 * time.Minute), Text: "Which store should the sessions live in?",
			Options: []string{"SQLite", "the bucket"}, Kind: QuestionChoice, Session: "s2", Live: domain.LivenessDead,
		},
		{
			ID: "q-open", Scope: "workspace root", Asked: now.Add(-time.Hour), Text: "What should the lane be called?",
			Kind: QuestionOpen, Inferred: true, Live: domain.LivenessUnknown,
		},
	}
}

func questionsBoard(t *testing.T, q *stubQuestions, width, height int, opts ...Option) *Model {
	t.Helper()
	m := New(stubSource{}, append([]Option{
		WithBoard(fixture()), WithClock(func() time.Time { return now }),
		WithSize(width, height), WithQuestions(q),
	}, opts...)...)
	drain(m, m.switchTo(screenTasks))
	return m
}

// send is enter, and the read the form's write asks for.
func send(t *testing.T, m *Model) {
	t.Helper()
	_, cmd := enter(m)
	run(t, m, cmd)
}

// selectQuestion moves the cursor to id the way an operator does.
func selectQuestion(t *testing.T, m *Model, id string) {
	t.Helper()
	m.libraryCursor = 0
	for range m.shownRows() {
		if q, ok := m.selectedQuestion(); ok && q.ID == id {
			return
		}
		key(m, "down")
	}
	t.Fatalf("no question %q on the tasks tab", id)
}

// There is no questions tab: the open questions are the tasks tab's first
// section, under their own heading above the library's groups, and the
// tab's acting keys on a question row reach no task.
func TestOpenQuestionsAreASectionOfTheTasksTab(t *testing.T) {
	t.Parallel()
	for _, tb := range tabs {
		if tb.name == "questions" {
			t.Fatalf("the strip still has a questions tab")
		}
	}
	q := &stubQuestions{list: openQuestions()}
	m := questionsBoard(t, q, 100, 32, WithTaskStates(stubTaskStates{list: TaskList{Tasks: []LibraryTask{savedTask("write the docs", TaskSaved)}}}))
	run(t, m, m.refreshLibrary())
	got := frame(m)
	asking, saved := strings.Index(got, "asking · 3"), strings.Index(got, "saved · 1")
	if asking < 0 || saved < 0 || asking > saved {
		t.Fatalf("the questions are not a section above the tasks:\n%s", got)
	}
	if !strings.Contains(got, "3 asking") {
		t.Errorf("the stats line does not count the open questions:\n%s", got)
	}
	selectQuestion(t, m, "q-new")
	if _, ok := m.selectedTask(); ok {
		t.Errorf("a question row is a selected task")
	}
	if got := frame(m); !strings.Contains(got, "not measured") && !strings.Contains(got, "ended · enter resumes it") {
		t.Errorf("the pane does not show the selected question:\n%s", got)
	}
	key(m, "d")
	if m.confirming.open() {
		t.Errorf("d on a question asked to delete a task")
	}
	for range m.shownRows() {
		key(m, "down")
	}
	key(m, "enter")
	key(m, "x")
	if m.answering.open || m.confirming.open() {
		t.Errorf("enter or x on a task row acted as on a question")
	}
}

// Every open question is listed newest first, with its scope, when it was
// asked, its kind and the question.
func TestTheQuestionsSectionListsEveryOpenQuestionNewestFirst(t *testing.T) {
	t.Parallel()
	m := questionsBoard(t, &stubQuestions{list: openQuestions()}, 100, 32)
	got := frame(m)
	newest, middle, oldest := strings.Index(got, "morris-frank/cappy · "), strings.Index(got, "workspace root · "), strings.Index(got, "acme/hub · ")
	if newest < 0 || middle < 0 || oldest < 0 || (newest >= middle || middle >= oldest) {
		t.Fatalf("the questions are not listed newest first:\n%s", got)
	}
	for _, want := range []string{"morris-frank/cappy", "5m ago", "choice", "yes-no", "open", "workspace root"} {
		if !strings.Contains(got, want) {
			t.Errorf("the tab does not say %q:\n%s", want, got)
		}
	}
}

// A port that failed and one not read yet are each said on the tasks tab's
// stats line, and never drawn as none asking; an empty read is.
func TestTheQuestionsSectionNeverDrawsUnknownAsNone(t *testing.T) {
	t.Parallel()
	failed := questionsBoard(t, &stubQuestions{err: errors.New("questions: permission denied")}, 120, 32)
	if got := frame(failed); !strings.Contains(got, "questions unreadable") || strings.Contains(got, "0 asking") {
		t.Errorf("a failed read is not said:\n%s", got)
	}
	unread := New(stubSource{}, WithBoard(fixture()), WithSize(120, 32), WithQuestions(&stubQuestions{}))
	unread.switchTo(screenTasks)
	if got := frame(unread); !strings.Contains(got, "questions not read") || strings.Contains(got, "0 asking") {
		t.Errorf("an unread section is not said:\n%s", got)
	}
	none := questionsBoard(t, &stubQuestions{}, 120, 32)
	if got := frame(none); !strings.Contains(got, "0 asking") || strings.Contains(got, "  asking · ") {
		t.Errorf("an empty read is not said as none asking, or drew a heading:\n%s", got)
	}
}

// A yes/no question is answered by two buttons, and enter hands the chosen
// one to the answer use case and closes the form.
func TestAYesNoQuestionIsTwoButtonsAndEnterSendsTheChoice(t *testing.T) {
	t.Parallel()
	q := &stubQuestions{list: openQuestions()}
	m := questionsBoard(t, q, 100, 32)
	selectQuestion(t, m, "q-old")
	send(t, m)
	got := frame(m)
	if !strings.Contains(got, " yes ") || !strings.Contains(got, " no ") || !strings.Contains(got, "other") {
		t.Fatalf("the yes/no form is not two buttons and an other field:\n%s", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	send(t, m)
	if len(q.answered) != 1 || q.answered[0] != "q-old=no" {
		t.Fatalf("enter sent %q, want q-old=no", q.answered)
	}
	if m.answering.open {
		t.Errorf("the form stayed open after a sent answer")
	}
}

// A choice is a radio list of its options; enter sends the one chosen.
func TestAChoiceIsARadioListOfItsOptions(t *testing.T) {
	t.Parallel()
	q := &stubQuestions{list: openQuestions()}
	m := questionsBoard(t, q, 100, 32)
	selectQuestion(t, m, "q-new")
	send(t, m)
	got := frame(m)
	if !strings.Contains(got, "◉ SQLite") || !strings.Contains(got, "○ the bucket") {
		t.Fatalf("the choice is not a radio list:\n%s", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := frame(m); !strings.Contains(got, "◉ the bucket") {
		t.Errorf("↓ did not choose the next option:\n%s", got)
	}
	send(t, m)
	if len(q.answered) != 1 || q.answered[0] != "q-new=the bucket" {
		t.Errorf("enter sent %q", q.answered)
	}
}

// "other" is a free-text answer on any kind with options, and wins where it
// holds words.
func TestOtherIsAFreeTextAnswerThatWins(t *testing.T) {
	t.Parallel()
	q := &stubQuestions{list: openQuestions()}
	m := questionsBoard(t, q, 100, 32)
	selectQuestion(t, m, "q-new")
	send(t, m)
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	typeText(m, "neither, use postgres")
	send(t, m)
	if len(q.answered) != 1 || q.answered[0] != "q-new=neither, use postgres" {
		t.Errorf("enter sent %q", q.answered)
	}
}

// An access question is marked as one, shows the step the operator runs, and
// is answered Done. The words are 01a12c21's, as that agent would now mark them.
func TestAnAccessQuestionShowsItsStepAndIsAnsweredDone(t *testing.T) {
	t.Parallel()
	q := &stubQuestions{list: []OpenQuestion{{
		ID: "q-access", Scope: "acme/terraform", Asked: now.Add(-time.Minute),
		Text: "The read-only plan needs fresh application-default credentials.", Options: []string{"Done"},
		Kind: QuestionAccess, Command: "gcloud auth application-default login", Session: "s3", Live: domain.LivenessDead,
	}}}
	m := questionsBoard(t, q, 100, 32)
	selectQuestion(t, m, "q-access")
	if got := frame(m); !strings.Contains(got, "access") || !strings.Contains(got, "gcloud auth application-default login") {
		t.Fatalf("the access question is not marked with its step:\n%s", got)
	}
	send(t, m)
	if got := frame(m); !strings.Contains(got, "gcloud auth application-default login") {
		t.Errorf("the form does not show the step:\n%s", got)
	}
	send(t, m)
	if len(q.answered) != 1 || q.answered[0] != "q-access=Done" {
		t.Errorf("enter sent %q, want q-access=Done", q.answered)
	}
}

// An open question is a text area; an empty one sends nothing.
func TestAnOpenQuestionIsATextArea(t *testing.T) {
	t.Parallel()
	q := &stubQuestions{list: openQuestions()}
	m := questionsBoard(t, q, 100, 32)
	selectQuestion(t, m, "q-open")
	send(t, m)
	send(t, m)
	if len(q.answered) != 0 || !m.answering.open {
		t.Fatalf("an empty answer was sent: %q", q.answered)
	}
	if got := frame(m); !strings.Contains(got, "╭") {
		t.Errorf("the open answer is not theme's text area:\n%s", got)
	}
	typeText(m, "tui-questions")
	send(t, m)
	if len(q.answered) != 1 || q.answered[0] != "q-open=tui-questions" {
		t.Errorf("enter sent %q", q.answered)
	}
}

// Nothing switches tab while the form is open: tab moves inside it and a
// digit is text; esc abandons and sends nothing.
func TestNothingSwitchesTabWhileTheFormIsOpenAndEscAbandons(t *testing.T) {
	t.Parallel()
	q := &stubQuestions{list: openQuestions()}
	m := questionsBoard(t, q, 100, 32)
	selectQuestion(t, m, "q-open")
	send(t, m)
	pressTab(m, false)
	key(m, "1")
	click(m, 2, m.tabLine())
	if m.screen != screenTasks || !m.answering.open {
		t.Fatalf("the form let the screen change to %q", m.tabName())
	}
	key(m, "esc")
	if m.answering.open || len(q.answered) != 0 {
		t.Errorf("esc did not abandon: open %v, answered %q", m.answering.open, q.answered)
	}
}

// A session still measured running is said on the form, and enter sends
// nothing; a refusal the use case measures at the press is said the same way.
func TestARunningSessionIsSaidAndSendsNothing(t *testing.T) {
	t.Parallel()
	list := openQuestions()
	list[0].Live = domain.LivenessRunning
	q := &stubQuestions{list: list}
	m := questionsBoard(t, q, 100, 32)
	selectQuestion(t, m, "q-old")
	send(t, m)
	if got := frame(m); !strings.Contains(got, "still running") {
		t.Fatalf("the form does not say the session is running:\n%s", got)
	}
	send(t, m)
	if len(q.answered) != 0 {
		t.Fatalf("a running session was sent %q", q.answered)
	}

	late := &stubQuestions{list: openQuestions(), answer: fmt.Errorf("wrapped: %w", ErrSessionRunning)}
	m = questionsBoard(t, late, 100, 32)
	selectQuestion(t, m, "q-new")
	send(t, m)
	send(t, m)
	if got := frame(m); !m.answering.open || !strings.Contains(got, "still running") {
		t.Errorf("a refusal at the press is not said on the form:\n%s", got)
	}
}

// Enter is the one send, and the form says before the press what it will do:
// where the asking session's directory is gone it starts a new agent with the
// answer, through the same AnswerQuestion; nothing offers saving it as a task.
func TestTheFormSaysWhatEnterWillDoAndEnterIsTheOnlySend(t *testing.T) {
	t.Parallel()
	list := openQuestions()
	list[1].Gone = true
	q := &stubQuestions{list: list}
	m := questionsBoard(t, q, 120, 32)
	for id, want := range map[string]string{
		"q-old":  "enter resumes it",
		"q-new":  "enter starts a new agent with your answer",
		"q-open": "enter starts a fresh one",
	} {
		selectQuestion(t, m, id)
		send(t, m)
		if got := frame(m); !strings.Contains(got, want) || strings.Contains(got, "ctrl+s") {
			t.Errorf("%s: the form does not say %q, or offers ctrl+s:\n%s", id, want, got)
		}
		key(m, "esc")
	}
	selectQuestion(t, m, "q-new")
	send(t, m)
	send(t, m)
	if len(q.answered) != 1 || q.answered[0] != "q-new=SQLite" || m.answering.open {
		t.Errorf("enter on a gone directory answered %q, form open %v; want it sent and closed", q.answered, m.answering.open)
	}
}

// The press does not wait on the worker: the answer is a command, the form
// says it is sending and takes no key until it is back.
func TestAnAnswerIsSentOffTheUpdateLoop(t *testing.T) {
	t.Parallel()
	q := &stubQuestions{list: openQuestions()}
	m := questionsBoard(t, q, 100, 32)
	selectQuestion(t, m, "q-new")
	send(t, m)
	_, cmd := enter(m)
	if cmd == nil || len(q.answered) != 0 || !m.answering.sending {
		t.Fatalf("enter answered %q in the update loop (sending %v)", q.answered, m.answering.sending)
	}
	if got := frame(m); !strings.Contains(got, "sending") {
		t.Errorf("the form does not say it is sending:\n%s", got)
	}
	key(m, "esc")
	run(t, m, cmd)
	if len(q.answered) != 1 || m.answering.open {
		t.Errorf("answered %q, form open %v; want one answer and the form closed", q.answered, m.answering.open)
	}
}

// The cockpit counts the open questions from the tab's own reading, and says
// a reading it does not have rather than zero.
func TestTheCockpitCountsOpenQuestions(t *testing.T) {
	t.Parallel()
	m := cockpitBoard(t, 100, 40, WithQuestions(&stubQuestions{list: openQuestions()}))
	if got := frame(m); !strings.Contains(got, "questions") || !strings.Contains(got, "3 open") {
		t.Errorf("the cockpit does not count the open questions:\n%s", got)
	}
	failed := cockpitBoard(t, 100, 40, WithQuestions(&stubQuestions{err: errors.New("boom")}))
	if got := frame(failed); strings.Contains(got, "0 open") || !strings.Contains(got, "unreadable") {
		t.Errorf("a failed read is drawn as a count:\n%s", got)
	}
}

// x asks in a modal before dismissing, only y dismisses, and a dismissed
// question leaves the tasks tab and the cockpit's count; nothing is answered.
func TestXDismissesAQuestionOnlyAfterYInAModal(t *testing.T) {
	t.Parallel()
	q := &stubQuestions{list: openQuestions()}
	m := questionsBoard(t, q, 100, 32)
	selectQuestion(t, m, "q-old")

	key(m, "x")
	if got := frame(m); !m.confirming.open() || !strings.Contains(got, "dismiss") || !strings.Contains(got, "Ship the migration") {
		t.Fatalf("x did not ask in a modal naming the question:\n%s", got)
	}
	key(m, "n")
	if len(q.dismiss) != 0 || m.confirming.open() {
		t.Fatalf("a declined dismissal dismissed %v", q.dismiss)
	}

	key(m, "x")
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	run(t, m, cmd)
	if strings.Join(q.dismiss, ",") != "q-old" || len(q.answered) != 0 {
		t.Fatalf("dismissed %v, answered %v, want q-old dismissed and nothing answered", q.dismiss, q.answered)
	}
	if got := frame(m); strings.Contains(got, "acme/hub · ") {
		t.Errorf("the dismissed question is still on the tab:\n%s", got)
	}
	drain(m, m.switchTo(screenCockpit))
	if got := frame(m); !strings.Contains(got, "2 open") {
		t.Errorf("the cockpit does not count two open questions:\n%s", got)
	}
}

// Every line of the list and of each form fits at 50, 60 and 80 columns, and
// reads under NO_COLOR with no glyphs.
func TestTheQuestionsSectionFitsAndReadsPlainly(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, width := range []int{50, 60, 80} {
		for _, id := range []string{"", "q-old", "q-new", "q-open"} {
			m := questionsBoard(t, &stubQuestions{list: openQuestions()}, width, 24, WithGlyphs(theme.PlainWords()))
			if id != "" {
				selectQuestion(t, m, id)
				send(t, m)
			}
			for _, helping := range []bool{false, true} {
				m.helping = helping && id == ""
				got := frame(m)
				if strings.Contains(got, "\x1b[") {
					t.Errorf("at %d (%s) the tab carries colour under NO_COLOR", width, id)
				}
				for _, line := range strings.Split(got, "\n") {
					if w := lipgloss.Width(line); w > width {
						t.Errorf("at %d (%s, help %v) a line is %d wide: %q", width, id, helping, w, line)
					}
				}
			}
		}
	}
}
