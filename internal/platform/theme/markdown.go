package theme

import (
	"image/color"
	"regexp"
	"strconv"
	"strings"

	"charm.land/glamour/v2"
	gansi "charm.land/glamour/v2/ansi"
	"github.com/charmbracelet/x/ansi"
)

// Markdown is text read as markdown and drawn in at most w cells on the
// terminal's own ground, every ink the scheme's, as a markdown bubble's is,
// without the blank lines glamour sets around a block.
func (c Components) Markdown(text string, w int) []string {
	lines := c.markdown(text, nil, w)
	for len(lines) > 1 && strings.TrimSpace(ansi.Strip(lines[0])) == "" {
		lines = lines[1:]
	}
	for len(lines) > 1 && strings.TrimSpace(ansi.Strip(lines[len(lines)-1])) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// markdown is text read as markdown and drawn by glamour in at most w cells
// on ground, every ink the scheme's: headings and strong text bold, emphasis
// italic, code and links in the accent's text ink, quotes and code blocks
// muted. No syntax highlighting, because chroma's palettes are not the
// scheme's. Every reset hands back to ground, as selected does, so a styled
// word does not punch a hole in the bubble. Text glamour cannot parse is
// drawn as it was written, wrapped.
func (c Components) markdown(text string, ground color.Color, w int) []string {
	r, err := glamour.NewTermRenderer(glamour.WithStyles(c.markdownStyles()), glamour.WithWordWrap(w))
	var out string
	if err == nil {
		out, err = r.Render(text)
	}
	if err != nil {
		lines := wrapped(text, w)
		for i, l := range lines {
			lines[i] = paint(c.scheme.Roles.Ink, ground).Render(l)
		}
		return lines
	}
	on := ansi.Style{}.ForegroundColor(c.scheme.Roles.Ink).BackgroundColor(ground).String()
	restore := strings.NewReplacer("\x1b[m", "\x1b[m"+on, "\x1b[0m", "\x1b[0m"+on)
	lines := strings.Split(strings.Trim(out, "\n"), "\n")
	for i, l := range lines {
		// glamour pads a line to the wrap width; the bubble sizes to its text.
		l = ansi.Truncate(l, Cells(strings.TrimRight(ansi.Strip(l), " ")), "")
		l = trailingSGR.ReplaceAllString(emptySpan.ReplaceAllString(l, "\x1b[m"), "")
		lines[i] = on + restore.Replace(l) + "\x1b[m"
	}
	return lines
}

// emptySpan is styling that ends before it reaches a cell, and trailingSGR
// styling after a line's last cell: what is left of glamour's padding once
// the padding is cut.
var (
	emptySpan   = regexp.MustCompile(`(?:\x1b\[[0-9;]*m)+\x1b\[0?m`)
	trailingSGR = regexp.MustCompile(`(?:\x1b\[[0-9;]*m)+$`)
)

// markdownStyles is glamour's style sheet drawn from the scheme.
func (c Components) markdownStyles() gansi.StyleConfig {
	r := c.scheme.Roles
	yes, zero := true, uint(0)
	ink := func(col color.Color) gansi.StylePrimitive { return gansi.StylePrimitive{Color: spec(col)} }
	bold := gansi.StylePrimitive{Color: spec(r.Ink), Bold: &yes}
	heading := gansi.StyleBlock{StylePrimitive: bold}
	return gansi.StyleConfig{
		Document:   gansi.StyleBlock{StylePrimitive: ink(r.Ink), Margin: &zero},
		Paragraph:  gansi.StyleBlock{StylePrimitive: ink(r.Ink)},
		BlockQuote: gansi.StyleBlock{StylePrimitive: ink(r.Muted), Indent: new(uint(1)), IndentToken: new("│ ")},
		List:       gansi.StyleList{LevelIndent: 2},
		Heading:    heading,
		H1:         heading, H2: heading, H3: heading, H4: heading, H5: heading, H6: heading,
		Strong:         bold,
		Emph:           gansi.StylePrimitive{Italic: &yes},
		Strikethrough:  gansi.StylePrimitive{CrossedOut: &yes},
		HorizontalRule: gansi.StylePrimitive{Color: spec(r.Line), Format: "\n────────\n"},
		Item:           gansi.StylePrimitive{BlockPrefix: "• "},
		Enumeration:    gansi.StylePrimitive{BlockPrefix: ". "},
		Task:           gansi.StyleTask{Ticked: "[✓] ", Unticked: "[ ] "},
		Link:           gansi.StylePrimitive{Color: spec(r.AccentText), Underline: &yes},
		LinkText:       gansi.StylePrimitive{Color: spec(r.AccentText), Bold: &yes},
		Image:          gansi.StylePrimitive{Color: spec(r.AccentText), Underline: &yes},
		ImageText:      gansi.StylePrimitive{Color: spec(r.Muted), Format: "{{.text}}"},
		Code:           gansi.StyleBlock{StylePrimitive: ink(r.AccentText)},
		CodeBlock:      gansi.StyleCodeBlock{StyleBlock: gansi.StyleBlock{StylePrimitive: ink(r.Muted), Margin: &zero}},
		Table:          gansi.StyleTable{CenterSeparator: new("┼"), ColumnSeparator: new("│"), RowSeparator: new("─")},
	}
}

// spec is a scheme ink as glamour spells a colour: a terminal slot by its
// number, anything finer by its hex. A nil ink is no colour at all.
func spec(col color.Color) *string {
	var s string
	switch v := col.(type) {
	case nil:
		return nil
	case ansi.BasicColor:
		s = strconv.Itoa(int(v))
	case ansi.IndexedColor:
		s = strconv.Itoa(int(v))
	default:
		s = "#" + mixHex(col, col, 0)
	}
	return &s
}
