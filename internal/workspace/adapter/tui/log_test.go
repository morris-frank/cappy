package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// fileLog is the port over a real file: the complete lines at or after offset.
type fileLog string

func (f fileLog) Tail(_ context.Context, offset int64) (LogChunk, error) {
	b, err := os.ReadFile(string(f))
	if err != nil {
		return LogChunk{}, err
	}
	end := int64(strings.LastIndexByte(string(b), '\n') + 1)
	if end <= offset {
		return LogChunk{Next: offset}, nil
	}
	return LogChunk{Lines: strings.Split(string(b[offset:end-1]), "\n"), Next: end}, nil
}

func logRecord(i int) string {
	return fmt.Sprintf(`{"time":"2026-09-26T14:03:%02dZ","level":"WARN","msg":"record %d","err":"poll %d failed"}`+"\n", i%60, i, i)
}

func writeLog(t *testing.T, path string, from, to int) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) //nolint:gosec // a test's temp file
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for i := from; i < to; i++ {
		if _, err := f.WriteString(logRecord(i)); err != nil {
			t.Fatal(err)
		}
	}
}

func logBoard(t *testing.T, path string, width, height int) *Model {
	t.Helper()
	m := New(stubSource{}, WithBoard(fixture()), WithSize(width, height), WithWatchLog(fileLog(path)))
	leaveTaskFind(m)
	m.Update(m.switchTo(screenLog)())
	return m
}

// frameTick is the frame's own tick, the only thing that moves a live tail. It
// waits for the read however long it takes, which run's window does not on a
// loaded machine under -race.
func frameTick(m *Model) {
	_, cmd := m.Update(frameTickMsg{})
	batch, _ := cmd().(tea.BatchMsg)
	answered := make(chan tea.Msg, len(batch))
	for _, c := range batch {
		go func() { answered <- c() }()
	}
	for range batch {
		if read, ok := (<-answered).(logMsg); ok {
			m.Update(read)
			return
		}
	}
}

// New records appear as they are written, with no key pressed, each drawn
// through theme's log treatment rather than as the JSON on disk.
func TestTheLogTabTailsTheFileLive(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "launch-watch.log")
	writeLog(t, path, 0, 3)
	m := logBoard(t, path, 100, 32)

	got := frame(m)
	if !strings.Contains(got, "14:03:02 WARN  record 2 err=poll 2 failed") {
		t.Fatalf("the log tab does not draw the records through theme's treatment:\n%s", got)
	}
	if strings.Contains(got, `"msg"`) {
		t.Errorf("the log tab draws the raw JSON:\n%s", got)
	}

	writeLog(t, path, 3, 5)
	frameTick(m)
	if got := frame(m); !strings.Contains(got, "record 4") {
		t.Fatalf("a record written mid-test did not appear without a key:\n%s", got)
	}
}

// The view follows the end until the operator scrolls up; there it stays put
// as records arrive, and scrolling back down to the end follows again. Following
// is the only mode, so no key turns it on and the footer names none.
func TestTheLogTabFollowsTheEndUntilScrolledUp(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "launch-watch.log")
	writeLog(t, path, 0, 100)
	m := logBoard(t, path, 100, 32)
	if got := frame(m); !strings.Contains(got, "record 99") || strings.Contains(got, "record 0 ") {
		t.Fatalf("the log tab did not open on the end:\n%s", got)
	}

	for range 10 {
		key(m, "up")
	}
	x, y := m.geometry().content.Min.X+1, m.geometry().content.Min.Y+1
	wheel(t, m, x, y, -1)
	scrolled := m.logScroll
	if strings.Contains(frame(m), "record 99") {
		t.Fatalf("scrolling up still shows the end:\n%s", frame(m))
	}

	writeLog(t, path, 100, 105)
	frameTick(m)
	if m.logScroll != scrolled || strings.Contains(frame(m), "record 104") {
		t.Errorf("a record arriving moved a view the operator scrolled up (%d → %d)", scrolled, m.logScroll)
	}

	key(m, "home")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	if m.logScroll != 0 {
		t.Errorf("end is still a key on the log tab: it moved the view to %d", m.logScroll)
	}
	if got := frame(m); strings.Contains(got, "follow") {
		t.Errorf("the footer still names a follow key:\n%s", got)
	}

	for range 200 {
		key(m, "down")
	}
	writeLog(t, path, 105, 107)
	frameTick(m)
	if got := frame(m); !strings.Contains(got, "record 106") {
		t.Errorf("scrolling to the end did not follow the log again:\n%s", got)
	}
}

