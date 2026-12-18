package tui

import (
	"context"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// TaskSaver writes a task down and answers with one line saying what was
// saved. Declared here beside its consumer; what a task is, where the library
// lives and whether it is copied anywhere else are the agent context's, and
// this package knows only the two things the operator typed.
//
// It saves and does nothing else. The form launches nothing, queues nothing
// and scopes the task to no project: writing something down is the whole of
// what the tasks tab's n is for, and a board that could start work from a
// form would be `run` reached sideways.
//
// The composition root's saver is agentrun's SaveTask, so a task saved here
// lands in the same library chat's /add writes to and is projected as every
// save is.
type TaskSaver interface {
	SaveTask(ctx context.Context, title, prompt string) (string, error)
}

// WithTaskSaver is what makes n more than a key that does nothing. A board
// built without one offers no form at all.
func WithTaskSaver(saver TaskSaver) Option {
	return func(m *Model) { m.saver = saver }
}

// TaskDraft is what the drafter made of the typed words: the title and the
// prompt the task would be saved with, and — where no model drafted them —
// why not. This package's own value, for the reason LibraryTask is.
type TaskDraft struct {
	Title  string
	Prompt string
	Note   string
}

// TaskDrafter turns the typed words into a draft. Declared here beside its
// consumer; which model, which prompt and what happens when there is none are
// the composition root's and the model context's. It never fails: a draft
// nobody could make is the words themselves, with a Note saying why.
type TaskDrafter interface {
	DraftTask(ctx context.Context, words string) TaskDraft
}

// WithTaskDrafter is the form's other half. A board with a saver and no
// drafter offers no form, because a form that could only save the words raw
// would be a second fallback rule beside the model context's.
func WithTaskDrafter(drafter TaskDrafter) Option {
	return func(m *Model) { m.drafter = drafter }
}

// taskForm is the task being written: theme's text area of words, and the
// draft made of them once enter asks for one. A second enter saves the draft and
// esc throws the form away; there is no question between the two, because
// the draft on the tab is what is read before enter, and a y after it would
// be a third press confirming the second.
type taskForm struct {
	open     bool
	field    theme.TextArea
	drafting bool
	drafted  bool
	// seq tells a draft that arrives after esc or a later enter from the one
	// the form is waiting for.
	seq   int
	draft TaskDraft
	// batch is m's scratch pad: many lines, one task each, and saved what
	// became of them.
	batch bool
	saved []TaskLine
}

// taskSavedMsg carries a save's outcome back to the update loop, whatever
// the form has done since: the form closed when the save was asked for.
type taskSavedMsg struct {
	line string
	err  error
}

// draftMsg carries one draft back to the update loop.
type draftMsg struct {
	seq   int
	draft TaskDraft
}

// openTaskForm is the tasks tab's n, and its button. Nothing is written until
// enter is pressed on the draft it shows.
func (m *Model) openTaskForm() {
	if m.saver == nil || m.drafter == nil {
		return
	}
	m.err = nil
	field := m.parts.TextArea(theme.FieldFocus, m.width-formLabel, taskFieldRows)
	// A prompt is as long as it needs to be: the library has no limit, so the
	// field has none.
	field.CharLimit, field.MaxHeight = 0, 0
	m.form = taskForm{open: true, field: field, seq: m.form.seq + 1}
}

// taskFieldRows is the text area's height inside its box; a longer task
// scrolls to where the cursor is.
const taskFieldRows = 4

// handleFormKey edits the form. Every printable key is the text area's here,
// which is why the form is routed before any tab's own keymap: q in a task is
// a letter. Enter is the form's, not a line break: it drafts, then saves.
//
// Esc closes the form, drafted or not, and records no answer: the form asks
// no question, so the last-answer rule has nothing to decline.
func (m *Model) handleFormKey(msg tea.KeyPressMsg, key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc":
		m.form = taskForm{seq: m.form.seq + 1}
		return m, nil
	}
	if m.form.batch {
		return m.handleScratchKey(msg, key)
	}
	if m.form.drafting {
		return m, nil
	}
	if m.form.drafted {
		if key == "enter" {
			return m.save()
		}
		return m, nil
	}
	if key == "enter" {
		words := strings.TrimSpace(m.form.field.Value())
		if words == "" {
			return m, nil
		}
		m.err = nil
		// A remote worker drafts as it saves and is slow to answer, so the
		// preview would only echo the words back after a wait: enter saves.
		if m.workerRead && !m.worker.Local {
			drafter := m.drafter
			m.form = taskForm{seq: m.form.seq + 1}
			return m, m.saveTask(func(ctx context.Context) TaskDraft { return drafter.DraftTask(ctx, words) })
		}
		m.form.seq++
		m.form.drafting = true
		m.form.field.Blur()
		drafter, seq := m.drafter, m.form.seq
		return m, func() tea.Msg {
			return draftMsg{seq: seq, draft: drafter.DraftTask(context.Background(), words)}
		}
	}
	// The cursor's blink is dropped: theme's cursor is steady.
	m.form.field, _ = m.form.field.Update(msg)
	return m, nil
}

