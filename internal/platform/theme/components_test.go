package theme_test

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// sampleItem is a list row with nothing but a title.
type sampleItem string

func (s sampleItem) FilterValue() string { return string(s) }

var (
	variants    = []theme.Variant{theme.Dark, theme.Light}
	sampleRepos = []string{"morris-frank/cappy", "Acme/platform", "Acme/hub", "ada-example/vault", "ada-example/config"}
)

func variantName(v theme.Variant) string {
	if v == theme.Light {
		return "light"
	}
	return "dark"
}

// samples is every component the theme constructs, drawn once at width w: the
// showcase's lists, table, textarea and chrome sections, in its sample data.
func samples(c theme.Components, w int) [][2]string {
	var out [][2]string
	add := func(name, view string) { out = append(out, [2]string{name, view}) }

	items := make([]list.Item, len(sampleRepos))
	for i, r := range sampleRepos {
		items[i] = sampleItem(r)
	}
	l := c.List(items, w, 4)
	l.Select(1)
	add("list", l.View())

	tb := c.Table([]table.Column{{Title: "sample", Width: 10}, {Title: "site", Width: 12}, {Title: "reads", Width: 8}},
		[]table.Row{{"SX-0701-A", "Wageningen", "48 213"}, {"SX-0701-B", "Wageningen", "6 410"}, {"SX-0702-A", "Lelystad", "—"}}, w, 5)
	tb.SetCursor(1)
	add("table", tb.View())

	vp := c.Viewport(w, 4)
	vp.SetContent(strings.Join([]string{
		"you   Rerun the QC summary for trial-07.", "agent Reading samples/trial-07.csv…",
		"agent 42 rows, 2 below the read-depth", "      benchmark (SX-0701-B, SX-0705-A).",
		"you   Flag them in the report.", "agent Done: both marked indicative.",
		"agent The summary is in reports/.", "you   Thanks.",
	}, "\n"))
	vp.SetYOffset(2)
	add("viewport", c.ScrollView(vp))

	for _, s := range []theme.FieldState{theme.FieldNormal, theme.FieldFocus, theme.FieldError, theme.FieldDisabled} {
		in := c.TextInput(s, w)
		in.Placeholder = "find a repository"
		add("textinput/"+s.String()+"/placeholder", in.View())
		in.SetValue("mario")
		add("textinput/"+s.String(), in.View())

		ta := c.TextArea(s, w, 3)
		ta.Placeholder = "Add context for the analyst…"
		add("textarea/"+s.String()+"/placeholder", ta.View())
		ta.SetValue("Plot 4 waterlogged after 18 mm on the 12th.")
		add("textarea/"+s.String(), ta.View())
	}

	h := c.Help(w)
	add("help/short", h.ShortHelpView(theme.CommonKeys.ShortHelp()))
	add("help/full", h.FullHelpView(theme.CommonKeys.FullHelp()))

	p := c.Paginator(5, 23)
	p.Page = 1
	add("paginator", p.View())
	return out
}

// TestEveryComponentLineFitsTheTerminalItIsReadingOn is the 50/60/80 rule for
// each component drawn at the width it was given.
func TestEveryComponentLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	for _, w := range []int{50, 60, 80} {
		for _, v := range variants {
			c := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: v, Source: theme.Terminal}, colorprofile.TrueColor)
			for _, s := range samples(c, w) {
				for _, line := range strings.Split(s[1], "\n") {
					if got := lipgloss.Width(line); got > w {
						t.Errorf("%s/%s at %d: %d cells: %q", variantName(v), s[0], w, got, ansi.Strip(line))
					}
				}
			}
		}
	}
}

// TestNoColorAndAPipeGetNoANSIFromAnyComponent writes every component through
// NewWriter into a buffer, which is a pipe, with and without NO_COLOR.
func TestNoColorAndAPipeGetNoANSIFromAnyComponent(t *testing.T) {
	for _, noColor := range []string{"", "1"} {
		t.Setenv("NO_COLOR", noColor)
		for _, v := range variants {
			c := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: v, Source: theme.Terminal}, colorprofile.TrueColor)
			for _, s := range samples(c, 60) {
				var buf bytes.Buffer
				if _, err := theme.NewWriter(&buf).Write([]byte(s[1])); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(buf.String(), "\x1b") {
					t.Errorf("NO_COLOR=%q %s/%s reached a pipe styled: %q", noColor, variantName(v), s[0], buf.String())
				}
			}
		}
	}
}

