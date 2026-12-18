// Package theme owns every style cappy renders. No file under
// cmd/ constructs a style: a command selects a Profile and renders through it,
// because a colour choice is a presentation decision and does not belong next
// to command wiring.
//
// Styles are named for what they mean, never for what colour they are —
// Profile.Deleted, not Profile.Red. A caller that asks for red has already made
// the theme's decision for it, and a second profile could then not differ.
//
// Colours are the values of the design system's DESIGN.md, each an ink chosen at three depths: a true
// colour, the 256-colour index that stands for it, and the 0–15 slot that
// means the same thing — gold warning is 3, never the red 1. The depth is
// the terminal's, read from the environment by TerminalProfile before a style
// is built, because colorprofile's nearest-colour downsample was measured
// wrong where it matters: gold lands on red, a grey and Obsidian on green, so
// at 16 colours a warning would read as a failure. Every true colour is a mid
// tone, readable on a dark ground and a light one alike — except warning.
// Warning is functional-yellow #E59D2A for fills, dots and borders, never
// text, and gold #B48240 is the comparison colour and never a warning; so a
// warning's words take the scheme's warning text for the Appearance they are
// read in, which is why Default is asked for one.
// NO_COLOR and a destination that is not
// a terminal are still NewWriter's: whatever depth a style was built at, it
// strips every colour there.
//
// The mark, a binary's ink, a source's and the spinner's ramp are absolute
// values instead, an exception about identity rather than about colour: a
// logo is one value, not three. NewWriter downsamples them to what the
// destination can actually show and strips them for NO_COLOR, where a pixel
// mask degrades to an outline and a glyph sprite to its glyphs.
//
// One theme. The daemon's own theme package — a Writer that decided per call
// whether to wrap a string in an escape, plus its own isatty — is deliberately
// not carried across: NewWriter below already strips styling for NO_COLOR and
// for a destination that is not a terminal, and it does so once at the writer
// rather than at every call site. A hand-rolled writer comes back only for a
// destination colorprofile cannot describe, which is a finding about
// colorprofile and not a second way to style a line.
//
// Cappy is readable at 60 columns and acceptable at 50. Choosing each colour
// as an ink at three depths is the operator's decision of 2026-09-25.
//
// Enforced by this package's tests, one of which holds every style to its
// text alone at NoTTY, and theme_test.go asserting no ANSI
// reaches a non-terminal writer; by .golangci.yml's cmd-styles rule, denying
// lipgloss to every file under cmd/ and proved by lint-boundaries.sh; by each
// binary's golden test of its mark, which pins every byte both marks draw; and
// by internal/platform/cli's test that drives a whole tree at 50, 60 and 80
// columns and measures every line of both streams.
package theme

