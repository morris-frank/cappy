package banner_test

import (
	"bytes"
	"image/color"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/morris-frank/cappy/internal/platform/banner"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// plain renders block through the theme writer, which strips styling for a
// destination that is not a terminal. That is the same path a piped `cappy-worker`
// takes, so what these tests measure is what a pipe actually receives.
func plain(t *testing.T, block string) []string {
	t.Helper()

	var buf bytes.Buffer
	if _, err := theme.NewWriter(&buf).Write([]byte(block)); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := buf.String(); strings.Contains(got, "\x1b[") {
		t.Fatalf("expected ANSI to be stripped, got %q", got)
	}
	return strings.Split(buf.String(), "\n")
}

// column is where sub starts in line, counted in terminal cells rather than
// bytes: a half block is three bytes wide and a blank cell is one, so a byte
// offset says nothing about where the text lands on screen.
func column(line, sub string) int {
	i := strings.Index(line, sub)
	if i < 0 {
		return -1
	}
	return len([]rune(line[:i]))
}

func TestBlockSetsTitleAndTaglineInOneColumnBesideTheMark(t *testing.T) {
	lines := plain(t, banner.Block(theme.CLIAt("cappy-corpus", theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor), "cappy-corpus", testMark, "cappy-corpus", "meetings", "capture and publication", 0))

	if len(lines) != 4 {
		t.Fatalf("Block returned %d lines, want the mark's 4:\n%s", len(lines), strings.Join(lines, "\n"))
	}

	title := column(lines[1], "cappy-corpus · meetings")
	tagline := column(lines[2], "capture and publication")
	if title < 0 || tagline < 0 {
		t.Fatalf("want the title on line 2 and the tagline on line 3, got:\n%s", strings.Join(lines, "\n"))
	}
	// Both text lines start in the same column. A mark row whose right-hand
	// pixels are empty must still hold the column open, or the text staircases
	// beside a silhouette that looks fine on its own.
	if title != tagline {
		t.Errorf("title starts at column %d and the tagline at %d, want one column", title, tagline)
	}

	// The two textless rows carry the mark and nothing else, so neither may
	// reach into the column the text starts in.
	for _, line := range []int{0, 3} {
		if got := len([]rune(strings.TrimRight(lines[line], " "))); got > title {
			t.Errorf("mark line %d is %d columns wide, want it to stop before the text column %d", line+1, got, title)
		}
	}
}

func TestBlockDrawsTheMarkWithoutABackgroundPlate(t *testing.T) {
	// The mark is the sprite, not the rounded obsidian plate it sits on in
	// icons/icon.png: a header that painted its own background would fight
	// whatever the operator's terminal is set to.
	lines := plain(t, banner.Block(theme.CLIAt("cappy-corpus", theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor), "cappy-corpus", testMark, "cappy-corpus", "", "capture and publication", 0))

	if !strings.HasPrefix(lines[0], " ") {
		t.Errorf("line 1 = %q, want the sprite's empty top-left cell left blank", lines[0])
	}
	if !strings.ContainsAny(strings.Join(lines, ""), "▀▄█") {
		t.Errorf("want half-block glyphs, got:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[1], "cappy-corpus") || strings.Contains(lines[1], "·") {
		t.Errorf("line 2 = %q, want the bare name for an empty tool", lines[1])
	}
}

// testMark is a mark of the shape every real one has: seven rows of twelve,
// three tones, and an empty top-left cell. It is this package's own rather than
// a binary's, because what is tested here is the drawing and not the artwork.
var testMark = banner.Mask{
	Rows: []string{
		"...mmmm.....",
		"..mssssm.h..",
		".mssssssm...",
		".msshsssm...",
		".mssssssm...",
		"..mmmmmm....",
		"...s..s.....",
	},
	Highlight: lipgloss.Color("#F5F6F6"),
	Mid:       lipgloss.Color("#8EDE3D"),
	Shadow:    lipgloss.Color("#6D7471"),
}

// TestTheMarkSurvivesANarrowTerminalAndTheTaglineIsCut: the mark is a fixed
// four rows, so folding the text beside it would put a tagline under the
// wordmark in the left margin. It is cut instead — and the wordmark itself is
// never cut, because a wordmark missing its last two letters is not a smaller
// wordmark.
func TestTheMarkSurvivesANarrowTerminalAndTheTaglineIsCut(t *testing.T) {
	for _, width := range []int{50, 60, 80} {
		lines := plain(t, banner.Block(theme.CLIAt("cappy-corpus", theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor), "cappy-corpus", testMark, "cappy-corpus", "cappy-corpus tenant set recording",
			"capture, publication and tenant automation", width))

		if len(lines) != len(testMark.Rows)/2+1 {
			t.Errorf("width %d: the mark grew or shrank: %q", width, lines)
		}
		for _, line := range lines {
			if cells := lipgloss.Width(line); cells > width {
				t.Errorf("width %d: line is %d cells wide: %q", width, cells, line)
			}
		}
	}
}

// testSprite is a glyph mark of the shape cappy-worker's has: four rows of box
// drawing that disagree in width, and a palette over three of its glyphs.
var testSprite = banner.Sprite{
	Lines: []string{
		"  ╭─────╮",
		" ╭╯ ⌇ ● ╰╮",
		" ╰╮  ‿  ╭╯",
		"  ╰─┬─┬─╯",
	},
	Palette: map[rune]color.Color{'●': lipgloss.Color("#1AB172"), '‿': lipgloss.Color("#E59D2A")},
	Default: lipgloss.Color("#8EDE3D"),
	Bold:    true,
}

// TestASpriteIsFourLinesThatFitAndReachAPipeAsItsPlainGlyphs: a glyph mark is
// the drawing with or without colour, so what a pipe receives is the rows
// exactly as written, and the text beside them starts in one column however
// wide each row of the drawing is.
func TestASpriteIsFourLinesThatFitAndReachAPipeAsItsPlainGlyphs(t *testing.T) {
	for _, width := range []int{0, 50} {
		lines := plain(t, banner.Block(theme.CLIAt("cappy-corpus", theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor), "cappy-corpus", testSprite, "cappy-worker", "status",
			"the workspace board, speech, and the daemon", width))

		if len(lines) != 4 {
			t.Fatalf("width %d: Block returned %d lines, want 4:\n%s", width, len(lines), strings.Join(lines, "\n"))
		}
		for i, line := range lines {
			if !strings.HasPrefix(line, strings.TrimRight(testSprite.Lines[i], " ")) {
				t.Errorf("width %d: line %d = %q, want it to open with the sprite's own row %q", width, i+1, line, testSprite.Lines[i])
			}
			if width > 0 && lipgloss.Width(line) > width {
				t.Errorf("width %d: line %d is %d cells wide: %q", width, i+1, lipgloss.Width(line), line)
			}
		}
		if title, tagline := column(lines[1], "cappy-worker"), column(lines[2], "the workspace"); title < 0 || title != tagline {
			t.Errorf("width %d: title at column %d and tagline at %d, want one column", width, title, tagline)
		}
	}
}

// TestTheTextIsCentredAgainstWhateverHeightTheMarkHas: the title and tagline
// are two lines, set in the middle of the mark whatever its height — an odd
// height leaves the spare row below — and every line still fits the terminal.
func TestTheTextIsCentredAgainstWhateverHeightTheMarkHas(t *testing.T) {
	threeRows := banner.Sprite{
		Lines:   []string{"  ▄▄▄  ╭──╷", " █▓▓▓█─╯  █", "  ▀ ▀    ═╩═"},
		Default: lipgloss.Color("#D23628"),
	}
	for _, tt := range []struct {
		name  string
		mark  banner.Mark
		lines int
		title int
	}{
		{name: "three rows", mark: threeRows, lines: 3, title: 0},
		{name: "four rows", mark: testSprite, lines: 4, title: 1},
	} {
		for _, width := range []int{0, 50, 60, 80} {
			lines := plain(t, banner.Block(theme.CLIAt("cappy-corpus", theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor), "cappy-corpus", tt.mark, "cappy-corpus", "cappy-corpus tenant set recording",
				"capture, publication and tenant automation", width))

			if len(lines) != tt.lines {
				t.Fatalf("%s, width %d: Block returned %d lines, want %d:\n%s", tt.name, width, len(lines), tt.lines, strings.Join(lines, "\n"))
			}
			title, tagline := column(lines[tt.title], "cappy-corpus"), column(lines[tt.title+1], "capture")
			if title < 0 || title != tagline {
				t.Errorf("%s, width %d: want the title on line %d and the tagline under it in one column, got:\n%s",
					tt.name, width, tt.title+1, strings.Join(lines, "\n"))
			}
			for i, line := range lines {
				if i != tt.title && i != tt.title+1 && strings.ContainsAny(line, "Pc") {
					t.Errorf("%s, width %d: line %d = %q, want the mark alone", tt.name, width, i+1, line)
				}
				if width > 0 && lipgloss.Width(line) > width {
					t.Errorf("%s, width %d: line %d is %d cells wide: %q", tt.name, width, i+1, lipgloss.Width(line), line)
				}
			}
		}
	}
}

// TestTheHeaderIsDrawnFromTheBinarysSeed: the title is the binary's name ink
// and the tagline its seeded scheme's muted, so two binaries' headers differ
// beside the mark as well as in it.
func TestTheHeaderIsDrawnFromTheBinarysSeed(t *testing.T) {
	c := theme.CLIAt("cappy-worker", theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor)
	block := banner.Block(c, "cappy-worker", testMark, "cappy-worker", "status", "the workspace board", 0)
	if !strings.Contains(block, c.Muted("the workspace board")) {
		t.Errorf("block = %q, want the tagline in cappy-worker's scheme's muted", block)
	}
	if !strings.Contains(block, c.Named("cappy-worker", "cappy-worker · status")) {
		t.Errorf("block = %q, want the title named in cappy-worker's ink", block)
	}
}