// TestEveryListHasOneSelectionCursor: the list and the table mark their
// selected row the one way — a bar in the first cell and the row on a tint —
// and nothing else is drawn in that cell, so ▸, › and a bracket are gone and
// the selection still reads with every colour stripped.
func TestEveryListHasOneSelectionCursor(t *testing.T) {
	t.Parallel()
	c := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: theme.Dark, Source: theme.Terminal}, colorprofile.TrueColor)
	for _, s := range samples(c, 60) {
		if s[0] != "list" && s[0] != "table" {
			continue
		}
		var bars, rows int
		for _, line := range strings.Split(s[1], "\n") {
			plain := ansi.Strip(line)
			if strings.ContainsAny(plain, "▸›[") {
				t.Errorf("%s draws a retired cursor: %q", s[0], plain)
			}
			if strings.HasPrefix(plain, theme.SelectionBar) {
				bars++
				if !strings.Contains(line, "48;2;") {
					t.Errorf("%s: the selected row is not on a tint: %q", s[0], line)
				}
			}
			if strings.TrimSpace(plain) != "" {
				rows++
			}
		}
		if bars != 1 {
			t.Errorf("%s: %d rows carry the selection bar, want 1", s[0], bars)
		}
		if rows < 3 {
			t.Errorf("%s: drew %d rows, want the whole sample", s[0], rows)
		}
	}
}

// TestTheCommonKeysAreHelpsKeyMap: every binding is enabled and has a help
// line, so help draws each one rather than an empty key.
func TestTheCommonKeysAreHelpsKeyMap(t *testing.T) {
	t.Parallel()
	var all []key.Binding
	for _, col := range theme.CommonKeys.FullHelp() {
		all = append(all, col...)
	}
	if len(all) == 0 || len(theme.CommonKeys.ShortHelp()) == 0 {
		t.Fatal("the common key map offers no help")
	}
	for _, b := range all {
		if !b.Enabled() || b.Help().Key == "" || b.Help().Desc == "" || len(b.Keys()) == 0 {
			t.Errorf("binding %+v is not drawable", b.Help())
		}
	}
}

// A static table marks no row: its cursor's row is drawn exactly as the
// others are, with no selection bar, since the selection is another list's.
func TestAStaticTableMarksNoRow(t *testing.T) {
	t.Parallel()
	c := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{}, colorprofile.TrueColor)
	cols := []table.Column{{Title: "when", Width: 6}, {Title: "task", Width: 10}}
	tb := c.StaticTable(cols, []table.Row{{"6h", "write docs"}, {"30m", "fix flake"}}, 20, 4)
	lines := strings.Split(tb.View(), "\n")
	if len(lines) != 4 {
		t.Fatalf("the table is %d lines, want a header, its rule and two rows:\n%s", len(lines), tb.View())
	}
	if strings.Contains(tb.View(), theme.SelectionBar) {
		t.Errorf("a static table marks a row:\n%s", tb.View())
	}
	if lipgloss.Width(lines[2]) != lipgloss.Width(lines[3]) {
		t.Errorf("the cursor's row is drawn apart: %q vs %q", lines[2], lines[3])
	}
}

// TestShortHelpDropsWholePairsUntilTheLineFits: at every width the line fits,
// ends on a whole pair or " …", and never cuts a pair. Bubbles' own help adds
// every remaining pair once its ellipsis no longer fits, which is the width
// this walks through.
func TestShortHelpDropsWholePairsUntilTheLineFits(t *testing.T) {
	t.Parallel()
	keys := []key.Binding{
		key.NewBinding(key.WithKeys("a"), key.WithHelp("type", "narrow")),
		key.NewBinding(key.WithKeys("b"), key.WithHelp("↑↓", "move")),
		key.NewBinding(key.WithKeys("c"), key.WithHelp("enter", "print as markdown")),
		key.NewBinding(key.WithKeys("d"), key.WithHelp("^k", "print the store key")),
	}
	c := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: theme.Dark}, colorprofile.TrueColor)
	full := ansi.Strip(c.ShortHelp(0, keys))
	for w := 1; w <= theme.Cells(full)+2; w++ {
		got := ansi.Strip(c.ShortHelp(w, keys))
		if theme.Cells(got) > w {
			t.Errorf("at %d: %d cells: %q", w, theme.Cells(got), got)
		}
		if !strings.HasPrefix(full, strings.TrimSuffix(got, " …")) {
			t.Errorf("at %d: %q is not whole pairs of %q", w, got, full)
		}
	}
}

