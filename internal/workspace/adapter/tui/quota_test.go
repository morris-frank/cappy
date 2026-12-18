package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// stubQuota answers what `cappy-worker account show` would draw, and counts how often it
// was asked.
type stubQuota struct {
	board string
	err   error
	reads int
}

func (s *stubQuota) QuotaBoard(context.Context) (string, error) {
	s.reads++
	return s.board, s.err
}

// quotaFixture is the board as `cappy-worker account show` hands it to the tab: a claude
// account measured, a codex home unmeasured, an orphaned slot, the burn and
// one endpoint window.
const quotaFixture = "rotation\n" +
	"team-a  ████░░░░░░  40% left of 5h\n" +
	"  ops@example.com · fetched 2m ago\n" +
	"  used 5h 60%, 7d 20%\n" +
	"  resets 5h in 1h30m, 7d in 3d\n" +
	".codex  ··········  unmeasured\n" +
	"  codex\n" +
	"  no rollouts read\n" +
	"orphaned stored tokens, read by nothing:\n" +
	"  old-slot\n\n" +
	"burn\n" +
	"no transcripts read; how fast this machine is spending is unknown\n\n" +
	"5h\n" +
	"claude/default  ██████░░░░   60%    $0.00 ←\n"

func quotaBoard(q Quota, width, height int) *Model {
	return New(stubSource{}, WithBoard(fixture()), WithSize(width, height), WithQuota(q))
}

func showQuota(t *testing.T, m *Model) {
	t.Helper()
	n := rune('1' + tabIndexOf("quota"))
	_, cmd := m.Update(tea.KeyPressMsg{Code: n, Text: string(n)})
	run(t, m, cmd)
}

// The tab draws the quota command's own board, block for block, each
// window's time to reset among it.
func TestTheQuotaTabDrawsWhatQuotaDraws(t *testing.T) {
	t.Parallel()
	m := quotaBoard(&stubQuota{board: quotaFixture}, 120, 40)
	showQuota(t, m)
	if m.tabName() != "quota" {
		t.Fatalf("6 reached %q, want quota", m.tabName())
	}
	got := frame(m)
	for _, want := range []string{"rotation", "40% left", "ops@example.com · fetched 2m ago", "resets 5h in 1h30m, 7d in 3d", "no rollouts read", "old-slot", "spending is unknown", "claude/default"} {
		if !strings.Contains(got, want) {
			t.Errorf("the quota tab does not draw %q:\n%s", want, got)
		}
	}
}

