// Package osascript posts a notification by running `osascript`'s
// `display notification`.
//
// It shells out, and the gap is the one AGENTS.md asks for at the line:
// **UserNotifications will not serve an unbundled process.** Its notification
// centre is per bundle, and a bare executable has no Info.plist and no bundle
// identifier, so `UNUserNotificationCenter currentNotificationCenter` raises
// rather than asking for permission. Cappy.app closes the gap, and the
// usernotifications adapter posts natively there; this is its fallback for a
// cappy run outside the bundle or built without cgo. The deprecated
// NSUserNotificationCenter has the same requirement.
//
// What shelling out costs: macOS attributes every card to Script Editor, so
// the permission an operator grants or withholds is Script Editor's in System
// Settings, clicking a card opens Script Editor, and **a withheld permission
// is invisible here** — osascript exits 0 and the card is simply not shown.
// The words cross a pipe to a process that draws them on a screen they were
// going to be drawn on anyway.
//
// The words are passed as arguments and never spliced into the script, so
// nothing an agent printed can become AppleScript.
package osascript

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"

	"github.com/morris-frank/cappy/internal/surface/notification/app"
)

// ErrUnavailable is a host with no notification centre to post to: not macOS,
// or no osascript on the path.
var ErrUnavailable = errors.New("osascript: no macOS notification centre on this host")

// script reads the card from argv: body, title, subtitle.
var script = []string{
	"-e", "on run argv",
	"-e", "display notification (item 1 of argv) with title (item 2 of argv) subtitle (item 3 of argv)",
	"-e", "end run",
}

// Poster runs the osascript at Path.
type Poster struct {
	Path string
}

// New finds osascript, or answers ErrUnavailable.
func New() (*Poster, error) {
	if runtime.GOOS != "darwin" {
		return nil, ErrUnavailable
	}
	path, err := exec.LookPath("osascript")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return &Poster{Path: path}, nil
}

var _ app.Poster = (*Poster)(nil)

// Post displays c. "--" ends osascript's options, so a body starting with a
// dash is a word and not a flag.
func (p *Poster) Post(ctx context.Context, c app.Card) error {
	args := append(append([]string{}, script...), "--", c.Body, c.Title, c.Subtitle)
	if out, err := exec.CommandContext(ctx, p.Path, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("osascript: %w: %s", err, out)
	}
	return nil
}
