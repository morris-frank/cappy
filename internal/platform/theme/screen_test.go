package theme_test

import (
	"bytes"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

var screenSizes = [][2]int{{50, 24}, {60, 30}, {80, 24}, {80, 40}}

// sampleScreen is every slot filled, the badges and stats long enough that a
// narrow terminal must collapse them.
func sampleScreen(t *testing.T) theme.Screen {
	t.Helper()
	mark, err := theme.NewMarkLoop([]theme.MarkFrame{
		{Lines: []string{"  ╭─────╮ ✦", " ╭╯ ⌇ ● ╰╮", " ╰╮  ‿  ╭╯", "  ╰─┬─┬─╯"}},
		{Lines: []string{"  ╭─────╮  ", " ╭╯ ⌇ ˘ ╰╮", " ╰╮  ‿  ╭╯", "  ╰─┬─╷─╯"}},
	}, nil, lipgloss.Color("#00AA8E"))
	if err != nil {
		t.Fatal(err)
	}
	return theme.Screen{
		Mark: mark, Binary: "cappy-worker", Title: "cappy-worker", Version: "v1.4.0",
		Stats:     "3 agents  pacing steady · 2 waiting on you",
		Status:    []string{"git ok", "burn 1.4×", "github failed"},
		Tabs:      []string{"1 cockpit", "2 repos", "3 tasks", "4 sessions", "5 pads"},
		Active:    1,
		Controls:  "  n new task  ",
		Content:   "morris-frank/cappy  feat/theme  2m\nAcme/hub    main        1h",
		Quickview: "branch feat/theme\nstatus clean",
		Shortcuts: "j/k move · ⏎ open · ? help · q quit",
	}
}

func renderScreen(t *testing.T, s theme.Screen, w, h int) theme.Frame {
	t.Helper()
	c := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: theme.Dark, Source: theme.Terminal}, colorprofile.TrueColor)
	return s.Render(c, w, h)
}

func TestEveryScreenLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	for _, w := range []int{50, 60, 80} {
		for _, h := range []int{16, 24, 40} {
			f := renderScreen(t, sampleScreen(t), w, h)
			for _, line := range strings.Split(f.View, "\n") {
				if got := lipgloss.Width(line); got > w {
					t.Errorf("%dx%d: %d cells: %q", w, h, got, ansi.Strip(line))
				}
			}
		}
	}
}

// find is the first cell drawing needle, as (x, y).
func find(t *testing.T, view, needle string) (int, int) {
	t.Helper()
	for y, line := range strings.Split(ansi.Strip(view), "\n") {
		if i := strings.Index(line, needle); i >= 0 {
			return ansi.StringWidth(line[:i]), y
		}
	}
	t.Fatalf("%q is not on the screen:\n%s", needle, ansi.Strip(view))
	return 0, 0
}

func TestAClickLandsOnEveryRegionAndTab(t *testing.T) {
	t.Parallel()
	for _, size := range screenSizes {
		w, h := size[0], size[1]
		s := sampleScreen(t)
		f := renderScreen(t, s, w, h)
		at := func(needle string) theme.Hit {
			x, y := find(t, f.View, needle)
			return f.Hit(x, y)
		}
		want := map[string]theme.Region{
			"╭╯ ⌇":               theme.RegionAvatar,
			"cappy-worker":       theme.RegionTitle,
			"morris-frank/cappy": theme.RegionContent,
			"j/k move":           theme.RegionShortcuts,
			"n new task":         theme.RegionControls,
		}
		for needle, region := range want {
			if got := at(needle); got.Region != region {
				t.Errorf("%dx%d: %q hit %+v, want %s", w, h, needle, got, region)
			}
		}
		for i, tab := range s.Tabs {
			if got := at(tab); got != (theme.Hit{Region: theme.RegionTabs, Index: i}) {
				t.Errorf("%dx%d: tab %q hit %+v", w, h, tab, got)
			}
		}
		if got := at("github failed"); got != (theme.Hit{Region: theme.RegionStatus, Index: 2}) {
			t.Errorf("%dx%d: the last badge hit %+v", w, h, got)
		}
		if w >= 60 {
			if got := at("branch feat"); got.Region != theme.RegionQuickview {
				t.Errorf("%dx%d: the quickview hit %+v", w, h, got)
			}
		}
		if w >= 80 {
			if got := at("3 agents"); got.Region != theme.RegionStats {
				t.Errorf("%dx%d: the stats hit %+v", w, h, got)
			}
		}
		if x, y := find(t, f.View, "━"); f.Hit(x, y) != (theme.Hit{Region: theme.RegionTabs, Index: s.Active}) {
			t.Errorf("%dx%d: the active tab's rule hit %+v", w, h, f.Hit(x, y))
		}
		if _, y := find(t, f.View, strings.Repeat("─", w)); f.Hit(0, y).Region != "" {
			t.Errorf("%dx%d: a rule is no region, hit %+v", w, h, f.Hit(0, y))
		}
	}
}

