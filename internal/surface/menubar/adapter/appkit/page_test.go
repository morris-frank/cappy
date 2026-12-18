package appkit

import (
	"strings"
	"testing"
)

// The page is one self-contained document: its style, icons and script
// inlined, nothing fetched from disk or the network.
func TestThePageIsSelfContained(t *testing.T) {
	p := page()
	for _, hole := range []string{"/*STYLE*/", "/*ICONS*/", "/*GLYPHS*/", "/*SCRIPT*/"} {
		if strings.Contains(p, hole) {
			t.Errorf("page still holds %s", hole)
		}
	}
	for _, want := range []string{"window.CAPPY_ICONS = {", `"claude":"data:image/png;base64,`, "window.CAPPY_GLYPHS = {", `"terminal":"\u003csvg`, "window.cappy = {", ".card .value"} {
		if !strings.Contains(p, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	for _, far := range []string{"http://", "https://", "src=\"/", "href=\""} {
		if strings.Contains(p, far) {
			t.Errorf("page reaches out with %q", far)
		}
	}
}

// The capture switch is a segmented choice of one mode, never tabs (the
// operator's "no tabs").
func TestTheCaptureSwitchIsARadioGroupNotTabs(t *testing.T) {
	p := page()
	for _, tab := range []string{`role="tab`, `"tab"`, "aria-selected"} {
		if strings.Contains(p, tab) {
			t.Errorf("page marks the capture switch up with %s", tab)
		}
	}
	for _, want := range []string{`role="radiogroup"`, `role="radio"`, "aria-checked"} {
		if !strings.Contains(p, want) {
			t.Errorf("page lacks %s", want)
		}
	}
}

// The capture bar has no submit button: Enter submits (round two).
func TestTheCaptureBarHasNoSubmitButton(t *testing.T) {
	if p := page(); strings.Contains(p, `type="submit"`) {
		t.Error("the capture bar still draws a submit button")
	}
}