// slowLog is a watch log whose read has not answered yet.
type slowLog struct {
	release chan struct{}
	inner   WatchLog
}

func (s slowLog) Tail(ctx context.Context, offset int64) (LogChunk, error) {
	<-s.release
	return s.inner.Tail(ctx, offset)
}

// The log is read off the event loop and arrives drawn, so while it loads every
// other key and tab still answers.
func TestTheLogTabAnswersKeysWhileTheLogLoads(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "launch-watch.log")
	writeLog(t, path, 0, 3)
	slow := slowLog{release: make(chan struct{}), inner: fileLog(path)}
	m := New(stubSource{}, WithBoard(fixture()), WithSize(100, 32), WithWatchLog(slow))
	leaveTaskFind(m)
	read := m.switchTo(screenLog)
	loaded := make(chan tea.Msg, 1)
	go func() { loaded <- read() }()

	// The read is held until release, so a key that waited on it never
	// returns: the test hangs to its deadline rather than failing on a clock.
	key(m, "?")
	m.Update(frameTickMsg{})
	if !m.helping {
		t.Error("? was not handled while the log loaded")
	}
	key(m, "esc")
	if got := frame(m); !strings.Contains(got, "reading the watch log") {
		t.Errorf("a log still loading is not said:\n%s", got)
	}

	close(slow.release)
	msg := <-loaded
	if lm, ok := msg.(logMsg); !ok || len(lm.chunk.Lines) != 3 || strings.HasPrefix(lm.chunk.Lines[2], "{") {
		t.Fatalf("the read did not deliver its lines already drawn: %#v", msg)
	}
	m.Update(msg)
	if got := frame(m); !strings.Contains(got, "record 2") {
		t.Errorf("the log did not appear once read:\n%s", got)
	}
}

// An absent or unreadable log is said with its reason, never drawn empty.
func TestTheLogTabSaysWhyThereIsNoLog(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	absent := logBoard(t, filepath.Join(dir, "launch-watch.log"), 100, 32)
	if got := frame(absent); !strings.Contains(got, "no watch log") || !strings.Contains(got, "no such file") {
		t.Errorf("an absent log is not said with its reason:\n%s", got)
	}

	unreadable := logBoard(t, dir, 100, 32)
	if got := frame(unreadable); !strings.Contains(got, "could not be read") {
		t.Errorf("an unreadable log is not said:\n%s", got)
	}

	empty := filepath.Join(dir, "empty.log")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := frame(logBoard(t, empty, 100, 32)); !strings.Contains(got, "nothing has been logged") {
		t.Errorf("an empty log is drawn empty:\n%s", got)
	}

	if got := frame(tabbedBoard(100, 32)); strings.Contains(got, "nothing is built") {
		t.Errorf("the log tab still says it is unbuilt:\n%s", got)
	}
}

// Every line fits at 50, 60 and 80 columns, and reads with colour stripped
// and no glyphs.
func TestTheLogTabFitsAndReadsPlainly(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	path := filepath.Join(t.TempDir(), "launch-watch.log")
	writeLog(t, path, 0, 50)
	for _, width := range []int{50, 60, 80} {
		m := New(stubSource{}, WithBoard(fixture()), WithSize(width, 24), WithGlyphs(theme.PlainWords()),
			WithWatchLog(fileLog(path)))
		leaveTaskFind(m)
		m.Update(m.switchTo(screenLog)())
		got := frame(m)
		if strings.Contains(got, "\x1b[") {
			t.Errorf("at %d columns the log tab carries colour under NO_COLOR", width)
		}
		if !strings.Contains(got, "WARN  record 49") {
			t.Errorf("at %d columns the last record does not read:\n%s", width, got)
		}
		for _, line := range strings.Split(got, "\n") {
			if w := lipgloss.Width(line); w > width {
				t.Errorf("at %d columns a line is %d wide: %q", width, w, line)
			}
		}
	}
}
