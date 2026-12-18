package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// stubWorkers is two workers, local active, recording each switch.
type stubWorkers struct {
	reading  WorkerReading
	switched []string
}

func (s *stubWorkers) Workers(context.Context) (WorkerReading, error) { return s.reading, nil }

func (s *stubWorkers) SwitchTo(_ context.Context, name string) (WorkerReading, error) {
	s.switched = append(s.switched, name)
	s.reading.Active, s.reading.Next = name, s.reading.Active
	return s.reading, nil
}

func workerBoard(t *testing.T, r WorkerReading) (*Model, *stubWorkers) {
	t.Helper()
	ws := &stubWorkers{reading: r}
	m := tabbedBoard(120, 32)
	WithWorkerSwitch(ws)(m)
	run(t, m, m.readWorker())
	return m, ws
}

// workerLine is the worker tag as the frame drew it, right-aligned on the
// title's lower line, its last cell the row's, the indicators left of it.
func workerLine(t *testing.T, m *Model) string {
	t.Helper()
	f := m.screenFrame()
	box, ok := f.Bounds(theme.RegionTitleBadge)
	title, _ := f.Bounds(theme.RegionTitle)
	ind, _ := f.Bounds(theme.RegionIndicators)
	if !ok || box.Min.Y != title.Min.Y+1 || box.Max.X != m.width || ind.Max.X+2 != box.Min.X {
		t.Fatalf("on %s the worker is not right-aligned after the indicators (%v, %v, %v):\n%s", m.tabName(), box, title, ind, frame(m))
	}
	line := strings.Split(frame(m), "\n")[box.Min.Y]
	return strings.TrimSpace(ansi.Cut(line, box.Min.X, box.Max.X))
}

// The button is drawn on every tab at the lower line's right edge, a click on it asks naming the worker,
// and only y switches. W asks too, wherever no field holds the keys.
func TestTheWorkerButtonIsOnEveryTabAndOnlyYSwitches(t *testing.T) {
	t.Parallel()
	for _, tab := range tabs {
		m, ws := workerBoard(t, WorkerReading{Active: "local", Next: "hosted", Reach: ReachAnswering, Chat: ChatReading{Known: true, Polling: true}})
		m.screen = tab.screen
		WithVersion("v1.2.3")(m)
		if line := workerLine(t, m); !strings.Contains(line, "local") {
			t.Fatalf("the %s tab draws no worker button: %q", tab.name, line)
		}
		clickOn(t, m, "local")
		if m.confirming.kind != switchWorker {
			t.Fatalf("on %s a click on the button did not ask", tab.name)
		}
		if q, a := m.confirming.ask(); q != "send to hosted?" || !strings.Contains(a, "no worker stops") {
			t.Fatalf("on %s the click asks %q / %q", tab.name, q, a)
		}
		if tab.screen == screenCockpit || tab.screen == screenLog {
			m.confirming = question{}
			key(m, "W")
			if m.confirming.kind != switchWorker {
				t.Fatalf("on %s W did not ask", tab.name)
			}
		}
		if len(ws.switched) != 0 {
			t.Fatalf("asking switched %v", ws.switched)
		}
		key(m, "y")
		if strings.Join(ws.switched, ",") != "hosted" || m.worker.Active != "hosted" {
			t.Errorf("on %s y switched %v, leaving %q", tab.name, ws.switched, m.worker.Active)
		}
	}
}

// A decline switches nothing and says where the desk still sends.
func TestDecliningASwitchSwitchesNothing(t *testing.T) {
	t.Parallel()
	m, ws := workerBoard(t, WorkerReading{Active: "local", Next: "hosted"})
	key(m, "W")
	key(m, "n")
	if len(ws.switched) != 0 || !strings.Contains(m.notice, "still sends to local") {
		t.Errorf("a decline: switched %v, notice %q", ws.switched, m.notice)
	}
}

// A pin and a single worker are said in words and never asked.
func TestAPinnedOrLoneWorkerIsSaidNotAsked(t *testing.T) {
	t.Parallel()
	for want, r := range map[string]WorkerReading{
		"CAPPY_WORKER_URL": {Active: "worker.example.com", Pinned: true},
		"no other worker":  {Active: "local"},
	} {
		m, _ := workerBoard(t, r)
		key(m, "W")
		if m.confirming.open() || !strings.Contains(m.notice, want) {
			t.Errorf("%s: asked %v, notice %q", want, m.confirming, m.notice)
		}
	}
}

// A worker not answering is said in words; one running without chat is
// badged; and neither reading is drawn as fine before it arrives.
func TestASilentWorkerAndChatOffAreSaid(t *testing.T) {
	t.Parallel()
	m, _ := workerBoard(t, WorkerReading{Active: "hosted", Next: "local", Reach: ReachSilent, Chat: ChatReading{Known: true, Why: "another worker holds the bot"}})
	line := workerLine(t, m)
	if !strings.Contains(line, "hosted not answering") || !strings.Contains(line, "chat off") {
		t.Errorf("the header says %q", line)
	}
	unread := tabbedBoard(120, 32)
	WithWorkerSwitch(&stubWorkers{})(unread)
	if line := workerLine(t, unread); !strings.Contains(line, "worker ?") {
		t.Errorf("an unread worker is drawn %q, want unknown", line)
	}
}

// W is listed under ? once a switch is wired.
func TestTheWorkerKeyIsInTheHelp(t *testing.T) {
	t.Parallel()
	m, _ := workerBoard(t, WorkerReading{Active: "local", Next: "hosted"})
	if !strings.Contains(m.help(), "W / click worker") {
		t.Error("the help does not list W")
	}
}

// Under a mark as tall as cappy's, at every width, the spinner keeps the
// title row to itself and the tag is the row under it, spinning or not.
func TestTheWorkerTagIsTheRowUnderTheSpinner(t *testing.T) {
	t.Parallel()
	for _, w := range []int{50, 80, 120, 200} {
		for _, loading := range []bool{false, true} {
			m, _ := workerBoard(t, WorkerReading{Active: "local", Next: "hosted", Reach: ReachAnswering, Chat: ChatReading{Known: true}})
			WithSize(w, 32)(m)
			WithMark(testMark(t))(m)
			m.loading = loading
			f := m.screenFrame()
			title, _ := f.Bounds(theme.RegionTitle)
			rows := strings.Split(frame(m), "\n")
			if tag, ok := f.Bounds(theme.RegionTitleBadge); !ok || tag.Min.Y != title.Min.Y+1 ||
				strings.Contains(rows[title.Min.Y], "local") || !strings.HasSuffix(ansi.Strip(rows[title.Min.Y]), ansi.Strip(m.spinner())) {
				t.Fatalf("at %d the tag is not under the spinner:\n%s", w, strings.Join(rows[:4], "\n"))
			}
		}
	}
}