// TestSelectedStylesAreTheBarOnTheTint: a selection inside a line — a picked
// file among others — is the selected row's bar in the accent and its text in
// the ink, both on one tint, never reverse video.
func TestSelectedStylesAreTheBarOnTheTint(t *testing.T) {
	t.Parallel()
	for _, v := range []theme.Variant{theme.Light, theme.Dark} {
		c := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: v}, colorprofile.TrueColor)
		bar, text := c.SelectedStyles()
		if _, isNone := bar.GetBackground().(lipgloss.NoColor); isNone || bar.GetBackground() != text.GetBackground() {
			t.Errorf("%v: the bar and the text are not on one tint: %v, %v", v, bar.GetBackground(), text.GetBackground())
		}
		if bar.GetReverse() || text.GetReverse() {
			t.Errorf("%v: a selection is reverse video", v)
		}
		if got, want := lipgloss.NewStyle().Foreground(bar.GetForeground()).Render(theme.SelectionBar), c.Cursor(); got != want {
			t.Errorf("%v: the bar is not the cursor's accent: %q vs %q", v, got, want)
		}
	}
}

// TestARepositoryHeadingIsBrandedByItsScope pins the mapping the board draws
// from config.toml's [[scopes]]: each listed owner in its own ink, and one
// answer for everything else — an unlisted owner, an ink the scheme cannot
// draw, and the flat root that passes no owner at all — in both variants, each
// a bold heading. With no scopes listed, nobody is branded.
func TestARepositoryHeadingIsBrandedByItsScope(t *testing.T) {
	t.Parallel()
	scopes := []theme.Scope{{Owner: "acme", Ink: "accent"}, {Owner: "jdoe", Ink: "peer1"}, {Owner: "wayne", Ink: "peer9"}}
	for _, v := range []theme.Variant{theme.Light, theme.Dark} {
		bare := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: v}, colorprofile.TrueColor)
		c := bare.WithScopes(scopes)
		ink := func(owner string) string { return fmt.Sprint(c.ScopeStyle(owner).GetForeground()) }

		acme, mine, other := ink("acme"), ink("jdoe"), ink("globex")
		if acme == mine || acme == other || mine == other {
			t.Errorf("%v: the three scopes share an ink: acme=%s mine=%s other=%s", v, acme, mine, other)
		}
		if got := ink("ACME"); got != acme {
			t.Errorf("%v: a remote's capitalisation changed the scope: %s, want %s", v, got, acme)
		}
		for _, owner := range []string{"", "wayne"} {
			if got := ink(owner); got != other {
				t.Errorf("%v: %q was branded %s, want the unbranded %s", v, owner, got, other)
			}
		}
		if got := other; got != fmt.Sprint(c.MutedStyle().GetForeground()) {
			t.Errorf("%v: an unbranded scope is %s, not the muted ink", v, got)
		}
		if got := fmt.Sprint(bare.ScopeStyle("acme").GetForeground()); got != other {
			t.Errorf("%v: with no scopes listed, acme was branded %s", v, got)
		}
		for _, owner := range []string{"acme", "jdoe", ""} {
			if !c.ScopeStyle(owner).GetBold() {
				t.Errorf("%v: %q's heading is not bold", v, owner)
			}
		}
	}
}

// TestQuitsIsTheThreeControlKeysAndNeverEscape: ctrl+c, ctrl+q and ctrl+d
// quit every full screen, and esc, which only ever backs out of one thing,
// does not; nor does q, a letter a text field takes.
func TestQuitsIsTheThreeControlKeysAndNeverEscape(t *testing.T) {
	t.Parallel()
	for _, k := range []tea.KeyPressMsg{
		{Code: 'c', Mod: tea.ModCtrl}, {Code: 'q', Mod: tea.ModCtrl}, {Code: 'd', Mod: tea.ModCtrl},
	} {
		if !theme.Quits(k) {
			t.Errorf("%s does not quit", k)
		}
		if !key.Matches(k, theme.CommonKeys.Quit) {
			t.Errorf("the common quit binding misses %s", k)
		}
	}
	for _, k := range []tea.Msg{
		tea.KeyPressMsg{Code: tea.KeyEscape}, tea.KeyPressMsg{Code: 'q', Text: "q"}, tea.WindowSizeMsg{},
	} {
		if theme.Quits(k) {
			t.Errorf("%v quits", k)
		}
	}
}

// ScrollWindow is ScrollView drawn from the window alone: the same lines and
// the same bar at every offset, past either end included.
func TestScrollWindowDrawsWhatScrollViewDraws(t *testing.T) {
	t.Parallel()
	c := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: theme.Dark, Source: theme.Terminal}, colorprofile.TrueColor)
	var lines []string
	for i := range 23 {
		lines = append(lines, "line "+strconv.Itoa(i))
	}
	for _, n := range []int{0, 3, 23} {
		for offset := -1; offset <= n+1; offset++ {
			vp := c.Viewport(30, 6)
			vp.SetContentLines(lines[:n])
			vp.SetYOffset(offset)
			if got, want := c.ScrollWindow(lines[:n], 30, 6, offset), c.ScrollView(vp); got != want {
				t.Errorf("%d lines at %d:\n%s\nwant\n%s", n, offset, got, want)
			}
		}
	}
}
