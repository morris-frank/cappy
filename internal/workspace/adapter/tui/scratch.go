package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// TaskBatchSaver drafts and saves one task per non-empty line, the lines
// drafted as one set, and answers what became of each. It saves and does
// nothing else, for TaskSaver's reason. An error is the whole set refused; a
// line that failed alone is its TaskLine's Err.
type TaskBatchSaver interface {
	SaveTasks(ctx context.Context, lines []string) ([]TaskLine, error)
}

// TaskLine is one line of the scratch pad as saved: the title it was saved
// under and anything said beside it, or why it was not.
type TaskLine struct {
	Line  string
	Title string
	Note  string
	Err   string
}

// WithTaskBatchSaver is what makes m open the scratch pad. A board built
// without one offers none.
func WithTaskBatchSaver(saver TaskBatchSaver) Option {
	return func(m *Model) { m.batchSaver = saver }
}

// scratchFieldRows is the scratch pad's height: room for a pasted list.
const scratchFieldRows = 8

// batchSavedMsg carries the set's outcome back to the update loop.
type batchSavedMsg struct {
	seq   int
	lines []TaskLine
	err   error
}

// openScratchPad is m, for many: the task form holding many lines, one task each.
// Enter breaks a line here, so ctrl+s submits; nothing is written until then.
func (m *Model) openScratchPad() {
	if m.batchSaver == nil {
		return
	}
	m.err = nil
	field := m.parts.TextArea(theme.FieldFocus, m.width-formLabel, scratchFieldRows)
	field.CharLimit, field.MaxHeight = 0, 0
	m.form = taskForm{open: true, batch: true, field: field, seq: m.form.seq + 1}
}

// handleScratchKey edits the pad. Its drafting is the set being saved, and
// drafted the outcome on the tab, which any key but a quit then closes.
func (m *Model) handleScratchKey(msg tea.KeyPressMsg, key string) (tea.Model, tea.Cmd) {
	switch {
	case m.form.drafting:
		return m, nil
	case m.form.drafted:
		m.form = taskForm{seq: m.form.seq + 1}
		return m, nil
	case key == "ctrl+s":
		var lines []string
		for _, line := range strings.Split(m.form.field.Value(), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				lines = append(lines, line)
			}
		}
		if len(lines) == 0 {
			return m, nil
		}
		m.err = nil
		m.form.seq++
		m.form.drafting = true
		m.form.field.Blur()
		saver, seq := m.batchSaver, m.form.seq
		return m, func() tea.Msg {
			saved, err := saver.SaveTasks(context.Background(), lines)
			return batchSavedMsg{seq: seq, lines: saved, err: err}
		}
	}
	m.form.field, _ = m.form.field.Update(msg)
	return m, nil
}

// applyBatch shows what became of each line. A refused set keeps the pad and
// its words and says why, as save does; anything saved re-reads the library.
func (m *Model) applyBatch(msg batchSavedMsg) tea.Cmd {
	if !m.form.open || !m.form.batch || !m.form.drafting || msg.seq != m.form.seq {
		return nil
	}
	m.form.drafting = false
	if msg.err != nil {
		m.err = msg.err
		m.form.field.Focus()
		return nil
	}
	m.form.drafted, m.form.saved = true, msg.lines
	return m.refreshLibrary()
}

// scratchBody is the pad, drawn where the library list is: the text area,
// then each line's outcome once the set is saved.
func (m *Model) scratchBody() string {
	width := max(1, m.width-formLabel)
	lines := []string{m.parts.Heading(theme.Truncate("  scratch pad · one task per line, drafted together, written down, not run", m.width))}
	switch {
	case m.form.drafted:
		for _, saved := range m.form.saved {
			if saved.Err != "" {
				lines = append(lines, m.formLine("failed", m.parts.Tone(theme.StatusNegative, theme.Truncate(saved.Line+": "+saved.Err, width))))
				continue
			}
			lines = append(lines, m.formLine("saved", m.parts.InkStyle().Render(theme.Truncate(saved.Title, width))))
			if saved.Note != "" {
				lines = append(lines, m.formLine("", m.parts.Tone(theme.StatusWarning, theme.Truncate(saved.Note, width))))
			}
		}
	default:
		field := m.form.field
		field.SetWidth(max(1, width-2))
		for i, line := range strings.Split(field.View(), "\n") {
			name := ""
			if i == 1 {
				name = "tasks"
			}
			lines = append(lines, m.formLine(name, line))
		}
		if m.form.drafting {
			lines = append(lines, m.formLine("", m.parts.Muted(theme.Truncate("drafting and saving every line…", width))))
		}
	}
	return strings.Join(padLines(lines, m.libraryHeight()), "\n") + "\n"
}

// scratchFooter is the pad's keys.
func (m *Model) scratchFooter() string {
	switch {
	case m.form.drafting:
		return m.keyLine([][2]string{{"esc", "close; the set is saved regardless"}})
	case m.form.drafted:
		return m.keyLine([][2]string{{"any key", "close"}})
	}
	return m.keyLine([][2]string{{"ctrl+s", "draft and save every line"}, {"enter", "new line"}, {"esc", "discard"}})
}
