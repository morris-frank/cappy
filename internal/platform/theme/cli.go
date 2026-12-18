package theme

import (
	"context"
	"io"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// The CLI's components: what a command writes outside a screen — its result,
// note, caution and failure lines, the headings and muted detail of a report,
// its padded and tab-separated records, and a sweep's funnel — drawn from the
// binary's own seeded scheme. A CLI line is prose NewWriter folds; records
// are laid out here, by cells, because a fold would split one.

// CLI is binary's components for the lines a command writes to w: For's, in
// the appearance ctx resolved,
// at the terminal's depth. Glyphs are ctx's only where w is a terminal: a
// line piped into grep is read for its words, whatever the font — help's
// rule, for its reason.
func CLI(ctx context.Context, binary string, w io.Writer) Components {
	g := PlainWords()
	if IsTerminal(w) {
		g = GlyphsFrom(ctx)
	}
	return CLIAt(binary, AppearanceFrom(ctx), g, TerminalProfile())
}

// CLIAt is CLI with every choice made by the caller, which is what a test
// pins and what a line with no writer yet draws with.
func CLIAt(binary string, a Appearance, g Glyphs, depth colorprofile.Profile) Components {
	_, c := ForAt(binary, a, depth)
	return c.WithGlyphs(g)
}

// Heading is a section's or a block's title, bold in ink.
func (c Components) Heading(text string) string { return c.HeadingStyle().Render(text) }

// Named is text naming binary — a banner's title — bold in the binary's own
// ink, and bold in ink for a binary nobody chose one for: the brand is added
// to the title's weight, not swapped in for it.
func (c Components) Named(binary, text string) string {
	if _, ok := BinaryBrand(binary); ok {
		return BinaryInk(binary).Bold(true).Render(text)
	}
	return c.Heading(text)
}

// Verb is a command a person types, as a help screen lists it: in binary's
// ink, and in the scheme's accent text for a binary nobody chose one for.
// Colour rather than weight, because the headings above it spend the bold.
func (c Components) Verb(binary, text string) string {
	if _, ok := BinaryBrand(binary); ok {
		return BinaryInk(binary).Render(text)
	}
	return paint(c.scheme.Roles.AccentText, nil).Render(text)
}

// Muted is detail that should not compete with the result.
func (c Components) Muted(text string) string { return c.MutedStyle().Render(text) }

// Faint is what recedes further than Muted: a clock, a key, a separator.
func (c Components) Faint(text string) string { return c.FaintStyle().Render(text) }

// Tone is text in s's solid: a word whose meaning is its status, and whose
// words say it with colour stripped. A warning's is its text ink rather than
// its solid, because warning yellow is a fill, a dot and a border, never text.
func (c Components) Tone(s Status, text string) string { return c.ToneStyle(s).Render(text) }

// Strong is Tone in bold: a state somebody wrote, beside the same tone in its
// regular weight for one only measured.
func (c Components) Strong(s Status, text string) string {
	return c.ToneStyle(s).Bold(true).Render(text)
}

// HeadingStyle, InkStyle, MutedStyle and ToneStyle are Heading's, the ink's,
// Muted's and Tone's inks as the Style a Span carries: Spans cuts a line
// before it styles it, so it takes an ink rather than a drawn string.
func (c Components) HeadingStyle() lipgloss.Style {
	return paint(c.scheme.Roles.Ink, nil).Bold(true)
}

// InkStyle is text in the scheme's ink: a value, the thing a line is about.
func (c Components) InkStyle() lipgloss.Style { return paint(c.scheme.Roles.Ink, nil) }

// MutedStyle is Muted's ink.
func (c Components) MutedStyle() lipgloss.Style { return paint(c.scheme.Roles.Muted, nil) }

// FaintStyle is Faint's ink.
func (c Components) FaintStyle() lipgloss.Style { return paint(c.scheme.Roles.Faint, nil) }

// ToneStyle is Tone's ink for s.
func (c Components) ToneStyle(s Status) lipgloss.Style {
	if s == StatusWarning {
		return paint(c.scheme.Status.Warning.Text, nil)
	}
	return paint(c.triple(s).Base, nil)
}

// Scope is one owner whose repositories' headings carry an ink of their own:
// Ink is "accent", the accent's text ink, or "peer1" to "peer3", a peer
// colour. Which owners and which inks are config.toml's [[scopes]], handed in
// by the composition root through WithScopes.
type Scope struct {
	Owner string
	Ink   string
}

// WithScopes is c drawing scopes' owners in their inks, and every other owner
// as ScopeStyle's unbranded heading.
func (c Components) WithScopes(scopes []Scope) Components {
	c.scopes = scopes
	return c
}

// ScopeStyle is the heading for a repository whose slug begins with owner —
// the directory it sits in under the workspace root: a listed scope's owner in
// its ink, anything else muted, each bold. A root with no level of owners
// passes an empty owner and gets the unbranded heading: nothing about a flat
// root says whose work it holds. An ink this scheme cannot draw — a peer it
// has too few of, a name it does not know — is unbranded too.
func (c Components) ScopeStyle(owner string) lipgloss.Style {
	if ink, _, ok := c.scopeInk(owner); ok {
		return paint(ink, nil).Bold(true)
	}
	return c.MutedStyle().Bold(true)
}

// Caution is a line about something recoverable that went wrong — a unit
// lost, a copy refused — the warning's mark before the binary's name, the
// words in ink: warning yellow is a fill and a mark, never text.
func (c Components) Caution(binary, text string) string {
	return paint(c.scheme.Status.Warning.Base, nil).Render(c.icon(iconWarn)) + speaker(binary) + " " +
		paint(c.scheme.Roles.Ink, nil).Render(text)
}

// Funnel is a sweep's summary: each rung's count bold and what it counts
// muted — a rung with no count is its words alone — a faint ">" between rungs as each narrows the last, and tail muted
// after them — a failure hangs off the end rather than narrowing it.
func (c Components) Funnel(binary string, rungs []Count, tail string) string {
	r := c.scheme.Roles
	muted, ink := paint(r.Muted, nil), paint(r.Ink, nil).Bold(true)
	parts := make([]string, len(rungs))
	for i, it := range rungs {
		parts[i] = ink.Render(it.N) + " " + muted.Render(it.Label)
		if it.N == "" {
			parts[i] = muted.Render(it.Label)
		}
		if it.Icon != "" {
			parts[i] = muted.Render(it.Icon) + " " + parts[i]
		}
	}
	s := paint(c.scheme.Status.Positive.Base, nil).Render(c.icon(iconCheck)) + speaker(binary) + " " +
		strings.Join(parts, paint(r.Faint, nil).Render(" > "))
	if tail != "" {
		s += " " + muted.Render(tail)
	}
	return s
}

// CellTone is how a record's field is drawn when it is drawn at all.
type CellTone int

const (
	CellPlain CellTone = iota
	CellMuted
	CellFaint
	CellPositive
	CellWarning
	CellNegative
	CellInfo
)

// Cell is one field of a record: its words, how they are toned, whether the
// column hangs right, and View where another component already drew it — a
// meter, a source's mark — which a padded record lays out by its cells and a
// tab-separated one replaces with Text.
type Cell struct {
	Text  string
	Tone  CellTone
	Right bool
	View  string
}

// Records is the one renderer of a command's stdout table, a line per
// record. Padded, every column but the last is as wide as its widest cell,
// two spaces between, each cell toned; a cell padded before it is toned, so
// escapes never count as width. As TSV it is the words alone, a tab between
// fields and nothing styled whatever the destination, because a record a
// pipe reads is a record and not a picture of one.
func (c Components) Records(rows [][]Cell, tsv bool) []string {
	out := make([]string, len(rows))
	if tsv {
		for i, row := range rows {
			fields := make([]string, len(row))
			for j, cell := range row {
				fields[j] = cell.Text
			}
			out[i] = strings.Join(fields, "\t")
		}
		return out
	}
	var widths []int
	for _, row := range rows {
		for j, cell := range row {
			if j >= len(widths) {
				widths = append(widths, 0)
			}
			widths[j] = max(widths[j], Cells(cell.view()))
		}
	}
	for i, row := range rows {
		fields := make([]string, len(row))
		for j, cell := range row {
			view, gap := c.cell(cell), ""
			if j < len(row)-1 || cell.Right {
				gap = strings.Repeat(" ", widths[j]-Cells(cell.view()))
			}
			if cell.Right {
				view = gap + view
			} else {
				view += gap
			}
			fields[j] = view
		}
		out[i] = strings.TrimRight(strings.Join(fields, "  "), " ")
	}
	return out
}

func (cell Cell) view() string {
	if cell.View != "" {
		return cell.View
	}
	return cell.Text
}

func (c Components) cell(cell Cell) string {
	if cell.View != "" {
		return cell.View
	}
	switch cell.Tone {
	case CellMuted:
		return c.Muted(cell.Text)
	case CellFaint:
		return c.Faint(cell.Text)
	case CellPositive:
		return c.Tone(StatusPositive, cell.Text)
	case CellWarning:
		return c.Tone(StatusWarning, cell.Text)
	case CellNegative:
		return c.Tone(StatusNegative, cell.Text)
	case CellInfo:
		return c.Tone(StatusInfo, cell.Text)
	}
	return cell.Text
}
