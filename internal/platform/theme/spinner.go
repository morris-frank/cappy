package theme

import (
	"fmt"
	"image/color"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	lipgloss "charm.land/lipgloss/v2"
)

// frames is the sprout: a seed germinating and germinating again, one cell per
// frame. It is cappy's own animation rather than the braille cycle Charm's
// spinner uses, taken from the brand's spinner sketches — deliberately the
// emoji-free variant, because a spinner is held in place by a carriage return
// and an emoji is two cells wide on the terminals that have it and one on the
// ones that do not, which is a line whose width cappy cannot measure.
//
// Whatever animates it, the animation stays here rather than being imported:
// the package that owns Charm's frames (charmbracelet/bubbles) only animates
// under a Bubble Tea program, which takes over the terminal — no use to a
// command whose result goes to stdout while it works.
var frames = []string{".", ",", "·", "˒", "ᵕ", "ʋ", "ψ", "Ψ", "ψ", "ʋ", "ᵕ", "˒"}

// soil is where the sprout starts, read off the brand primitives.
var soil = color.RGBA{R: 66, G: 60, B: 45, A: 0xFF}

// sproutRamp is the ramp the sprout grows along, one style per frame: the
// glyph starts the colour of the ground it is in and reaches the scheme's
// stroke as it opens — brand lime on Lime's dark ground, a binary's own
// elsewhere, as the script's sprout() mixes toward its stroke — and the frames
// past that stay there rather than fading back: the loop is a sprout waving,
// not one dying back into the soil.
//
// Absolute values rather than the three-depth inks this package otherwise
// builds styles from, and for the reason the mark and a binary's ink are: this
// ramp *is* the brand, and a sprout that is whatever the terminal calls green
// is a spinner rather than a brand. NewWriter downsamples them to what the
// destination can show and strips them where it can show none. Built once per
// Components, so a spinner never mixes a colour ten times a second.
func sproutRamp(stroke color.Color) []lipgloss.Style {
	// open is the frame the sprout is fully out of the ground by; the tail of
	// the cycle is the same plant moving rather than a second germination.
	const open = 7

	r, g, b, _ := stroke.RGBA()
	to := color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 0xFF}
	inks := make([]lipgloss.Style, len(frames))
	for i := range frames {
		t := float64(i) / open
		if t > 1 {
			t = 1
		}
		inks[i] = lipgloss.NewStyle().Foreground(mix(soil, to, t))
	}
	return inks
}

// mix is one linear step from a to b, which is all a two-stop ramp needs.
func mix(a, b color.RGBA, t float64) color.Color {
	lerp := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*t)) }
	return color.RGBA{R: lerp(a.R, b.R), G: lerp(a.G, b.G), B: lerp(a.B, b.B), A: 0xFF}
}

// Sprout is one frame of the sprout, inked for where it is in the cycle. It
// exists so the one animation cappy has is the one animation cappy has: the
// workspace board draws its own frames under Bubble Tea rather than through a
// Spinner, and a cycle typed out in two places is two spinners that are free
// to drift apart.
func (c Components) Sprout(i int) string {
	i = ((i % len(frames)) + len(frames)) % len(frames)
	return c.sprout[i].Render(frames[i])
}

// tick is how often the frame advances. Fast enough to read as motion, slow
// enough that a terminal over ssh is not redrawing constantly.
const tick = 100 * time.Millisecond

// Spinner says "still working" while a phase runs long enough that silence
// reads as a hang.
//
// It animates only when it is writing to a terminal. Into a pipe, a file or a
// test buffer it prints each phase once instead: a log that says what the
// command is doing is useful, and a log full of carriage returns is not.
//
// Every write goes to stderr, because stdout carries the command's result.
type Spinner struct {
	out     io.Writer
	binary  string
	styles  Components
	animate bool
	// width is the columns the line has to fit in, zero for a destination with
	// no columns. Read once at construction: a spinner that measured the
	// terminal every frame would ask the kernel ten times a second for an
	// answer that changes when somebody drags a window.
	width int

	mu    sync.Mutex
	label string
	// counted and total are the counter a bar before the label draws; a
	// total of zero is no counter and no bar.
	counted, total int
	// since is when the work behind the current label started, zero for a label
	// that carries no clock. drawnWidth is the widest line put on the terminal
	// since it was last cleared, in columns, which is what clear has to cover:
	// a label that shrinks leaves the tail of a longer one behind it, and the
	// clock makes a line wider than its label. Zero means nothing has been
	// drawn — the non-terminal case, where clear must write nothing at all.
	since      time.Time
	drawnWidth int

	stop chan struct{}
	done chan struct{}
}

// NewSpinner returns a Spinner writing to w for binary, whose name leads each
// permanent line and whose scheme draws the label. It does not start
// animating until Start is called.
func NewSpinner(w io.Writer, binary string) *Spinner {
	return &Spinner{
		// Detected on the raw writer: NewWriter wraps it in a type that is no
		// longer a file, so asking afterwards always answers "not a terminal".
		animate: isTerminal(w),
		// Plain rather than folded: this line is held in place by a carriage
		// return, so a fold would leave every line but the last one on the
		// terminal for good. It truncates instead — see frame.
		out:    NewPlainWriter(w),
		binary: binary,
		styles: CLIAt(binary, Appearance{}, PlainWords(), TerminalProfile()),
		width:  Width(w),
	}
}

// Start begins the animation with an initial label. Calling it twice without a
// Stop in between is a no-op on the second call.
func (s *Spinner) Start(label string) {
	s.mu.Lock()
	s.label = label
	running := s.stop != nil
	s.mu.Unlock()

	if running {
		return
	}
	if !s.animate {
		s.line(label)
		return
	}

	s.stop, s.done = make(chan struct{}), make(chan struct{})
	go s.run(s.stop, s.done)
}

