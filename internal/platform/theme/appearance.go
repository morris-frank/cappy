package theme

import (
	"context"
	"errors"
	"image/color"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
)

// ThemeEnv names the variant outright, "light" or "dark", and wins over
// anything a terminal or the system answers: the operator knows their ground
// better than a terminal that misreports it. Any other value — "auto", or
// none — is no override, and the appearance follows what is measured.
const ThemeEnv = "CAPPY_THEME"

// NotMeasured is the variant when nothing answered: no CAPPY_THEME, no
// terminal to ask or one that did not reply, and no system setting to read.
// Dark because it is the scheme script's default and most terminals cappy is
// read in are dark — a guess, which is why an Appearance holding it is not
// Settled.
const NotMeasured = Dark

// Source is what settled an Appearance, in the order each outranks the last.
type Source int

const (
	// Unmeasured is nothing: the variant is NotMeasured.
	Unmeasured Source = iota
	// System is the machine's light or dark setting, read where the terminal
	// did not answer.
	System
	// Terminal is the terminal's own background, asked with OSC 11.
	Terminal
	// Pinned is CAPPY_THEME: nothing measured moves it.
	Pinned
)

// Appearance is which role table an invocation draws with, and what decided
// it. An open TUI follows it — see Watch and Follow — so a switch the
// operator makes while one is open redraws it in the other variant.
type Appearance struct {
	Variant Variant
	Source  Source
}

// Settled is whether anything measured or pinned the variant.
func (a Appearance) Settled() bool { return a.Source != Unmeasured }

// BackgroundQuery asks a terminal for its background colour.
type BackgroundQuery func() (color.Color, error)

// SystemQuery reads the machine's light or dark setting, false where there is
// none to read.
type SystemQuery func() (Variant, bool)

// ResolveAppearance picks the variant: override (CAPPY_THEME's value) when it
// names one, else query's answer, else system's, else NotMeasured. A nil
// query is a terminal nobody may ask; a nil system a machine with no setting.
func ResolveAppearance(override string, query BackgroundQuery, system SystemQuery) Appearance {
	switch strings.ToLower(strings.TrimSpace(override)) {
	case "light":
		return Appearance{Light, Pinned}
	case "dark":
		return Appearance{Dark, Pinned}
	}
	if query != nil {
		if bg, err := query(); err == nil && bg != nil {
			return Appearance{variantOf(bg), Terminal}
		}
	}
	if system != nil {
		if v, ok := system(); ok {
			return Appearance{v, System}
		}
	}
	return Appearance{Variant: NotMeasured}
}

// TerminalQuery is lipgloss's background query over in and out, or nil unless
// both are terminals: the query is an escape sequence, and sent into a pipe it
// is bytes in whatever reads the other end. Outside a bubbletea program only —
// inside one the program asks with tea.RequestBackgroundColor, through Watch.
func TerminalQuery(in io.Reader, out io.Writer) BackgroundQuery {
	inFile, ok := in.(*os.File)
	if !ok || !term.IsTerminal(inFile.Fd()) || !IsTerminal(out) {
		return nil
	}
	outFile, _ := out.(*os.File)
	return func() (color.Color, error) { return lipgloss.BackgroundColor(inFile, outFile) }
}

// SystemAppearance reads macOS's own light or dark setting, and nothing on any
// other system: there is no one setting there to read.
//
// It runs `defaults read -g AppleInterfaceStyle` because the setting lives in
// a binary property list only Foundation reads, and a cgo call into it would
// cost every binary that links theme cgo — cappy-corpus is built without it.
// The key holds "Dark" in dark mode and is absent in light, which defaults
// reports by exiting 1.
func SystemAppearance() (Variant, bool) {
	if runtime.GOOS != "darwin" {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "defaults", "read", "-g", "AppleInterfaceStyle").Output()
	var exit *exec.ExitError
	a := parseSystemAppearance(string(out), err == nil || errors.As(err, &exit))
	return a.variant, a.ok
}

// systemAnswer is SystemAppearance's answer as a program's message.
type systemAnswer struct {
	variant Variant
	ok      bool
}

// parseSystemAppearance reads defaults' output; ran is whether it ran at all.
func parseSystemAppearance(out string, ran bool) systemAnswer {
	if !ran {
		return systemAnswer{}
	}
	if strings.TrimSpace(out) == "Dark" {
		return systemAnswer{Dark, true}
	}
	return systemAnswer{Light, true}
}

// followEvery is how often an open TUI asks again. Neither a terminal nor
// macOS tells a program the ground changed in a way bubbletea hands over, so
// it is asked: often enough that a switch reads as followed, rarely enough
// that nobody notices the asking.
const followEvery = 2 * time.Second

// appearanceTick is Watch's poll coming round.
type appearanceTick struct{}

// Watch is what a TUI host's Init batches to follow the appearance: ask the
// terminal and the system now, and again every followEvery. Nil for a pinned
// appearance, which nothing measured may move.
func (a Appearance) Watch() tea.Cmd {
	if a.Source == Pinned {
		return nil
	}
	return tea.Batch(a.ask(), tea.Tick(followEvery, func(time.Time) tea.Msg { return appearanceTick{} }))
}

// ask is one round of asking: the terminal always, and the system only while
// the terminal has not answered, since its answer is the ground a line is
// read on.
func (a Appearance) ask() tea.Cmd {
	if a.Source == Terminal {
		return tea.RequestBackgroundColor
	}
	return tea.Batch(tea.RequestBackgroundColor, func() tea.Msg {
		v, ok := SystemAppearance()
		return systemAnswer{v, ok}
	})
}

// Follow takes the messages Watch's asking produces: the appearance they
// settle, the command that keeps asking, and whether msg was one of them. A
// host redraws when the appearance it gets back differs from the one it had.
// CAPPY_THEME outranks everything, and the terminal outranks the system.
func (a Appearance) Follow(msg tea.Msg) (Appearance, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case appearanceTick:
		return a, a.Watch(), true
	case tea.BackgroundColorMsg:
		if a.Source == Pinned || msg.Color == nil {
			return a, nil, true
		}
		return Appearance{variantOf(msg.Color), Terminal}, nil, true
	case systemAnswer:
		if a.Source >= Terminal || !msg.ok {
			return a, nil, true
		}
		return Appearance{msg.variant, System}, nil, true
	}
	return a, nil, false
}

// variantOf reads a background as lipgloss and bubbletea do, by HSL lightness,
// so the run loop and a program cannot disagree about one ground.
func variantOf(c color.Color) Variant {
	r, g, b, _ := c.RGBA()
	lightness := float64(max(r, g, b)+min(r, g, b)) / 2 / 0xffff
	if lightness < 0.5 {
		return Dark
	}
	return Light
}

type appearanceKey struct{}

// WithAppearance carries a to every renderer under ctx. Light or dark is
// resolved once per invocation, by internal/platform/cli before the banner, and
// carried on the context as the --no-glyphs vocabulary is.
func WithAppearance(ctx context.Context, a Appearance) context.Context {
	return context.WithValue(ctx, appearanceKey{}, a)
}

// AppearanceFrom reads the Appearance ctx carries, defaulting to NotMeasured.
func AppearanceFrom(ctx context.Context) Appearance {
	if a, ok := ctx.Value(appearanceKey{}).(Appearance); ok {
		return a
	}
	return Appearance{Variant: NotMeasured}
}
