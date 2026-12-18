package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// stubSaver stands in for the task library: it records what it was handed and
// answers with the line the board should show.
type stubSaver struct {
	title, prompt string
	calls         int
	err           error
}

func (s *stubSaver) SaveTask(_ context.Context, title, prompt string) (string, error) {
	s.calls++
	s.title, s.prompt = title, prompt
	if s.err != nil {
		return "", s.err
	}
	return "saved fix-the-flake", nil
}

// stubDrafter stands in for the model: it records the words and answers with
// its draft.
type stubDrafter struct {
	words string
	draft TaskDraft
}

func (d *stubDrafter) DraftTask(_ context.Context, words string) TaskDraft {
	d.words = words
	return d.draft
}

func drafted() *stubDrafter {
	return &stubDrafter{draft: TaskDraft{Title: "Fix the runlog flake", Prompt: "Find why the runlog test flakes.\n\nAs typed:\nthe runlog test flakes"}}
}

// savable is the fixture board on its tasks tab, with the form wired.
func savable(saver TaskSaver, drafter TaskDrafter, width int) *Model {
	m := New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(width, 32),
		WithTaskSaver(saver),
		WithTaskDrafter(drafter),
	)
	showTab(m, "tasks")
	leaveTaskFind(m)
	return m
}

func typeText(m *Model, text string) {
	for _, r := range text {
		key(m, string(r))
	}
}

// compose drives the whole first act: n, the words, enter, and the draft
// arriving as the renderer would deliver it.
func compose(m *Model, words string) {
	key(m, "n")
	typeText(m, words)
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd != nil {
		m.Update(cmd())
	}
}

// submit presses enter and delivers what it started, as the renderer would.
func submit(m *Model) {
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd != nil {
		m.Update(cmd())
	}
}

// The first act, from the key the help names. Nothing is saved until the
// second enter, and the tab shows what would be: the drafted title and
// prompt, with the typed words beside the rewrite, and asks no question.
func TestNOnTheTasksTabDraftsAndEnterSavesWithoutAsking(t *testing.T) {
	t.Parallel()
	saver, drafter := &stubSaver{}, drafted()
	m := savable(saver, drafter, 100)

	compose(m, "the runlog test flakes")

	if drafter.words != "the runlog test flakes" {
		t.Errorf("the drafter saw %q, want the typed words", drafter.words)
	}
	if saver.calls != 0 {
		t.Fatal("a task was saved before the second enter")
	}
	if m.confirming.open() {
		t.Errorf("the draft asked question %d; want none", m.confirming.kind)
	}
	got := frame(m)
	for _, want := range []string{"Fix the runlog flake", "enter save", "Find why the runlog test flakes.", "As typed:", "the runlog test flakes"} {
		if !strings.Contains(got, want) {
			t.Errorf("the pending task does not show %q:\n%s", want, got)
		}
	}
	if !strings.Contains(m.help(), "write a task down") {
		t.Error("the tasks tab's help does not name n")
	}
}

// The header's badge opens the same form a click away.
func TestTheNewTaskBadgeOpensTheForm(t *testing.T) {
	t.Parallel()
	m := savable(&stubSaver{}, drafted(), 100)

	clickOn(t, m, "n new task")

	if !m.form.open {
		t.Error("clicking the badge opened no form")
	}
}