// Reading quota spends a request to every subscription's usage endpoint, so
// it is read when the tab is shown and on the slow tick only while it shows.
func TestTheQuotaTabIsReadOnlyWhileItShows(t *testing.T) {
	t.Parallel()
	q := &stubQuota{board: quotaFixture}
	m := quotaBoard(q, 100, 32)
	for _, name := range []string{"repos", "tasks", "sessions", "log"} {
		leaveTaskFind(m)
		_, cmd := m.Update(tea.KeyPressMsg{Code: rune('1' + tabIndexOf(name)), Text: string(rune('1' + tabIndexOf(name)))})
		run(t, m, cmd)
	}
	m.Update(fullTickMsg{})
	if q.reads != 0 {
		t.Fatalf("quota was read %d times with the tab never shown", q.reads)
	}

	showQuota(t, m)
	if q.reads != 1 {
		t.Fatalf("showing the tab read quota %d times, want once", q.reads)
	}
	_, cmd := m.Update(fullTickMsg{})
	if cmd == nil {
		t.Fatal("the slow tick while the tab shows read nothing")
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	run(t, m, cmd)
	if q.reads != 2 {
		t.Errorf("r read quota %d times in all, want a second read", q.reads)
	}
}

func tabIndexOf(name string) int {
	for i, tb := range tabs {
		if tb.name == name {
			return i
		}
	}
	panic("no tab named " + name)
}

// A read that failed is said, and never drawn as a board with nothing on it;
// nothing wired and nothing read yet are said too.
func TestAQuotaTabWithNothingToDrawSaysWhy(t *testing.T) {
	t.Parallel()
	failed := quotaBoard(&stubQuota{err: errors.New("config.toml would not parse")}, 100, 32)
	showQuota(t, failed)
	if got := frame(failed); !strings.Contains(got, "quota could not be read") {
		t.Errorf("a failed read is not said:\n%s", got)
	}

	unwired := New(stubSource{}, WithBoard(fixture()), WithSize(100, 32))
	showTab(unwired, "quota")
	if got := frame(unwired); !strings.Contains(got, "no quota reading is wired") {
		t.Errorf("an unwired tab is not said:\n%s", got)
	}

	unread := quotaBoard(&stubQuota{board: quotaFixture}, 100, 32)
	showTab(unread, "quota")
	if got := frame(unread); !strings.Contains(got, "reading quota") {
		t.Errorf("a tab not yet read is not said:\n%s", got)
	}
}

// A board longer than the tab scrolls, bounded at both ends.
func TestTheQuotaTabScrollsWithinItsBounds(t *testing.T) {
	t.Parallel()
	m := quotaBoard(&stubQuota{board: quotaFixture}, 100, 18)
	showQuota(t, m)
	if strings.Contains(frame(m), "claude/default") {
		t.Fatal("the fixture fits; the test needs a shorter terminal")
	}
	for range 40 {
		key(m, "down")
	}
	if got := frame(m); !strings.Contains(got, "claude/default") {
		t.Errorf("scrolling down never reached the endpoint board:\n%s", got)
	}
	for range 40 {
		key(m, "up")
	}
	if got := frame(m); !strings.Contains(got, "spending is unknown") {
		t.Errorf("scrolling up never reached the top:\n%s", got)
	}
}

// Every line of the tab fits at the widths cappy promises.
func TestEveryQuotaLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 60, 80} {
		m := quotaBoard(&stubQuota{board: quotaFixture}, width, 32)
		showQuota(t, m)
		for _, helping := range []bool{false, true} {
			m.helping = helping
			for _, line := range strings.Split(strings.TrimRight(frame(m), "\n"), "\n") {
				if got := lipgloss.Width(line); got > width {
					t.Errorf("at %d columns (help %v) a line is %d wide: %q", width, helping, got, line)
				}
			}
		}
	}
}

// A quota read spends a request per subscription, and the terminal's own bar
// is indeterminate while one is out; a failed read is the error state while
// the tab shows it, and a good read takes the bar back.
func TestAQuotaReadIsTheTerminalsProgressBar(t *testing.T) {
	t.Parallel()
	q := &stubQuota{err: errors.New("usage endpoint unreachable")}
	m := quotaBoard(q, 100, 32)
	_, cmd := m.Update(tea.KeyPressMsg{Code: rune('1' + tabIndexOf("quota")), Text: string(rune('1' + tabIndexOf("quota")))})
	if bar := m.View().ProgressBar; bar == nil || bar.State != tea.ProgressBarIndeterminate {
		t.Errorf("a read in flight has bar %+v, want indeterminate", bar)
	}
	run(t, m, cmd)
	if bar := m.View().ProgressBar; bar == nil || bar.State != tea.ProgressBarError {
		t.Errorf("a failed read has bar %+v, want the error state", bar)
	}
	q.err, q.board = nil, quotaFixture
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	run(t, m, cmd)
	if bar := m.View().ProgressBar; bar != nil {
		t.Errorf("a good read left a bar: %+v", bar)
	}
}

// The burn is the headline: drawn above the rotation it paces.
func TestTheQuotaTabLeadsWithTheBurn(t *testing.T) {
	t.Parallel()
	m := quotaBoard(&stubQuota{board: quotaFixture}, 120, 40)
	showQuota(t, m)
	got := frame(m)
	burn, rotation := strings.Index(got, "burn\n"), strings.Index(got, "rotation")
	if burn < 0 || rotation < 0 || burn > rotation {
		t.Errorf("the burn (at %d) is not drawn above the rotation (at %d):\n%s", burn, rotation, got)
	}
}

