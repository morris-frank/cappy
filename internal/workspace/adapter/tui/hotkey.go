package tui

import (
	"strings"

	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// HotkeyBinding is one desk target and the chord it answers to, as text. An
// empty Chord is a key somebody cleared; Default is a chord nobody stored.
type HotkeyBinding struct {
	Target  string
	Chord   string
	Default bool
}

// HotkeyBinder reads and writes the desk's stored hotkey bindings. Declared
// here beside its consumer; which targets are bindable, what a chord is and
// where the binding lives are the dictation context's, and this package
// carries only the text.
//
// ParseHotkey answers the chord's canonical spelling, so the question the
// board asks names the chord that will be stored and not what was typed.
// BindHotkey with an empty chord clears the target, and answers one line
// saying what was stored.
type HotkeyBinder interface {
	Hotkeys() ([]HotkeyBinding, error)
	ParseHotkey(text string) (string, error)
	BindHotkey(target, chord string) (string, error)
}

// WithHotkeyBinder is what makes b more than a key that does nothing. A board
// built without one offers no form at all.
func WithHotkeyBinder(binder HotkeyBinder) Option {
	return func(m *Model) { m.binder = binder }
}

// hotkeyForm is b's form: the bindable targets, the one selected, and the
// chord being typed for it in theme's text input, which keeps it one line.
type hotkeyForm struct {
	open     bool
	bindings []HotkeyBinding
	cursor   int
	field    textinput.Model
}

// openHotkeyForm is b, for bind; ? is the board's help, and h no key. Nothing is written until the question it ends in is
// answered y, and a decline is exit 3 on the board's last-answer rule.
func (m *Model) openHotkeyForm() {
	if m.binder == nil {
		return
	}
	bindings, err := m.binder.Hotkeys()
	if err != nil {
		m.err = err
		return
	}
	m.err = nil
	m.hotkeys = hotkeyForm{open: true, bindings: bindings, field: m.parts.TextInput(theme.FieldFocus, m.width-formLabel)}
}

// handleHotkeyKey edits the form. Printable keys are the chord's text, which
// is why it is routed before the board's keymap, exactly as the task form is.
// Esc closes it without asking, so it answers nothing.
func (m *Model) handleHotkeyKey(msg tea.KeyPressMsg, key string) (tea.Model, tea.Cmd) {
	f := &m.hotkeys
	switch key {
	case "esc":
		m.hotkeys = hotkeyForm{}
		m.err = nil
	case "up":
		f.cursor = max(0, f.cursor-1)
	case "down":
		f.cursor = min(len(f.bindings)-1, f.cursor+1)
	case "enter":
		if len(f.bindings) == 0 {
			return m, nil
		}
		target := f.bindings[f.cursor].Target
		if strings.TrimSpace(f.field.Value()) == "" {
			m.err = nil
			m.confirming = question{kind: bindHotkey, target: target}
			return m, nil
		}
		chord, err := m.binder.ParseHotkey(f.field.Value())
		if err != nil {
			m.err = err
			return m, nil
		}
		m.err = nil
		m.confirming = question{kind: bindHotkey, target: target, chord: chord}
	default:
		f.field, _ = f.field.Update(msg)
	}
	return m, nil
}

// bind is the second act of the form's question. A failure keeps the form and
// says why; a stored binding closes it and says what was stored.
func (m *Model) bind(target, chord string) (tea.Model, tea.Cmd) {
	line, err := m.binder.BindHotkey(target, chord)
	if err != nil {
		m.err = err
		return m, nil
	}
	m.hotkeys = hotkeyForm{}
	m.declined = false
	m.err = nil
	m.notice = line
	return m, nil
}

// hotkeyFormBody is the bindings in theme's list, the selected one under its
// one selection bar, then the chord's field, every line inside the terminal.
func (m *Model) hotkeyFormBody() string {
	f := m.hotkeys
	lines := []string{m.parts.Heading(theme.Truncate("  desk keys · serve reads them at start", m.width))}
	if len(f.bindings) > 0 {
		items := make([]list.Item, len(f.bindings))
		for i, b := range f.bindings {
			chord := b.Chord
			switch {
			case chord == "":
				chord = "unbound"
			case b.Default:
				chord += " (default)"
			}
			items[i] = hotkeyItem("  " + theme.Pad(b.Target+" ", 10) + chord)
		}
		l := m.parts.List(items, m.width, len(items))
		l.SetShowPagination(false)
		l.Select(f.cursor)
		lines = append(lines, strings.Split(l.View(), "\n")...)
	}
	lines = append(lines, "",
		m.formLine("chord", m.fieldView(f.field, false, max(1, m.width-formLabel))),
		m.parts.Muted(theme.Truncate("  e.g. ctrl+opt+cmd+k · empty clears", m.width)))
	return strings.Join(padLines(lines, m.listHeight()), "\n") + "\n"
}

// hotkeyItem is one target's line as theme's list holds it.
type hotkeyItem string

func (h hotkeyItem) FilterValue() string { return string(h) }
