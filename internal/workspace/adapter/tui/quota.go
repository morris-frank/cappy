package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// The quota tab: what `cappy-worker account show` draws, on the board — the rotation as
// one block, each entry measured with its age or unmeasured with its reason,
// the orphaned stored slots and the burn.
//
// The port answers the command's own rendering rather than values this
// package draws again, so the tab and the verb cannot describe one reading
// two ways: which block carries a meter, and that an unread burn is said and
// never zero, stay decided once, at the composition root that renders both.
// The tab only places the lines, each cut to the terminal, and scrolls them,
// under the one thing it draws itself: the last seven days of the burn
// reading's week, the header's own port, as a plot only the tab knows the
// width of. Then the burn, as the headline, and the rotation's entries side by side as
// one account list, claude and codex alike save the harness mark beside each
// name. It moves the lines it was handed and rewords none, so an entry nothing
// measured keeps the dots it came with and never gains a meter here.

// Quota answers the quota board as `cappy-worker account show` draws it. Declared beside
// its consumer; the readings are the composition root's.
//
// It is read only while the tab or the cockpit, whose quota card draws its
// rotation, shows — on showing, on the slow tick and on r. No token reaches what the port answers or what the tab draws.
type Quota interface {
	QuotaBoard(ctx context.Context) (string, error)
}

// WithQuota wires the quota tab. A board built without one still has the tab,
// and it says nothing is wired rather than drawing an empty board.
func WithQuota(q Quota) Option {
	return func(m *Model) { m.quotaSource = q }
}

// quotaMsg carries one read of the board.
type quotaMsg struct {
	board string
	err   error
}

// refreshQuota reads the board off the renderer's goroutine. It is called
// only while the tab shows, because every read asks the usage endpoint.
func (m *Model) refreshQuota() tea.Cmd {
	source := m.quotaSource
	if source == nil {
		return nil
	}
	m.quotaReading = true
	return func() tea.Msg {
		board, err := source.QuotaBoard(context.Background())
		return quotaMsg{board: board, err: err}
	}
}

// applyQuota keeps the last board a failed read left standing, as the wave
// keeps the last launches, and says the failure.
func (m *Model) applyQuota(msg quotaMsg) {
	m.quotaRead, m.quotaReading = true, false
	m.quotaErr = msg.err
	if msg.err == nil {
		m.quotaLines = strings.Split(strings.TrimRight(msg.board, "\n"), "\n")
		m.quotaScroll = min(m.quotaScroll, m.quotaMaxScroll())
	}
}

func (m *Model) quotaMaxScroll() int {
	return max(0, len(m.quotaDrawn())-m.quotaBodyHeight())
}

// quotaBodyHeight is the log tab's body less the line a failed read spends.
func (m *Model) quotaBodyHeight() int {
	if m.quotaErr != nil {
		return max(1, m.logHeight()-1)
	}
	return m.logHeight()
}

// handleQuotaKey is the tab's keymap: scroll and refresh.
func (m *Model) handleQuotaKey(key string) (tea.Model, tea.Cmd) {
	page := max(1, m.quotaBodyHeight()-1)
	switch key {
	case "q":
		return m, tea.Quit
	case "?":
		m.helping = !m.helping
	case "esc":
		m.helping = false
	case "r":
		return m, m.refreshQuota()
	case "down":
		m.scrollQuota(1)
	case "up":
		m.scrollQuota(-1)
	case "ctrl+f", "pgdown":
		m.scrollQuota(page)
	case "ctrl+b", "pgup":
		m.scrollQuota(-page)
	case "g", "home":
		m.quotaScroll = 0
	case "end":
		m.quotaScroll = m.quotaMaxScroll()
	}
	return m, nil
}

// scrollQuota moves the board by delta lines, bounded at both ends.
func (m *Model) scrollQuota(delta int) {
	m.quotaScroll = max(0, min(m.quotaScroll+delta, m.quotaMaxScroll()))
}

// quotaBody draws the board in theme's viewport, its scrollbar saying how far
// down it is, under the failure a read left standing; or says why there is
// none.
func (m *Model) quotaBody() string {
	var lines []string
	switch {
	case m.quotaSource == nil:
		lines = []string{m.waveNote("no quota reading is wired for this board")}
	case m.quotaErr != nil:
		lines = append([]string{m.parts.Tone(theme.StatusNegative, theme.Truncate("  quota could not be read: "+m.quotaErr.Error(), m.width))},
			m.quotaView()...)
	case !m.quotaRead:
		lines = []string{m.waveNote("reading quota…")}
	default:
		lines = m.quotaView()
	}
	return strings.Join(padLines(lines, m.logHeight()), "\n") + "\n"
}

// quotaView is the board's lines in the viewport, at the body's height.
func (m *Model) quotaView() []string {
	vp := m.parts.Viewport(m.width, m.quotaBodyHeight())
	vp.SetContentLines(m.quotaDrawn())
	vp.SetYOffset(m.quotaScroll)
	return strings.Split(m.parts.ScrollView(vp), "\n")
}

// weekHeight is the rows the week's columns stand in.
const weekHeight = 8

// weekBuckets are the hours a column of the week may hold, each dividing the
// week and so its days: the fewest that fit the width win.
var weekBuckets = []int{1, 2, 3, 4, 6, 8, 12, 24}