// Claude accounts and codex homes are one account list, side by side where
// the terminal has room, each told apart only by its harness's mark — and an
// entry nothing measured keeps the dots it was handed, never a meter.
func TestTheRotationIsOneHorizontalAccountList(t *testing.T) {
	t.Parallel()
	m := New(stubSource{}, WithBoard(fixture()), WithSize(120, 40), WithQuota(&stubQuota{board: quotaFixture}), WithGlyphs(theme.NerdFont()))
	showQuota(t, m)
	g := theme.NerdFont()
	claude, codex := g.FileKind("claude-code"), g.FileKind("codex")
	var row string
	for _, line := range strings.Split(frame(m), "\n") {
		if strings.Contains(line, "team-a") && strings.Contains(line, ".codex") {
			row = line
		}
	}
	if row == "" {
		t.Fatalf("the two accounts are not drawn side by side:\n%s", frame(m))
	}
	if !strings.Contains(row, claude+" team-a") || !strings.Contains(row, codex+" .codex") {
		t.Errorf("an account is not marked by its harness: %q", row)
	}
	unmeasured := row[strings.Index(row, ".codex"):]
	if !strings.Contains(unmeasured, "··········") || strings.Contains(unmeasured, "█") {
		t.Errorf("the unmeasured codex home is drawn with a meter: %q", unmeasured)
	}
}

// Where only one account fits, the list stacks rather than overflowing.
func TestANarrowQuotaTabStacksTheAccounts(t *testing.T) {
	t.Parallel()
	m := quotaBoard(&stubQuota{board: quotaFixture}, 50, 40)
	showQuota(t, m)
	for _, line := range strings.Split(frame(m), "\n") {
		if strings.Contains(line, "team-a") && strings.Contains(line, ".codex") {
			t.Errorf("two accounts share a line at 50 columns: %q", line)
		}
	}
	if got := frame(m); !strings.Contains(got, "team-a") || !strings.Contains(got, ".codex") {
		t.Errorf("an account is missing at 50 columns:\n%s", got)
	}
}

// fixtureWeek is a burn whose every hour of the week spent the same, so each
// of the plot's columns stands full to its foot.
func fixtureWeek() BurnReading {
	hourly := make([]int64, 168)
	for i := range hourly {
		hourly[i] = 1000
	}
	return BurnReading{Known: true, Ratio: 1, Hourly: hourly, At: time.Date(2026, 10, 10, 12, 30, 0, 0, time.UTC), MedianFiveHours: 5000}
}

// The week is one column per bucket, the fewest hours a column that let the
// week fit, and spans the width as far as whole columns go.
func TestTheWeekDrawsOneColumnPerBucketFittingTheWidth(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ width, columns int }{{200, 168}, {120, 84}, {60, 56}, {30, 28}} {
		m := quotaBoard(&stubQuota{board: quotaFixture}, tc.width, 40)
		m.burn, m.burnRead = fixtureWeek(), true
		plot := m.weekPlot()
		foot := ansi.Strip(plot[len(plot)-2])
		cw := tc.width / tc.columns
		if got := strings.Count(foot, "█"); got != tc.columns*cw {
			t.Errorf("at %d columns the week's foot is %d cells, want %d columns of %d", tc.width, got, tc.columns, cw)
		}
		for _, line := range plot {
			if lipgloss.Width(line) > tc.width {
				t.Errorf("at %d columns a line is %d cells: %q", tc.width, lipgloss.Width(line), ansi.Strip(line))
			}
		}
		if !strings.Contains(ansi.Strip(plot[len(plot)-1]), "Sat") {
			t.Errorf("at %d columns the axis names no day: %q", tc.width, ansi.Strip(plot[len(plot)-1]))
		}
	}
}

// An unread week is said, never drawn flat: no column, no rule, the words.
func TestAnUnreadWeekDrawsNoMeterAndSaysSo(t *testing.T) {
	t.Parallel()
	for _, reading := range []BurnReading{{}, {Known: true, Ratio: 1}} {
		m := quotaBoard(&stubQuota{board: quotaFixture}, 120, 40)
		m.burn, m.burnRead = reading, true
		got := ansi.Strip(strings.Join(m.weekPlot(), "\n"))
		if strings.ContainsAny(got, "▁▂▃▄▅▆▇█┈") || !strings.Contains(got, "spent is unknown") {
			t.Errorf("an unread week %+v drew:\n%s", reading, got)
		}
	}
}