import (
	"image/color"
	"io"
	"os"
	"strconv"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// Profile is one complete set of cappy's styles. Default is the only profile
// today; the interaction contract's *named* profiles arrive when a second one
// is actually needed, and adding it is now a change in this package rather
// than a hunt through cmd/.
type Profile struct {
	// Banner is the "Mario · <command>" header every command prints.
	Banner lipgloss.Style
	// Heading is a section or summary line introducing what follows.
	Heading lipgloss.Style
	// Muted is secondary detail that should not compete with the result.
	Muted lipgloss.Style
	// Binary is the name of the tool itself, wherever a line says which of
	// these parallel binaries is speaking. Default leaves it unstyled: a
	// Profile nobody resolved a binary for has no binary to be the colour of.
	Binary lipgloss.Style
	// Command is a verb a person types, wherever cappy lists what it answers
	// to. It carries a colour rather than weight because a help screen already
	// spends bold on its headings, and a listing where the heading and every
	// name under it are equally heavy is a listing with no hierarchy in it.
	Command lipgloss.Style

	// Added, Modified, Deleted and Renamed describe how something changed.
	Added    lipgloss.Style
	Modified lipgloss.Style
	Deleted  lipgloss.Style
	Renamed  lipgloss.Style

	// Warn marks a recoverable problem; Failure marks one that stopped the
	// command.
	Warn    lipgloss.Style
	Failure lipgloss.Style
}

// Default returns cappy's standard profile for a, at the depth the
// operator's terminal can show.
func Default(a Appearance) Profile {
	return DefaultAt(a, TerminalProfile())
}

// DefaultAt is Default at a depth somebody chose, which is what a test pins.
func DefaultAt(a Appearance, depth colorprofile.Profile) Profile {
	warning := warningText(a, depth)
	return Profile{
		Banner:   lipgloss.NewStyle().Bold(true),
		Heading:  lipgloss.NewStyle().Bold(true),
		Muted:    lipgloss.NewStyle().Faint(true),
		Binary:   lipgloss.NewStyle(),
		Command:  lipgloss.NewStyle().Foreground(inkInfo.at(depth)),
		Added:    lipgloss.NewStyle().Foreground(inkPositive.at(depth)),
		Modified: lipgloss.NewStyle().Foreground(warning),
		Deleted:  lipgloss.NewStyle().Foreground(inkNegative.at(depth)),
		Renamed:  lipgloss.NewStyle().Foreground(inkInfo.at(depth)),
		Warn:     lipgloss.NewStyle().Foreground(warning),
		Failure:  lipgloss.NewStyle().Foreground(inkNegative.at(depth)),
	}
}

// TerminalProfile is how many colours the operator's terminal can show, read
// from TERM, COLORTERM and their kin alone. It deliberately does not ask
// whether any one stream is a terminal: a style is built once and written to
// stdout and stderr alike, and stripping it where nobody is watching is
// NewWriter's decision, made per destination.
func TerminalProfile() colorprofile.Profile {
	return colorprofile.Env(os.Environ())
}

// ink is one colour chosen at every depth a terminal can have, rather than one
// true colour left to a nearest-colour downsample — see the package comment
// for what that downsample got wrong.
type ink struct {
	truecolor, ansi256, ansi color.Color
}

// inkOf is an ink from a DESIGN.md value, its 256-colour index and its 0–15
// slot.
func inkOf(hex string, ansi256, ansi int) ink {
	return ink{truecolor: lipgloss.Color(hex), ansi256: lipgloss.Color(strconv.Itoa(ansi256)), ansi: lipgloss.Color(strconv.Itoa(ansi))}
}

// at is the ink at depth. A depth with no colour at all — ASCII, or no
// terminal — gets the true colour, because NewWriter strips it there anyway
// and a style that rendered nothing would hide a missing strip.
func (i ink) at(depth colorprofile.Profile) color.Color {
	switch depth { //nolint:exhaustive // the rest carry no colour; see above.
	case colorprofile.ANSI256:
		return i.ansi256
	case colorprofile.ANSI:
		return i.ansi
	default:
		return i.truecolor
	}
}

// The status inks, DESIGN.md's functional values. Each
// 256-colour index is the cube or grey step nearest in hue rather than in
// distance, and each 0–15 slot is the one whose meaning the ink carries.
var (
	inkNegative = inkOf("#D23628", 160, 1) // functional-red
	inkPositive = inkOf("#779E29", 106, 2) // functional-green, the legible one
	inkInfo     = inkOf("#44A6BD", 73, 6)  // functional-blue
)

// warningText is the ink a warning's words take in a: the Lime scheme's
// warning text, dark on a light ground and light on a dark one, because the
// warning's own yellow is a fill and never text.
func warningText(a Appearance, depth colorprofile.Profile) color.Color {
	return SchemeAt(LimeSeed, a.Variant, depth).Status.Warning.Text
}

// NewWriter wraps w so that whatever styling is written through it is
// downsampled to what the destination can actually display, and stripped
// entirely when the destination is not a terminal or when NO_COLOR is set —
// and so that whatever prose is written through it is folded to the columns
// the destination actually has.
//
// Every human-facing write goes through this. Before this wrapper existed, only
// "change preview" did, which is why NO_COLOR worked for exactly one command.
// The folding is here for the same reason: a command that had to remember to
// fold its own lines is a command that will be written one day without
// remembering, and cappy's own help was 114 columns wide for exactly that long.
//
// Folding is a no-op for a destination with no columns — see Width — so a pipe,
// a file and a test's buffer still receive the line the command wrote.
func NewWriter(w io.Writer) io.Writer {
	return &foldingWriter{out: NewPlainWriter(w), width: Width(w)}
}

// NewPlainWriter is NewWriter without the folding: the colour treatment alone.
//
// Two callers need it, and both are writing something that is not prose. The
// spinner redraws one line in place, so a fold would put the tail of a frame
// under it permanently; it truncates instead, which is the only thing a line
// held by a carriage return can do. `cappy launch --report` writes
// tab-separated columns for a pipe to read, and a column that arrives folded is
// a record that arrives as two.
func NewPlainWriter(w io.Writer) io.Writer {
	return colorprofile.NewWriter(w, os.Environ())
}

// foldingWriter folds each complete line on its way out.
//
// A write that ends mid-line passes through unfolded rather than being held
// back: almost every line cappy writes is one Fprintf, so holding one buys
// nothing, and a fragment held for a newline that never comes is output the
// operator never sees. Folding a line is a presentation improvement; losing one
// is a defect.
type foldingWriter struct {
	out   io.Writer
	width int
}

func (f *foldingWriter) Write(p []byte) (int, error) {
	if f.width <= 0 {
		return f.out.Write(p)
	}

	written := string(p)
	end := strings.LastIndexByte(written, '\n')
	if end < 0 {
		return f.out.Write(p)
	}

	if _, err := io.WriteString(f.out, Fold(written[:end], f.width)+"\n"+written[end+1:]); err != nil {
		return 0, err
	}
	return len(p), nil
}
