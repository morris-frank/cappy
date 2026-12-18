package theme_test

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// Two fake regions, a list left of column 10 and a preview right of it.
const (
	fakeList    theme.Region = "list"
	fakePreview theme.Region = "preview"
)

func fakeFrame() theme.HitFunc {
	return func(x, _ int) theme.Hit {
		if x < 10 {
			return theme.Hit{Region: fakeList, Index: -1}
		}
		return theme.Hit{Region: fakePreview, Index: -1}
	}
}

// panes is a list and a viewport, each bounded, and which one has focus.
type panes struct {
	focus          theme.Region
	cursor, offset int
}

func (p *panes) router() theme.Mouse {
	clamp := func(v, delta, hi int) int { return max(0, min(v+delta, hi)) }
	return theme.Mouse{
		Focus: func(h theme.Hit) { p.focus = h.Region },
		Scroll: map[theme.Region]func(int){
			fakeList:    func(d int) { p.cursor = clamp(p.cursor, d, 3) },
			fakePreview: func(d int) { p.offset = clamp(p.offset, d, 5) },
		},
	}
}

func wheel(x int, b tea.MouseButton) tea.MouseWheelMsg {
	return tea.MouseWheelMsg{X: x, Y: 1, Button: b}
}

func TestAClickFocusesTheRegionItLandsOn(t *testing.T) {
	t.Parallel()
	p := &panes{}
	r := p.router()
	if !r.Route(fakeFrame(), tea.MouseClickMsg{X: 12, Y: 1, Button: tea.MouseLeft}) || p.focus != fakePreview {
		t.Fatalf("a click on the preview focused %q", p.focus)
	}
	r.Route(fakeFrame(), tea.MouseClickMsg{X: 2, Y: 1, Button: tea.MouseLeft})
	if p.focus != fakeList {
		t.Errorf("a click on the list focused %q", p.focus)
	}
	r.Route(fakeFrame(), tea.MouseClickMsg{X: 12, Y: 1, Button: tea.MouseRight})
	if p.focus != fakeList {
		t.Errorf("a right click moved focus to %q", p.focus)
	}
}

// A notch scrolls what is under the pointer by one, whatever has focus.
func TestAWheelScrollsTheRegionUnderThePointerWhateverHasFocus(t *testing.T) {
	t.Parallel()
	p := &panes{focus: fakeList}
	r := p.router()
	r.Route(fakeFrame(), wheel(12, tea.MouseWheelDown))
	if p.offset != 1 || p.cursor != 0 || p.focus != fakeList {
		t.Fatalf("a notch over the unfocused preview: offset %d, cursor %d, focus %q", p.offset, p.cursor, p.focus)
	}
	p.focus = fakePreview
	r.Route(fakeFrame(), wheel(2, tea.MouseWheelDown))
	if p.cursor != 1 || p.offset != 1 || p.focus != fakePreview {
		t.Errorf("a notch over the unfocused list: cursor %d, offset %d, focus %q", p.cursor, p.offset, p.focus)
	}
	r.Route(fakeFrame(), wheel(2, tea.MouseWheelUp))
	if p.cursor != 0 {
		t.Errorf("a notch up left the cursor at %d", p.cursor)
	}
	if r.Route(fakeFrame(), wheel(2, tea.MouseWheelLeft)) || p.cursor != 0 {
		t.Errorf("a sideways notch scrolled the list to %d", p.cursor)
	}
}

// Scrolling is bounded at both ends of the list and of the viewport.
func TestAWheelStopsAtEitherEnd(t *testing.T) {
	t.Parallel()
	p := &panes{}
	r := p.router()
	for range 10 {
		r.Route(fakeFrame(), wheel(2, tea.MouseWheelDown))
		r.Route(fakeFrame(), wheel(12, tea.MouseWheelDown))
	}
	if p.cursor != 3 || p.offset != 5 {
		t.Errorf("past the end: cursor %d, offset %d, want 3 and 5", p.cursor, p.offset)
	}
	for range 10 {
		r.Route(fakeFrame(), wheel(2, tea.MouseWheelUp))
		r.Route(fakeFrame(), wheel(12, tea.MouseWheelUp))
	}
	if p.cursor != 0 || p.offset != 0 {
		t.Errorf("past the top: cursor %d, offset %d", p.cursor, p.offset)
	}
}

// A region nothing scrolls takes the notch and moves nothing, and neither
// does a message that is not the mouse's.
func TestARegionWithNoScrollerMovesNothing(t *testing.T) {
	t.Parallel()
	p := &panes{}
	r := p.router()
	empty := theme.HitFunc(func(int, int) theme.Hit { return theme.Hit{Index: -1} })
	if r.Route(empty, wheel(2, tea.MouseWheelDown)) || r.Route(empty, tea.MouseClickMsg{Button: tea.MouseLeft}) {
		t.Error("a notch or a click on no region was routed")
	}
	if r.Route(fakeFrame(), tea.KeyPressMsg{Code: 'j', Text: "j"}) {
		t.Error("a key was routed")
	}
	if p.cursor != 0 || p.offset != 0 || p.focus != "" {
		t.Errorf("something moved: %+v", *p)
	}
}

// Over an open modal the wheel reaches the modal and never the content under
// its scrim, and a click on the scrim focuses nothing.
func TestAWheelOverAnOpenModalScrollsOnlyTheModal(t *testing.T) {
	t.Parallel()
	base := renderScreen(t, sampleScreen(t), 80, 24)
	x, y := find(t, base.View, "morris-frank/cappy")
	if got := base.Hit(x, y).Region; got != theme.RegionContent {
		t.Fatalf("the sample content is at %q", got)
	}
	o := theme.Overlays{Modal: &theme.Modal{Title: "Help", Body: "one\ntwo\nthree"}}
	f := o.Draw(overlayComponents(), base)

	var content, modal int
	focused := theme.Region("none")
	r := theme.Mouse{
		Focus: func(h theme.Hit) { focused = h.Region },
		Scroll: map[theme.Region]func(int){
			theme.RegionContent: func(d int) { content += d },
			theme.RegionModal:   func(d int) { modal += d },
		},
	}
	r.Route(f, tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelDown})
	r.Route(f, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if content != 0 || focused != "none" {
		t.Errorf("under the scrim: content scrolled %d, focus %q", content, focused)
	}
	r.Route(f, tea.MouseWheelMsg{X: 40, Y: 12, Button: tea.MouseWheelDown})
	if modal != 1 || content != 0 {
		t.Errorf("over the modal: modal scrolled %d, content %d", modal, content)
	}
}
