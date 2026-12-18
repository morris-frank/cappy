package tui

import (
	"errors"
	"testing"
)

// TestFailedReadsKeepOrDropWhatTheySay pins the read handlers that had no
// direct test: a failed library read leaves the last list standing, a failed
// schedules read drops it, and a transcript read for an entry the cursor has
// left is not shown.
func TestFailedReadsKeepOrDropWhatTheySay(t *testing.T) {
	t.Parallel()

	t.Run("library", func(t *testing.T) {
		t.Parallel()
		m := newModel(t, 100, 32)
		m.update(libraryMsg{list: TaskList{Tasks: []LibraryTask{{}}}})
		m.update(libraryMsg{err: errUnreadable})
		if !errors.Is(m.libraryErr, errUnreadable) || !m.libraryRead || len(m.library.Tasks) != 1 {
			t.Errorf("library = %d tasks read %v err %v; want the last list and the error",
				len(m.library.Tasks), m.libraryRead, m.libraryErr)
		}
	})

	t.Run("schedules", func(t *testing.T) {
		t.Parallel()
		m := newModel(t, 100, 32)
		m.update(schedulesMsg{list: []TaskSchedule{{Task: "t1"}}})
		m.update(schedulesMsg{err: errUnreadable})
		if !errors.Is(m.schedulesErr, errUnreadable) || m.schedulesRead || len(m.schedules) != 0 {
			t.Errorf("schedules = %v read %v err %v; want none, unread, the error",
				m.schedules, m.schedulesRead, m.schedulesErr)
		}
	})

	t.Run("stale transcript", func(t *testing.T) {
		t.Parallel()
		m := newModel(t, 100, 32)
		m.update(transcriptMsg{forEntry: m.selectedKey() + "-moved", err: errUnreadable})
		if m.transcriptErr != nil || m.transcriptFor != "" {
			t.Errorf("transcript for %q err %v; want the stale read dropped", m.transcriptFor, m.transcriptErr)
		}
	})
}
