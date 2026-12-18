package tui

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// TestUpdateRoutesEachMessageGroup drives update with one message from each
// group — terminal input, data refresh, tick — and one it does not know, and
// pins the state each leaves and whether it asks for more work.
func TestUpdateRoutesEachMessageGroup(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		msg     tea.Msg
		wantCmd bool
		check   func(*testing.T, *Model)
	}{
		{"window size", tea.WindowSizeMsg{Width: 80, Height: 24}, false, func(t *testing.T, m *Model) {
			if m.width != 80 || m.height != 24 {
				t.Errorf("size = %dx%d, want 80x24", m.width, m.height)
			}
		}},
		{"failed board read", boardMsg{err: errUnreadable}, false, func(t *testing.T, m *Model) {
			if m.loading || !errors.Is(m.err, errUnreadable) {
				t.Errorf("loading = %v, err = %v; want false, the read's error", m.loading, m.err)
			}
		}},
		{"worker", workerMsg{reading: WorkerReading{Active: "w1"}}, false, func(t *testing.T, m *Model) {
			if !m.workerRead || m.worker.Active != "w1" {
				t.Errorf("worker = %+v read %v, want w1 read", m.worker, m.workerRead)
			}
		}},
		{"loop", loopMsg{state: loopState{read: true, plan: "PLAN"}}, false, func(t *testing.T, m *Model) {
			if !m.loop.read || m.loop.plan != "PLAN" {
				t.Errorf("loop = %+v, want the read state", m.loop)
			}
		}},
		{"ticker tick", tickerTickMsg(now), false, func(t *testing.T, m *Model) {
			if m.tickerPending || m.tickerOffset != 1 {
				t.Errorf("ticker pending %v offset %d, want false 1", m.tickerPending, m.tickerOffset)
			}
		}},
		{"mark tick", markTickMsg(now), true, func(t *testing.T, m *Model) {
			if m.markPhase != 1 {
				t.Errorf("markPhase = %d, want 1", m.markPhase)
			}
		}},
		{"unknown", struct{}{}, false, func(*testing.T, *Model) {}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := newModel(t, 100, 32)
			m.tickerPending = true
			got, cmd := m.update(c.msg)
			if got != m {
				t.Errorf("update returned %v, want the model itself", got)
			}
			if (cmd != nil) != c.wantCmd {
				t.Errorf("command present = %v, want %v", cmd != nil, c.wantCmd)
			}
			c.check(t, m)
		})
	}
}