// TestTheControlsAreTheRowUnderTheTabBarAndTheStatsAReading: a button handed
// to the stats slot is drawn as faint text, with no ground of its own, and the
// controls row takes the space row under the tab bar, so it moves nothing.
func TestTheControlsAreTheRowUnderTheTabBarAndTheStatsAReading(t *testing.T) {
	t.Parallel()
	c := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: theme.Dark, Source: theme.Terminal}, colorprofile.TrueColor)
	s := sampleScreen(t)
	s.Stats = c.Button(theme.Button{Label: "o get overview"}).View
	f := s.Render(c, 80, 40)
	_, rule := find(t, f.View, "━")
	if _, y := find(t, f.View, "n new task"); y != rule+1 {
		t.Errorf("the controls are on row %d, want %d under the tab bar", y, rule+1)
	}
	stats, _ := f.Bounds(theme.RegionStats)
	if line := strings.Split(f.View, "\n")[stats.Min.Y]; strings.Contains(line, "48;") {
		t.Errorf("the stats line draws a ground: %q", line)
	}
	bare := sampleScreen(t)
	bare.Controls = ""
	got, _ := f.Bounds(theme.RegionContent)
	want, _ := renderScreen(t, bare, 80, 40).Bounds(theme.RegionContent)
	if got != want {
		t.Errorf("the controls row moved the content from %v to %v", want, got)
	}
}

// TestASmallTerminalCollapsesTheQuickviewThenTheStatsThenTheBadges: as the
// terminal narrows, what goes is always a later step than what is kept, and
// the tab bar and the shortcuts are never what goes.
func TestASmallTerminalCollapsesTheQuickviewThenTheStatsThenTheBadges(t *testing.T) {
	t.Parallel()
	step := func(w int) int {
		plain := ansi.Strip(renderScreen(t, sampleScreen(t), w, 30).View)
		for _, keep := range []string{"cockpit", "j/k move"} {
			if !strings.Contains(plain, keep) {
				t.Errorf("at %d the %q went", w, keep)
			}
		}
		switch {
		case strings.Contains(plain, "branch feat"):
			return 0
		case strings.Contains(plain, "3 agents"):
			return 1
		}
		cut := 2
		for _, b := range []string{"github failed", "burn 1.4×", "git ok"} {
			if !strings.Contains(plain, b) {
				cut++
			}
		}
		return cut
	}
	last := 0
	seen := map[int]bool{}
	for w := 100; w >= 30; w-- {
		got := step(w)
		if got < last {
			t.Errorf("at %d collapse step %d came back after %d", w, got, last)
		}
		last, seen[got] = got, true
	}
	for _, i := range []int{0, 2, 3, 4, 5} {
		if !seen[i] {
			t.Errorf("collapse step %d was never drawn", i)
		}
	}

	short := ansi.Strip(renderScreen(t, sampleScreen(t), 80, 16).View)
	if strings.Contains(short, "branch feat") || !strings.Contains(short, "3 agents") {
		t.Errorf("a short terminal should drop the quickview and keep the stats:\n%s", short)
	}
}

func TestTheAvatarIsTheMarksFrameForThePhase(t *testing.T) {
	t.Parallel()
	s := sampleScreen(t)
	s.Phase = 1
	if plain := ansi.Strip(renderScreen(t, s, 80, 24).View); !strings.Contains(plain, "⌇ ˘") {
		t.Errorf("phase 1 should draw the blink:\n%s", plain)
	}
}

func TestNoColorAndAPipeGetNoANSIFromTheScreen(t *testing.T) {
	for _, noColor := range []string{"", "1"} {
		t.Setenv("NO_COLOR", noColor)
		var buf bytes.Buffer
		if _, err := theme.NewWriter(&buf).Write([]byte(renderScreen(t, sampleScreen(t), 60, 24).View)); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(buf.String(), "\x1b") {
			t.Errorf("NO_COLOR=%q reached a pipe styled: %q", noColor, buf.String())
		}
		x, y := find(t, buf.String(), "━")
		if tx, ty := find(t, buf.String(), "2 repos"); x != tx-1 || y != ty+1 {
			t.Errorf("NO_COLOR=%q: the active tab should still carry the heavy rule: %q", noColor, buf.String())
		}
	}
}