// applyDraft shows the draft, which enter then saves. A draft for a form that has since been
// closed or re-submitted is dropped: it answers a question nobody is asking.
func (m *Model) applyDraft(msg draftMsg) {
	if !m.form.open || !m.form.drafting || msg.seq != m.form.seq {
		return
	}
	m.form.drafting = false
	m.form.drafted = true
	m.form.draft = msg.draft
}

// save is the form's second enter. It closes the form at once and saves in
// the background; the outcome arrives as a toast, a failure's words in the bar.
func (m *Model) save() (tea.Model, tea.Cmd) {
	draft := m.form.draft
	m.form = taskForm{seq: m.form.seq + 1}
	return m, m.saveTask(func(context.Context) TaskDraft { return draft })
}

// saveTask drafts and saves off the update loop.
func (m *Model) saveTask(draft func(context.Context) TaskDraft) tea.Cmd {
	saver := m.saver
	return func() tea.Msg {
		ctx := context.Background()
		d := draft(ctx)
		line, err := saver.SaveTask(ctx, d.Title, d.Prompt)
		return taskSavedMsg{line: line, err: err}
	}
}

// applySaved says what was written down, or why nothing was.
func (m *Model) applySaved(msg taskSavedMsg) tea.Cmd {
	if msg.err != nil {
		m.err = msg.err
		return nil
	}
	m.declined, m.err, m.notice = false, nil, msg.line
	return m.refreshLibrary()
}

// taskFormBody is the form, drawn where the library list is: theme's text
// area of words being typed, then — once drafted — the title and the prompt as
// they will be saved and why no model drafted them where none did, every line
// inside the terminal. A prompt longer than the space shows its end, which is
// where the operator is reading to.
func (m *Model) taskFormBody() string {
	width := max(1, m.width-formLabel)
	height := m.libraryHeight()

	lines := []string{m.parts.Heading(theme.Truncate("  new task · written down, not run", m.width))}

	switch {
	case m.form.drafted:
		d := m.form.draft
		lines = append(lines, m.formLine("title", m.parts.InkStyle().Render(theme.Truncate(d.Title, width))))
		if d.Note != "" {
			lines = append(lines, m.formLine("note", m.parts.Tone(theme.StatusWarning, theme.Truncate("not drafted: "+d.Note, width))))
		}
		lines = append(lines, m.wrapped("prompt", d.Prompt, width, height-len(lines), m.parts.InkStyle())...)
	default:
		field := m.form.field
		field.SetWidth(max(1, width-2))
		for i, line := range strings.Split(field.View(), "\n") {
			name := ""
			if i == 1 {
				name = "task"
			}
			lines = append(lines, m.formLine(name, line))
		}
		if m.form.drafting {
			lines = append(lines, m.formLine("", m.parts.Muted(theme.Truncate("drafting a title and a prompt…", width))))
		}
	}
	return strings.Join(padLines(lines, height), "\n") + "\n"
}

// wrapped draws text under one label, keeping its last room lines.
func (m *Model) wrapped(name, text string, width, room int, style lipgloss.Style) []string {
	parts := wrap(text, width)
	if len(parts) > max(0, room) {
		parts = parts[len(parts)-max(0, room):]
	}
	lines := make([]string, len(parts))
	for i, part := range parts {
		if i > 0 {
			name = ""
		}
		lines[i] = m.formLine(name, style.Render(part))
	}
	return lines
}

// formLabel is the cells a form line's label takes: two in, then eight.
const formLabel = 10

func (m *Model) formLine(name, value string) string {
	return "  " + m.parts.Muted(theme.Pad(name, formLabel-2)) + value
}

// fieldView is a form's theme text input drawn width cells wide, in its error
// state where refused says the last enter was.
func (m *Model) fieldView(in textinput.Model, refused bool, width int) string {
	if refused {
		in.SetStyles(m.parts.TextInputStyles(theme.FieldError))
	}
	in.SetWidth(max(1, width-theme.Cells(in.Prompt)-1))
	return in.View()
}

// wrap cuts text into lines of at most width cells, keeping its own line
// breaks. It is a hard wrap rather than theme.Fold's word wrap: this is a
// field being typed into, and a word jumping lines under the cursor reads as a
// lost key.
func wrap(text string, width int) []string {
	return strings.Split(ansi.Hardwrap(text, max(1, width), true), "\n")
}
