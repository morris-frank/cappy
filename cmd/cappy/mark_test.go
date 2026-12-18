package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/banner"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

func TestEveryBoardMarkFrameIsTheMarksHeight(t *testing.T) {
	loop := boardMark(theme.Dark)
	if loop.Len() != 25 {
		t.Errorf("the idle is %d steps, want the toml's 25", loop.Len())
	}
	for i := range loop.Len() {
		if got := len(loop.Frame(i)); got != loop.Height() {
			t.Errorf("frame %d is %d rows, want %d", i, got, loop.Height())
		}
	}
}

// The banner draws the top hat white, its eyes rimmed in obsidian, and the
// brim and the name beside it in cappy's azure brand; on a light ground the
// cap is theme's darker one, since white would vanish into it.
func TestTheBannerIsTheTopHatInItsWhite(t *testing.T) {
	still := banner.Block(theme.CLIAt("cappy", theme.Appearance{}, theme.PlainWords(), theme.TerminalProfile()), "cappy", mark, "cappy", "", "", 0)
	if !strings.Contains(still, "38;2;228;230;227m") {
		t.Errorf("no cap in #E4E6E3: %q", still)
	}
	if !strings.Contains(still, "38;2;41;51;46") {
		t.Errorf("no eye rim in obsidian #29332E: %q", still)
	}
	if !strings.Contains(still, "38;2;41;152;237m▀") || !strings.Contains(still, "38;2;41;152;237mcappy") {
		t.Errorf("the brim and the name are not in cat-azure #2998ED: %q", still)
	}

	light := banner.Block(theme.CLIAt("cappy", theme.Appearance{Variant: theme.Light}, theme.PlainWords(), theme.TerminalProfile()), "cappy", mark, "cappy", "", "", 0)
	r, g, b, _ := theme.MarkColoursIn("cappy", theme.Light).Tones['m'].RGBA()
	if want := fmt.Sprintf("38;2;%d;%d;%dm", r>>8, g>>8, b>>8); !strings.Contains(light, want) || strings.Contains(light, "38;2;228;230;227m") {
		t.Errorf("a light ground's cap is not theme's light one (%s): %q", want, light)
	}
}
