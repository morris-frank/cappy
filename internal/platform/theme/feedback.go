package theme

import (
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Feedback: the line and compact progress indicators and the CLI's own lines
// — result, note, failure and log line — drawn from the seeded scheme as the
// vault's showcase draws them under --only progress,prompts. The showcase's
// callout, alert, snackbar, other progress indicators, confirm, wait-for-Enter
// and too-small guard are left out until something cappy runs draws one. A
// status is never colour alone: progress says it in its shape, a failure in
// its words. A CLI line takes no width: it is prose, and NewWriter folds it.
// The modal and the toast are overlay.go's.

// Font Awesome 4 marks the feedback draws under the Nerd Font; without it a
// line carries its words alone.
const (
	iconWarn  = "" // fa-exclamation-triangle
	iconInfo  = "" // fa-info-circle
	iconAlert = "" // fa-exclamation-circle
	iconCheck = "" // fa-check
	iconCross = "" // fa-times
)

// icon is mark followed by a space under the font, and nothing without it.
func (c Components) icon(mark string) string {
	if !c.glyphs.nerdFont {
		return ""
	}
	return mark + " "
}

// wrapped is plain text broken onto lines of at most w cells, before anything
// styles it.
func wrapped(text string, w int) []string {
	if w <= 0 {
		return []string{text}
	}
	return strings.Split(ansi.Wrap(text, w, ""), "\n")
}

// LineProgress is Material 3's linear indicator, w cells: the done part in
// the stroke, a gap, the rest of the track, and a stop dot at its end. The
// gap is where done ends, so it reads with colour stripped.
func (c Components) LineProgress(frac float64, w int) Piece {
	r := c.scheme.Roles
	stroke, track := paint(r.Stroke, nil), paint(r.Track, nil)
	n := int(math.Round(clamp01(frac) * float64(w)))
	switch {
	case n >= w:
		return piece(stroke.Render(strings.Repeat("━", max(0, w))))
	case n == 0:
		return piece(track.Render(strings.Repeat("━", max(0, w-1))) + stroke.Render("•"))
	}
	n = min(n, w-2)
	return piece(stroke.Render(strings.Repeat("━", n)) + " " + track.Render(strings.Repeat("━", w-n-2)) + stroke.Render("•"))
}

// speaker is "binary:" in the binary's own ink.
func speaker(binary string) string { return BinaryInk(binary).Render(binary + ":") }

// Result is the line a command ends on when it did what it was asked: what
// was done in ink, and what it was done to muted.
func (c Components) Result(binary, done, what string) string {
	r := c.scheme.Roles
	s := paint(c.scheme.Status.Positive.Base, nil).Render(c.icon(iconCheck)) + speaker(binary) + " " + paint(r.Ink, nil).Render(done)
	if what != "" {
		s += " " + paint(r.Muted, nil).Render(what)
	}
	return s
}

// Note is a line about how a command went rather than what it produced — a
// pass declined, a fallback taken — muted, since it is not the result.
func (c Components) Note(binary, text string) string {
	return paint(c.scheme.Status.Info.Base, nil).Render(c.icon(iconInfo)) + speaker(binary) + " " +
		paint(c.scheme.Roles.Muted, nil).Render(text)
}

// Failure is the line a command that stopped ends on: the error's words in
// the negative ink after the binary's name in bold.
func (c Components) Failure(binary, text string) string {
	neg := c.scheme.Status.Negative.Base
	return paint(neg, nil).Render(c.icon(iconCross)) + BinaryInk(binary).Bold(true).Render(binary+":") + " " +
		paint(neg, nil).Render(text)
}

// LogLine is one log record as a person reads it: the clock faint, the level
// bold in its meaning's colour and padded to one width, the message in ink,
// each key faint and its value muted.
func (c Components) LogLine(at time.Time, level slog.Level, msg string, attrs ...slog.Attr) string {
	r, st := c.scheme.Roles, c.scheme.Status
	ink := r.Muted
	switch {
	case level >= slog.LevelError:
		ink = st.Negative.Base
	case level >= slog.LevelWarn:
		ink = st.Warning.Base
	case level >= slog.LevelInfo:
		ink = st.Info.Base
	}
	var b strings.Builder
	if !at.IsZero() {
		b.WriteString(paint(r.Faint, nil).Render(at.Format(time.TimeOnly)) + " ")
	}
	b.WriteString(paint(ink, nil).Bold(true).Render(fmt.Sprintf("%-5s", level.String())) + " " + paint(r.Ink, nil).Render(msg))
	for _, a := range attrs {
		b.WriteString(" " + paint(r.Faint, nil).Render(a.Key+"=") + paint(r.Muted, nil).Render(a.Value.String()))
	}
	return b.String()
}