// weekPlot is the last seven days of this machine's claude spend as the
// burn's reading carries it, one column per bucket across the full width,
// ruled at the median active rate; or, where no week was read, words and no
// meter, since an unread week drawn flat would read as an idle one.
func (m *Model) weekPlot() []string {
	heading := m.parts.Heading("last seven days")
	hourly := m.burn.Hourly
	if !m.burnRead || !m.burn.Known || len(hourly) == 0 {
		return []string{heading, m.parts.Tone(theme.StatusWarning,
			theme.Truncate("no week of transcripts read; how much this machine spent is unknown", m.width))}
	}
	hours := weekBuckets[len(weekBuckets)-1]
	for _, b := range weekBuckets {
		if len(hourly)%b == 0 && len(hourly)/b <= m.width {
			hours = b
			break
		}
	}
	columns := make([]float64, len(hourly)/hours)
	peak := 0.0
	for i, units := range hourly {
		columns[i/hours] += float64(units)
	}
	for _, v := range columns {
		peak = max(peak, v)
	}
	cw := max(1, m.width/len(columns))
	rate := float64(m.burn.MedianFiveHours) / 5 * float64(hours)
	caption := fmt.Sprintf("claude units per %dh, peak %s · ┈ the median active rate", hours, compactUnits(peak))
	lines := []string{heading, m.parts.Muted(theme.Truncate(caption, m.width))}
	lines = append(lines, m.parts.Histogram(columns, theme.Subject, rate, cw, weekHeight)...)
	return append(lines, m.parts.Muted(weekDays(m.burn.At, len(hourly), hours, cw, len(columns)*cw)))
}

// weekDays names each local day under the column its midnight falls in,
// skipping a name with no room beside the last.
func weekDays(at time.Time, total, hours, cw, width int) string {
	axis := []rune(strings.Repeat(" ", width))
	first := at.Truncate(time.Hour).Add(-time.Duration(total-1) * time.Hour)
	free := 0
	for i := 0; i < total; i++ {
		hour := first.Add(time.Duration(i) * time.Hour).Local()
		col := i / hours * cw
		if hour.Hour() != 0 || col < free || col+3 > width {
			continue
		}
		copy(axis[col:], []rune(hour.Format("Mon")))
		free = col + 4
	}
	return strings.TrimRight(string(axis), " ")
}

// compactUnits is a count of units in the fewest figures that still compare.
func compactUnits(n float64) string {
	switch {
	case n >= 1e6:
		return fmt.Sprintf("%.1fM", n/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1fk", n/1e3)
	}
	return fmt.Sprintf("%.0f", n)
}

// accountGap is the space between two accounts on one row.
const accountGap = 3

// quotaDrawn is the board as the tab lays it out at its width: the week's
// plot, then its blocks, split at blank lines, with the burn's moved first and the rotation's
// entries drawn as one account list.
func (m *Model) quotaDrawn() []string {
	var blocks [][]string
	for start, i := 0, 0; i <= len(m.quotaLines); i++ {
		if i == len(m.quotaLines) || strings.TrimSpace(m.quotaLines[i]) == "" {
			if i > start {
				blocks = append(blocks, m.quotaLines[start:i])
			}
			start = i + 1
		}
	}
	for i, block := range blocks {
		if quotaHeading(block) == "burn" {
			blocks = append(append([][]string{block}, blocks[:i]...), blocks[i+1:]...)
			break
		}
	}
	out := m.weekPlot()
	for _, block := range blocks {
		out = append(out, "")
		if quotaHeading(block) == "rotation" {
			block = append([]string{block[0]}, m.accountList(block[1:])...)
		}
		out = append(out, block...)
	}
	return out
}

func quotaHeading(block []string) string { return strings.TrimSpace(ansi.Strip(block[0])) }

// accountList lays the rotation's entries — a record line and the indented
// lines under it — side by side, as many to a row as the width holds, each
// marked by its harness. Whatever is not an entry (the orphaned slots, an
// empty rotation's words) follows unchanged.
func (m *Model) accountList(lines []string) []string {
	var cards [][]string
	var rest []string
	for i := 0; i < len(lines); i++ {
		if len(rest) > 0 || !isEntry(lines, i) {
			rest = append(rest, lines[i])
			continue
		}
		card := []string{m.glyphs.FileKind(harnessOf(lines[i+1])) + " " + strings.TrimRight(lines[i], " ")}
		for i+1 < len(lines) && isDetail(lines[i+1]) {
			i++
			card = append(card, lines[i])
		}
		cards = append(cards, card)
	}
	width := 0
	for _, card := range cards {
		for _, line := range card {
			width = max(width, lipgloss.Width(line))
		}
	}
	perRow := max(1, (m.width+accountGap)/(width+accountGap))
	var out []string
	for len(cards) > 0 {
		row := cards[:min(perRow, len(cards))]
		cards = cards[len(row):]
		height := 0
		for _, card := range row {
			height = max(height, len(card))
		}
		for l := range height {
			var line strings.Builder
			for c, card := range row {
				cell := ""
				if l < len(card) {
					cell = card[l]
				}
				line.WriteString(cell)
				if c < len(row)-1 {
					line.WriteString(strings.Repeat(" ", width+accountGap-lipgloss.Width(cell)))
				}
			}
			out = append(out, strings.TrimRight(line.String(), " "))
		}
	}
	return append(out, rest...)
}

// isEntry is whether lines[i] opens a rotation entry: an unindented line, not
// the orphaned slots' heading, with an indented line under it — every entry
// rotationLines words carries at least one.
func isEntry(lines []string, i int) bool {
	plain := ansi.Strip(lines[i])
	return !isDetail(lines[i]) && !strings.HasPrefix(plain, "orphaned") && i+1 < len(lines) && isDetail(lines[i+1])
}

func isDetail(line string) bool { return strings.HasPrefix(ansi.Strip(line), "  ") }

// harnessOf reads the harness from an entry's first indented line, which
// rotationLines starts with the agent's name for a codex home and with the
// account for a claude one.
func harnessOf(first string) string {
	first = strings.TrimSpace(ansi.Strip(first))
	if first == "codex" || strings.HasPrefix(first, "codex · ") {
		return "codex"
	}
	return "claude-code"
}
