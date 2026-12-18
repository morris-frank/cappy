package tui

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

var variants = map[string]theme.Variant{"light": theme.Light, "dark": theme.Dark}

// TestTheBoardIsDrawnInWorkersSchemeInBothVariants pins the board's bytes at
// true colour, seeded by the binary its composition root names, so a screen
// drawn in another binary's colours — or one variant's in the other — shows in
// the diff.
func TestTheBoardIsDrawnInWorkersSchemeInBothVariants(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORTERM", "truecolor")
	for name, v := range variants {
		m := New(stubSource{}, onRepos, WithBoard(fixture()), WithClock(func() time.Time { return now }),
			WithSize(80, 24), WithGlyphs(theme.NerdFont()),
			WithTheme("cappy-worker", theme.Appearance{Variant: v, Source: theme.Pinned}))
		assertGolden(t, "board-cappy-worker-"+name+".golden", m.Render())
	}
}

// TestTheSeededBoardFitsAndReadsWithoutColourOrGlyphs: in either variant, at
// every width the theme measures, NO_COLOR and --no-glyphs still leave a board
// that fits and says what it is showing.
func TestTheSeededBoardFitsAndReadsWithoutColourOrGlyphs(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for name, v := range variants {
		for _, width := range []int{50, 60, 80} {
			m := New(stubSource{}, onRepos, WithBoard(fixture()), WithClock(func() time.Time { return now }),
				WithSize(width, 32), WithGlyphs(theme.PlainWords()),
				WithTheme("cappy-worker", theme.Appearance{Variant: v, Source: theme.Pinned}))
			var buf bytes.Buffer
			if _, err := io.WriteString(theme.NewWriter(&buf), m.Render()); err != nil {
				t.Fatal(err)
			}
			got := buf.String()
			if strings.Contains(got, "\x1b[") {
				t.Errorf("%s at %d: NO_COLOR still reached the board styled", name, width)
			}
			if !strings.Contains(got, "acme/atlas") {
				t.Errorf("%s at %d: the board no longer names its repositories:\n%s", name, width, got)
			}
			for _, line := range strings.Split(got, "\n") {
				if w := lipgloss.Width(line); w > width {
					t.Errorf("%s at %d columns a line is %d wide: %q", name, width, w, line)
				}
			}
		}
	}
}

// TestTheBoardDrawsWithNoFixedInkBoardStyle: the board draws from the seeded
// components alone, so nothing on it keeps Board's fixed inks while the frame
// around it follows the binary and the variant.
func TestTheBoardDrawsWithNoFixedInkBoardStyle(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"theme.DefaultBoard", "theme.Board"} {
			if strings.Contains(string(src), banned) {
				t.Errorf("%s still draws with %s", file, banned)
			}
		}
	}
}

// TestTheBoardsFooterScopeAndSelectionAreThemesComponents: the footer is
// theme's help and the selected row is the bar on the tint, never reverse
// video; a repository's name is theme's too (repo_name_test.go).
func TestTheBoardsFooterScopeAndSelectionAreThemesComponents(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORTERM", "truecolor")
	m := New(stubSource{}, onRepos, WithBoard(fixture()), WithClock(func() time.Time { return now }),
		WithSize(80, 24), WithGlyphs(theme.NerdFont()),
		WithTheme("cappy-worker", theme.Appearance{Variant: theme.Dark, Source: theme.Pinned}))
	raw := m.Render()
	if strings.Contains(raw, "\x1b[7m") {
		t.Error("the selection is drawn in reverse video")
	}
	if !strings.Contains(raw, theme.SelectionBar) {
		t.Error("the selected row is not marked by theme's bar")
	}
	if want := m.parts.Help(0).Styles.ShortKey.Render("/"); !strings.Contains(m.footer(), want) {
		t.Errorf("the footer's keys are not theme's help: want %q in %q", want, m.footer())
	}
}