// A caller sizes what it hands a slot by where the frame drew that slot, so
// Bounds answers each region's cells, and a region the frame dropped answers
// false.
func TestBoundsIsWhereTheFrameDrewEachRegion(t *testing.T) {
	t.Parallel()
	s := sampleScreen(t)
	f := renderScreen(t, s, 80, 40)
	lines := strings.Split(ansi.Strip(f.View), "\n")
	content, ok := f.Bounds(theme.RegionContent)
	if !ok || !strings.HasPrefix(lines[content.Min.Y], "morris-frank/cappy") {
		t.Fatalf("content bounds %v (%v) do not start at its first row", content, ok)
	}
	if content.Dx() != 80 {
		t.Errorf("content is %d wide, want the terminal's 80", content.Dx())
	}
	quick, ok := f.Bounds(theme.RegionQuickview)
	if !ok || quick.Dy() != 2 || !strings.HasPrefix(lines[quick.Min.Y], "branch feat/theme") {
		t.Errorf("quickview bounds %v (%v), want its two rows", quick, ok)
	}
	if _, ok := renderScreen(t, s, 50, 40).Bounds(theme.RegionQuickview); ok {
		t.Error("a collapsed quickview still answered bounds")
	}
}

// A header with no badges has the whole width beside the avatar for its
// stats: a stats line that fills it is not dropped for a gap nothing uses.
func TestStatsFillingTheHeaderWithNoBadgesAreKept(t *testing.T) {
	t.Parallel()
	s := sampleScreen(t)
	s.Status = nil
	probe := renderScreen(t, s, 80, 40)
	stats, ok := probe.Bounds(theme.RegionStats)
	if !ok {
		t.Fatal("no stats slot to measure")
	}
	s.Stats = strings.Repeat("s", stats.Dx())
	if _, ok := renderScreen(t, s, 80, 40).Bounds(theme.RegionStats); !ok {
		t.Errorf("stats %d wide, the slot's own width, were dropped", stats.Dx())
	}
}

// TestIndicatorsAndTheSpinnerMakeTheHeaderTwoLines: the title row carries the
// spinner alone at its right; the badges, then the indicators, then the title
// badge share the line under it, right-aligned and each still a click of its
// own; a badge is a warning, so a narrow terminal cuts the indicators, then
// the title badge, before it cuts one.
func TestIndicatorsAndTheSpinnerMakeTheHeaderTwoLines(t *testing.T) {
	t.Parallel()
	for _, size := range screenSizes {
		w, h := size[0], size[1]
		s := sampleScreen(t)
		s.Stats = ""
		s.TitleBadge, s.Spinner, s.Indicators = "mini", "ψ", "live · 3 to do"
		f := renderScreen(t, s, w, h)
		lines := strings.Split(ansi.Strip(f.View), "\n")
		for _, line := range strings.Split(f.View, "\n") {
			if got := lipgloss.Width(line); got > w {
				t.Errorf("%dx%d: %d cells: %q", w, h, got, ansi.Strip(line))
			}
		}
		_, top := find(t, f.View, "v1.4.0")
		tag, tagged := f.Bounds(theme.RegionTitleBadge)
		if w >= 80 && (!tagged || tag.Min.Y != top+1 || tag.Max.X != w || f.Hit(tag.Min.X, tag.Min.Y).Region != theme.RegionTitleBadge) {
			t.Errorf("%dx%d: the title badge is at %v (%v); want the lower line's right edge", w, h, tag, tagged)
		}
		if got := strings.TrimRight(lines[top], " "); !strings.HasSuffix(got, "ψ") || lipgloss.Width(got) != w {
			t.Errorf("%dx%d: the title row %q does not end on the spinner", w, h, got)
		}
		ind, ok := f.Bounds(theme.RegionIndicators)
		x, low := ind.Min.X, top+1
		if !ok {
			x = tag.Min.X
			if !tagged {
				x = w
			}
		}
		if right := tag.Min.X - 2; ok && tagged && (ind.Min.Y != low || ind.Max.X != right) {
			t.Errorf("%dx%d: the indicators are at %v, want row %d ending at %d", w, h, ind, low, right)
		}
		if got := strings.TrimRight(lines[low], " "); w >= 80 && !strings.HasSuffix(got, "live · 3 to do  mini") {
			t.Errorf("%dx%d: the lower line %q does not end on the indicators", w, h, got)
		}
		kept := 0
		for i, b := range s.Status {
			if !strings.Contains(lines[low], b) {
				continue
			}
			kept++
			bx, by := find(t, f.View, b)
			if by != low || bx >= x {
				t.Errorf("%dx%d: badge %q is at (%d, %d), want left of the indicators on row %d", w, h, b, bx, by, low)
			}
			if got := f.Hit(bx, by); got != (theme.Hit{Region: theme.RegionStatus, Index: i}) {
				t.Errorf("%dx%d: badge %q hit %+v", w, h, b, got)
			}
		}
		if kept != len(s.Status) {
			t.Errorf("%dx%d: kept %d of %d badges", w, h, kept, len(s.Status))
		}
	}
}
