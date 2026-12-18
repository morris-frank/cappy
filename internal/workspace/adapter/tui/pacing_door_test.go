package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// stubDoor records which pacing write was made and answers the window after.
type stubDoor struct{ writes []string }

func (d *stubDoor) StartBoost(context.Context) (LoopPacing, error) {
	d.writes = append(d.writes, "start")
	return LoopPacing{Boosted: time.Hour, BoostAgents: 3}, nil
}

func (d *stubDoor) StopBoost(context.Context) (LoopPacing, error) {
	d.writes = append(d.writes, "stop")
	return LoopPacing{}, nil
}

func (d *stubDoor) LiftHold(context.Context) (LoopPacing, error) {
	d.writes = append(d.writes, "lift")
	return LoopPacing{}, nil
}

func (d *stubDoor) SetHold(_ context.Context, held time.Duration, reason string) (LoopPacing, error) {
	d.writes = append(d.writes, "hold "+held.String())
	return LoopPacing{Held: held, HoldReason: reason}, nil
}

func pacingBoard(t *testing.T, pacing LoopPacing) (*Model, *stubDoor) {
	t.Helper()
	door := &stubDoor{}
	m := tabbedBoard(120, 32)
	WithBurn(stubBurn{reading: BurnReading{Known: true, Ratio: 1, PacingKnown: true, Pacing: pacing}})(m)
	WithPacingDoor(door)(m)
	run(t, m, m.readBurn())
	return m, door
}

// Each of the three states offers its own change, by u and by a click on the
// header's button, on every tab, and only y writes it.
func TestThePacingButtonOffersEachStatesChangeAndYWritesIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		pacing      LoopPacing
		label, asks string
		write       string
		after       LoopPacing
	}{
		"open":    {LoopPacing{}, "clock", "start a boost?", "start", LoopPacing{Boosted: time.Hour, BoostAgents: 3}},
		"boosted": {LoopPacing{Boosted: time.Hour, BoostAgents: 3}, "boost", "stop the loop's boost?", "stop", LoopPacing{}},
		"held":    {LoopPacing{Held: time.Hour}, "hold", "lift the loop's hold?", "lift", LoopPacing{}},
	} {
		for _, tab := range []screen{screenCockpit, screenBoard, screenLog} {
			m, door := pacingBoard(t, tc.pacing)
			m.screen = tab
			clickOn(t, m, tc.label)
			if m.confirming.kind != changePacing {
				t.Fatalf("%s on %v: a click on %q did not ask", name, tab, tc.label)
			}
			m.confirming = question{}
			key(m, "u")
			if q, _ := m.confirming.ask(); q != tc.asks {
				t.Fatalf("%s on %v: u asks %q, want %q", name, tab, q, tc.asks)
			}
			if len(door.writes) != 0 {
				t.Fatalf("%s: asking wrote %v", name, door.writes)
			}
			key(m, "y")
			if strings.Join(door.writes, ",") != tc.write || m.burn.Pacing != tc.after {
				t.Errorf("%s on %v: y wrote %v leaving %+v, want %s leaving %+v", name, tab, door.writes, m.burn.Pacing, tc.write, tc.after)
			}
		}
	}
}

// A decline writes nothing, and says so.
func TestDecliningAPacingChangeWritesNothing(t *testing.T) {
	t.Parallel()
	m, door := pacingBoard(t, LoopPacing{Held: time.Hour})
	key(m, "u")
	key(m, "n")
	if len(door.writes) != 0 || m.burn.Pacing.Held != time.Hour {
		t.Errorf("a decline wrote %v", door.writes)
	}
	if !m.Declined() || !strings.Contains(m.notice, "untouched") {
		t.Errorf("a decline is not said: declined %v, notice %q", m.Declined(), m.notice)
	}
}

// A quota-floor hold is measured, not written: the button names it, never
// asks to lift it, and says why in words.
func TestAQuotaFloorHoldIsNeverOfferedForLifting(t *testing.T) {
	t.Parallel()
	m, door := pacingBoard(t, LoopPacing{})
	m.pacing, m.paced = Pacing{Floor: Floor{Read: true, Held: true, Share: 0.2, Left: 0.1}}, true
	if got := indicatorLine(t, m); !strings.Contains(got, "floor") {
		t.Fatalf("the floor hold is not drawn: %q", got)
	}
	clickOn(t, m, "floor")
	key(m, "u")
	if m.confirming.open() || len(door.writes) != 0 {
		t.Fatalf("a floor hold was offered: %v, wrote %v", m.confirming, door.writes)
	}
	if !strings.Contains(m.notice, "measured, not written") {
		t.Errorf("the refusal is not in words: %q", m.notice)
	}
}

// u is listed under ? and in no footer.
func TestThePacingKeyIsInTheHelpAndNoFooter(t *testing.T) {
	t.Parallel()
	m, _ := pacingBoard(t, LoopPacing{})
	for _, tab := range tabs {
		m.screen = tab.screen
		if !strings.Contains(m.help(), "u / click pace") {
			t.Errorf("the %s tab's help does not list u", tab.name)
		}
		if strings.Contains(m.footer(), "u ") {
			t.Errorf("the %s tab's footer names u: %q", tab.name, m.footer())
		}
	}
}

// On an open loop, u then a duration asks to hold instead of boost: digits
// are minutes, h and m spell the rest, backspace takes one back, and only y
// writes it.
func TestUThenADurationSetsAHoldOnY(t *testing.T) {
	t.Parallel()
	for typed, want := range map[string]string{"90": "1h30m0s", "2h": "2h0m0s", "1h30": "1h30m0s"} {
		m, door := pacingBoard(t, LoopPacing{})
		key(m, "u")
		for _, r := range typed {
			key(m, string(r))
		}
		if !m.confirming.open() || !strings.Contains(frame(m), "hold the loop for") {
			t.Fatalf("%q: the question is not a hold:\n%s", typed, frame(m))
		}
		if len(door.writes) != 0 {
			t.Fatalf("%q: typing wrote %v", typed, door.writes)
		}
		key(m, "y")
		if strings.Join(door.writes, ",") != "hold "+want || m.burn.Pacing.Held.String() != want {
			t.Errorf("%q: y wrote %v leaving %+v, want hold %s", typed, door.writes, m.burn.Pacing, want)
		}
	}
	m, door := pacingBoard(t, LoopPacing{})
	key(m, "u")
	key(m, "9")
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	key(m, "y")
	if strings.Join(door.writes, ",") != "start" {
		t.Errorf("a duration taken back is a boost again; wrote %v", door.writes)
	}
}