// Label changes what the spinner says. It is safe to call from several
// goroutines, which is what a concurrent sweep of a tenant needs.
//
// Without a terminal it writes nothing at all. A label carries a counter — "7/38
// organizers" — so printing each new one would put a line per organizer and a
// line per artifact into whatever the run was piped into. Start is what a log
// gets: one line per phase.
func (s *Spinner) Label(label string) {
	s.mu.Lock()
	s.label, s.since = label, time.Time{}
	s.mu.Unlock()
}

// LabelSince is Label for a step whose counter can stand still for minutes —
// fetching a recording, which is three orders of magnitude larger than the
// transcripts around it. The elapsed time since is appended and keeps moving
// while the counter does not, so a slow fetch does not read as a hang.
func (s *Spinner) LabelSince(label string, since time.Time) {
	s.mu.Lock()
	s.label, s.since = label, since
	s.mu.Unlock()
}

// Count is done of total from a real counter, drawn as theme's line progress
// before the label; a total of zero takes the bar away. A fraction is drawn
// only from a counter, native progress's rule for its reason.
func (s *Spinner) Count(done, total int) {
	s.mu.Lock()
	s.counted, s.total = done, total
	s.mu.Unlock()
}

// spinnerBar is the live line's bar in cells: enough to read a fraction, and
// little enough that a counter's label keeps most of a narrow line.
const spinnerBar = 12

// Stop ends the animation and clears the line, leaving the terminal as it found
// it. It is safe to call when the spinner was never started.
func (s *Spinner) Stop() {
	s.mu.Lock()
	stop, done := s.stop, s.done
	s.stop, s.done = nil, nil
	s.mu.Unlock()

	if stop == nil {
		return
	}
	close(stop)
	<-done
}

func (s *Spinner) run(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)

	ticker := time.NewTicker(tick)
	defer ticker.Stop()

	for i := 0; ; i++ {
		select {
		case <-stop:
			s.clear()
			return
		case <-ticker.C:
			s.mu.Lock()
			label := frameLabel(s.label, s.since, time.Now())
			s.mu.Unlock()
			s.frame(i, label)
		}
	}
}

// frameTail is the columns frame writes around the label: the spinner glyph, the
// space after it, and three trailing spaces that cover a label shrinking by a
// character or two without a redraw of the whole line.
const frameTail = 5

// frame redraws the current line in place, drawing the i'th frame of the
// cycle. It takes the index rather than the glyph because the glyph carries
// its own ink — one frame of the sprout is a colour as much as a shape, and
// two of the glyphs repeat at different points of the ramp.
//
// The trailing spaces cover a label
// that shrank by a column or three; anything larger than that is covered by
// clear, which erases the widest line drawn rather than the current one.
func (s *Spinner) frame(i int, label string) {
	s.mu.Lock()
	counted, total := s.counted, s.total
	s.mu.Unlock()
	bar := ""
	if total > 0 {
		bar = s.styles.LineProgress(float64(counted)/float64(total), spinnerBar).View + " "
	}

	// The line is cut to what is left after the glyph and the trailing
	// spaces, so a counter on a narrow terminal loses its tail rather than
	// wrapping onto a second line the carriage return can never reach —
	// which is a frame per tick left behind, not a spinner.
	//
	// The glyph is inked by the ramp and the label stays Muted: the sprout is
	// the brand saying "still working", and a label that grew with it would be
	// progress competing with the result it is waiting for.
	line := bar + s.styles.Muted(label)
	if s.width > 0 {
		line = Truncate(line, s.width-frameTail)
	}

	s.mu.Lock()
	if width := lipgloss.Width(line) + frameTail; width > s.drawnWidth {
		s.drawnWidth = width
	}
	s.mu.Unlock()

	s.write("\r%s %s   ", s.styles.Sprout(i), line)
}

// frameLabel appends how long the current label has stood, when the caller
// gave a start to count from.
func frameLabel(label string, since, now time.Time) string {
	if since.IsZero() {
		return label
	}
	return fmt.Sprintf("%s (%s)", label, now.Sub(since).Round(time.Second))
}

// clear erases the line the animation is holding and leaves the cursor at its
// start. The width is in columns rather than bytes — a byte count says a
// three-byte glyph occupies three cells, which is wrong in both directions and
// wrong by two for every wide one — and it is the widest line drawn since the
// last clear rather than the last one, because a label that shrank left the
// tail of its predecessor on the terminal.
//
// Nothing drawn is nothing to erase, which is what keeps a carriage return out
// of a log: without a terminal the animation never runs, so the width is zero.
func (s *Spinner) clear() {
	s.mu.Lock()
	width := s.drawnWidth
	s.drawnWidth = 0
	s.mu.Unlock()

	if width == 0 {
		return
	}
	s.write("\r%s\r", strings.Repeat(" ", width))
}

// line prints a permanent line. It clears the animating frame first: a line
// written straight over one is as long as it is and no longer, so the tail of
// the frame it did not cover stays on the terminal beside it.
func (s *Spinner) line(label string) {
	s.clear()
	s.write("%s\n", s.styles.Muted(Fold(s.binary+": "+label, s.width)))
}

// write is deliberately deaf to its error. This is progress on stderr: a
// terminal that has gone away is not a reason to fail a run that is otherwise
// succeeding, and there is nowhere left to report it to anyway.
func (s *Spinner) write(format string, args ...any) {
	_, _ = fmt.Fprintf(s.out, format, args...)
}

// isTerminal reports whether w is a character device — a terminal a human is
// watching, rather than a pipe, a file or a test's buffer.
func isTerminal(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