// The second act. Only enter saves: y is no answer, since nothing asked. The
// draft reaches the saver, the tab says what was saved, and the form is gone.
func TestASecondEnterSavesTheDraftAndTheTabSaysSo(t *testing.T) {
	t.Parallel()
	saver, drafter := &stubSaver{}, drafted()
	m := savable(saver, drafter, 100)

	compose(m, "the runlog test flakes")
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if saver.calls != 0 {
		t.Fatal("y saved the draft; only enter should")
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.form.open || saver.calls != 0 {
		t.Fatalf("open = %v, saves = %d; want the form closed before the save runs", m.form.open, saver.calls)
	}
	m.Update(cmd())

	if saver.calls != 1 || saver.title != drafter.draft.Title || saver.prompt != drafter.draft.Prompt {
		t.Fatalf("saved %d times with %q / %q, want the draft once", saver.calls, saver.title, saver.prompt)
	}
	if m.Declined() || m.form.open {
		t.Errorf("declined = %v, open = %v; want a save and a closed form", m.Declined(), m.form.open)
	}
	if got := frame(m); !strings.Contains(got, "saved fix-the-flake") {
		t.Errorf("the tab never said what it saved:\n%s", got)
	}
}

// A draft nobody could make is still a task: the words and the reason, said
// on the form before the question is answered.
func TestAnUndraftedTaskSaysWhyOnTheForm(t *testing.T) {
	t.Parallel()
	saver := &stubSaver{}
	drafter := &stubDrafter{draft: TaskDraft{Title: "the runlog test flakes", Prompt: "the runlog test flakes", Note: "no OpenRouter key"}}
	m := savable(saver, drafter, 100)

	compose(m, "the runlog test flakes")

	if got := frame(m); !strings.Contains(got, "not drafted: no OpenRouter key") {
		t.Errorf("the form does not say why nothing was drafted:\n%s", got)
	}
	submit(m)
	if saver.prompt != "the runlog test flakes" {
		t.Errorf("saved %q, want the words as typed", saver.prompt)
	}
}

// Esc on the draft abandons it: nothing is saved, the form is gone, and
// nothing was declined, because nothing was asked.
func TestEscOnTheDraftSavesNothingAndAnswersNothing(t *testing.T) {
	t.Parallel()
	saver := &stubSaver{}
	m := savable(saver, drafted(), 100)

	compose(m, "the runlog test flakes")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	if saver.calls != 0 || m.form.open || m.Declined() {
		t.Errorf("saves = %d, open = %v, declined = %v; want nothing saved, a closed form, nothing declined",
			saver.calls, m.form.open, m.Declined())
	}
}

// Every printable key is text while the form is open: q is a letter in a
// task, and a digit changes no tab while somebody is typing.
func TestTheFormTakesEveryKeyAsText(t *testing.T) {
	t.Parallel()
	m := savable(&stubSaver{}, drafted(), 100)

	key(m, "n")
	for _, k := range []string{"q", "x", "n", "1", "/"} {
		if _, cmd := m.Update(tea.KeyPressMsg{Code: []rune(k)[0], Text: k}); cmd != nil {
			t.Errorf("%s did something other than type", k)
		}
	}
	if m.form.field.Value() != "qxn1/" || m.confirming.open() || m.screen != screenTasks {
		t.Errorf("words = %q, confirming = %v, screen = %v; want the keys typed and nothing else", m.form.field.Value(), m.confirming.open(), m.screen)
	}
}

// A paste is the field's other way in, and keeps its lines.
func TestAPastedTaskKeepsItsLines(t *testing.T) {
	t.Parallel()
	m := savable(&stubSaver{}, drafted(), 100)

	key(m, "n")
	m.Update(tea.PasteMsg{Content: "first line\nsecond line"})

	if m.form.field.Value() != "first line\nsecond line" {
		t.Errorf("words = %q, want the pasted text whole", m.form.field.Value())
	}
}

// Esc discards the form without asking, so nothing was declined — and a draft
// arriving after it answers nobody.
func TestEscDiscardsTheFormAndAnswersNothing(t *testing.T) {
	t.Parallel()
	saver := &stubSaver{}
	m := savable(saver, drafted(), 100)

	key(m, "n")
	typeText(m, "half a thought")
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(cmd())

	if m.form.open || m.confirming.open() || saver.calls != 0 || m.Declined() {
		t.Errorf("open = %v, asking = %v, saves = %d, declined = %v; want a closed form, nothing asked, saved or declined",
			m.form.open, m.confirming.open(), saver.calls, m.Declined())
	}
}

// A save that failed has already closed the form, and says why.
func TestAFailedSaveSaysWhy(t *testing.T) {
	t.Parallel()
	saver := &stubSaver{err: errors.New("the library is read-only")}
	m := savable(saver, drafted(), 100)

	compose(m, "the runlog test flakes")
	submit(m)

	if m.form.open {
		t.Error("a failed save reopened the form")
	}
	if got := frame(m); !strings.Contains(got, "the library is read-only") || !strings.Contains(got, failedToast) {
		t.Errorf("the failure was not said:\n%s", got)
	}
}

// A remote worker is sent the words on the first enter: no preview, the form
// closed at once, and the draft and save made off the update loop.
func TestARemoteWorkerSavesOnTheFirstEnter(t *testing.T) {
	t.Parallel()
	for _, local := range []bool{false, true} {
		saver, drafter := &stubSaver{}, drafted()
		m := savable(saver, drafter, 100)
		m.worker, m.workerRead = WorkerReading{Active: "vm", Local: local}, true

		key(m, "n")
		typeText(m, "the runlog test flakes")
		submit(m)

		if local {
			if !m.form.drafted || saver.calls != 0 {
				t.Errorf("local: drafted = %v, saves = %d; want the preview and nothing saved", m.form.drafted, saver.calls)
			}
			continue
		}
		if m.form.open || saver.calls != 1 || saver.prompt != drafter.draft.Prompt {
			t.Errorf("remote: open = %v, saves = %d, prompt %q; want one save of the draft and no form", m.form.open, saver.calls, saver.prompt)
		}
		if got := frame(m); !strings.Contains(got, "saved fix-the-flake") {
			t.Errorf("remote: the save was not said:\n%s", got)
		}
	}
}

// A board built without a saver or a drafter offers no form and no badge.
func TestABoardWithNoSaverOffersNoForm(t *testing.T) {
	t.Parallel()
	for name, m := range map[string]*Model{
		"no saver":   savable(nil, drafted(), 100),
		"no drafter": savable(&stubSaver{}, nil, 100),
	} {
		key(m, "n")
		if m.form.open || strings.Contains(frame(m), "▕  n new task") {
			t.Errorf("%s: n opened a form, or the badge was drawn, with nowhere to save a task", name)
		}
	}
}

func TestEveryTaskFormLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	words := strings.Repeat("a task far longer than any terminal it is read on ", 12)
	long := TaskDraft{
		Title:  strings.Repeat("a title far longer than any terminal ", 3),
		Prompt: strings.Repeat("a prompt that wraps several times over the width ", 12),
		Note:   strings.Repeat("a reason nothing was drafted ", 4),
	}

	for _, width := range []int{50, 60, 80} {
		for _, step := range []string{"heading", "help", "typing", "drafting", "draft"} {
			m := savable(&stubSaver{}, &stubDrafter{draft: long}, width)
			switch step {
			case "help":
				key(m, "?")
			case "typing":
				key(m, "n")
				typeText(m, words)
			case "drafting":
				key(m, "n")
				typeText(m, words)
				m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			case "draft":
				compose(m, words)
			}

			for i, line := range strings.Split(strings.TrimRight(frame(m), "\n"), "\n") {
				if got := lipgloss.Width(line); got > width {
					t.Errorf("at %d columns, on the %s, line %d is %d cells wide: %q", width, step, i, got, line)
				}
			}
		}
	}
}

