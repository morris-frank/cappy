package main

import (
	"fmt"
	"image/color"

	"github.com/morris-frank/cappy/internal/platform/banner"
	"github.com/morris-frank/cappy/internal/platform/theme"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// capFrames is the one mascot's drawing, which every binary shares.
var capFrames = banner.CappyFrames

// capSequence is the toml's idle: mostly holding still, so it reads as alive
// and not busy.
var capSequence = []int{0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 2, 2, 2, 2, 2, 0, 0, 0, 1, 0}

// mark is the command banner's: the glance, still.
var mark = banner.Cappy

// boardMark is the toml's idle loop for the launch board's header on v's
// ground, which reads only its frames: the board repaints the whole screen
// itself.
func boardMark(v theme.Variant) *theme.MarkLoop {
	colours := theme.MarkColoursIn("cappy", v)
	frames := make([]theme.MarkFrame, 0, len(capSequence))
	for _, f := range capSequence {
		frames = append(frames, theme.PixelFrame(capFrames[f], colours.Tones))
	}
	loop, err := theme.NewMarkLoop(frames, nil, colours.Default)
	if err != nil {
		// Literal frames of one height: a failure is an edit to this file,
		// caught by TestEveryBoardMarkFrameIsTheMarksHeight.
		panic(err)
	}
	return loop
}

// deskMascot is the menu bar's icon: the glance in colour, its idle loop at
// the toml's 4 fps, the half lid (frame 2) held while a question waits, each
// tone as the theme draws it on a light and on a dark bar.
var deskMascot = func() menubar.Mascot {
	hex := func(v theme.Variant) map[byte]string {
		out := map[byte]string{}
		for b, c := range theme.MarkColoursIn("cappy", v).Tones {
			r, g, bl, _ := color.RGBAModel.Convert(c).RGBA()
			out[b] = fmt.Sprintf("#%02X%02X%02X", r>>8, g>>8, bl>>8)
		}
		return out
	}
	return menubar.Mascot{Frames: capFrames, Sequence: capSequence, FPS: 4, Asking: 2, Light: hex(theme.Light), Dark: hex(theme.Dark)}
}()
