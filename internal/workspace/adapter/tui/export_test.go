package tui

// Options and geometry nothing but these tests reaches: no composition root
// wires a pull-request opener or a worktree creator today.

// WithOpener overrides how a pull request is opened.
func WithOpener(open func(url string) error) Option {
	return func(m *Model) { m.open = open }
}

// WithWorktreeCreator is what makes w more than a key that does nothing.
func WithWorktreeCreator(creator WorktreeCreator) Option {
	return func(m *Model) { m.creator = creator }
}

// tabLine is the row the frame draws the tab bar on.
func (m *Model) tabLine() int { return m.geometry().tabs }

// controlLine is the controls row, where a tab's buttons are drawn and
// clicked, or -1 where there is none.
func (m *Model) controlLine() int {
	box, ok := m.controlsBox()
	if !ok {
		return -1
	}
	return box.Min.Y
}

// summaryLine is the row the chips are drawn on: the controls row.
func (m *Model) summaryLine() int { return m.controlLine() }