// n writes a task down from every tab, not only the tasks tab's list.
func TestNOpensTheTaskFormFromEveryTab(t *testing.T) {
	t.Parallel()
	for _, tb := range tabs {
		t.Run(tb.name, func(t *testing.T) {
			m := savable(&stubSaver{}, drafted(), 100)
			showTab(m, tb.name)
			leaveTaskFind(m)
			key(m, "n")
			if !m.form.open {
				t.Errorf("n on the %s tab opened no form", tb.name)
			}
		})
	}
}

// A focused text input or an open modal takes n as its own: the tasks tab's
// find field and the repos tab's find type it, and an open confirmation or
// form never has a second form opened over it.
func TestNIsTextWhileAnInputHasFocus(t *testing.T) {
	t.Parallel()
	m := savable(&stubSaver{}, drafted(), 100)
	m.taskListFocus = false
	m.taskFind.Focus()
	key(m, "n")
	if m.form.open || m.taskFind.Value() != "n" {
		t.Errorf("n in the find field: form %v, field %q", m.form.open, m.taskFind.Value())
	}

	m = savable(&stubSaver{}, drafted(), 100)
	showTab(m, "repos")
	key(m, "/")
	key(m, "n")
	if m.form.open || m.view.query != "n" {
		t.Errorf("n in the repos find: form %v, query %q", m.form.open, m.view.query)
	}

	m = savable(&stubSaver{}, drafted(), 100)
	key(m, "n")
	typeText(m, "n")
	if seq := m.form.seq; seq != 1 || !strings.HasSuffix(m.form.field.Value(), "n") {
		t.Errorf("n in the open form reopened it (seq %d) or was not typed: %q", seq, m.form.field.Value())
	}
}
