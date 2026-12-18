package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// stubBatch stands in for the worker's batch save: it records the lines and
// answers each one, the second failing in words.
type stubBatch struct {
	lines []string
	calls int
	err   error
}

func (s *stubBatch) SaveTasks(_ context.Context, lines []string) ([]TaskLine, error) {
	s.calls++
	s.lines = lines
	if s.err != nil {
		return nil, s.err
	}
	return []TaskLine{
		{Line: lines[0], Title: "Fix the runlog flake"},
		{Line: lines[1], Err: "the library refused it"},
	}, nil
}

func scratchable(saver TaskBatchSaver) *Model {
	m := New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
		WithTaskBatchSaver(saver),
	)
	showTab(m, "tasks")
	leaveTaskFind(m)
	return m
}

var ctrlS = tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}

// m opens the pad; enter breaks a line rather than submitting, and the set
// is one call with every non-empty line, whose outcome the tab then shows
// line by line, a failure in its words.
func TestTheScratchPadSavesEveryLineInOneCall(t *testing.T) {
	saver := &stubBatch{}
	m := scratchable(saver)

	key(m, "m")
	if !m.form.open || !m.form.batch {
		t.Fatal("m did not open the scratch pad")
	}
	typeText(m, "the runlog test flakes")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	typeText(m, "cap the nightly audit")
	if saver.calls != 0 {
		t.Fatal("enter saved; it should break a line")
	}

	_, cmd := m.Update(ctrlS)
	if cmd == nil {
		t.Fatal("ctrl+s started nothing")
	}
	m.Update(cmd())

	if saver.calls != 1 || strings.Join(saver.lines, "|") != "the runlog test flakes|cap the nightly audit" {
		t.Errorf("saved %d time(s) with %q, want once with every non-empty line", saver.calls, saver.lines)
	}
	got := frame(m)
	for _, want := range []string{"Fix the runlog flake", "cap the nightly audit: the library refused it"} {
		if !strings.Contains(got, want) {
			t.Errorf("the pad does not show %q:\n%s", want, got)
		}
	}
	key(m, "x")
	if m.form.open {
		t.Error("a key on the outcome did not close the pad")
	}
}

// Esc throws the pad away and saves nothing; a refused set keeps the words.
func TestEscDiscardsTheScratchPadAndARefusalKeepsIt(t *testing.T) {
	saver := &stubBatch{}
	m := scratchable(saver)
	key(m, "m")
	typeText(m, "one")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.form.open || saver.calls != 0 {
		t.Errorf("esc left the pad open %v after %d save(s)", m.form.open, saver.calls)
	}

	saver.err = errors.New("the worker is not answering")
	key(m, "m")
	typeText(m, "one")
	_, cmd := m.Update(ctrlS)
	m.Update(cmd())
	if !m.form.open || m.form.field.Value() != "one" || m.err == nil {
		t.Errorf("a refused set: open %v, words %q, err %v; want the pad kept and the reason said", m.form.open, m.form.field.Value(), m.err)
	}
}
