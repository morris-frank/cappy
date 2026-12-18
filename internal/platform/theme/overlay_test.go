package theme_test

import (
	"bytes"
	"fmt"
	"image/color"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

func overlayComponents() theme.Components {
	return theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: theme.Dark, Source: theme.Terminal}, colorprofile.TrueColor)
}

// pushed is a stack holding texts, oldest first, and the ids it gave them.
func pushed(t *testing.T, max int, texts ...string) (theme.Toasts, []int) {
	t.Helper()
	s := theme.NewToasts(max, time.Second)
	var ids []int
	for _, text := range texts {
		var id int
		s, id, _ = s.Push(text)
		ids = append(ids, id)
	}
	return s, ids
}

func sampleOverlays(t *testing.T, row int) theme.Overlays {
	t.Helper()
	toasts, _ := pushed(t, 3, "saved", "synced")
	return theme.Overlays{
		Modal:  &theme.Modal{Title: "Remove worktree?", Body: "fences/feat-x/morris-frank/cappy\ny removes · any other key keeps it"},
		Hover:  &theme.HoverCard{Body: "branch feat/theme\n2 commits ahead", X: 2, Row: row},
		Toasts: toasts,
	}
}

func TestEveryOverlayLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	for _, w := range []int{50, 60, 80} {
		for _, h := range []int{16, 24, 40} {
			base := renderScreen(t, sampleScreen(t), w, h)
			for _, row := range []int{0, h / 2, h - 1} {
				o := sampleOverlays(t, row)
				o.Modal.Body += "\n" + strings.Repeat("a long line nobody wrapped ", 6)
				f := o.Draw(overlayComponents(), base)
				lines := strings.Split(f.View, "\n")
				if len(lines) > h {
					t.Errorf("%dx%d: %d rows", w, h, len(lines))
				}
				for _, line := range lines {
					if got := lipgloss.Width(line); got > w {
						t.Errorf("%dx%d row %d: %d cells: %q", w, h, row, got, ansi.Strip(line))
					}
				}
			}
		}
	}
}

// TestTheModalIsOverTheToastIsOverTheHoverCard: where all three overlap, the
// modal is what a click lands on, then a toast, then the hover-card, and the
// screen under the modal is scrim.
func TestTheModalIsOverTheToastIsOverTheHoverCard(t *testing.T) {
	t.Parallel()
	c := overlayComponents()
	base := renderScreen(t, sampleScreen(t), 80, 24)
	o := sampleOverlays(t, 10)

	hoverOnly := theme.Overlays{Hover: o.Hover}.Draw(c, base)
	hx, hy := find(t, hoverOnly.View, "branch feat/theme")
	if got := hoverOnly.Hit(hx, hy).Region; got != theme.RegionHover {
		t.Errorf("the hover-card hit %s", got)
	}
	toastOnly := theme.Overlays{Toasts: o.Toasts}.Draw(c, base)
	tx, ty := find(t, toastOnly.View, "synced")
	if got := toastOnly.Hit(tx, ty).Region; got != theme.RegionToast {
		t.Errorf("a toast hit %s", got)
	}

	// A toast moved onto the hover-card's row is drawn over it.
	card := *o.Hover
	card.Row, card.X = ty-1, tx-4
	both := theme.Overlays{Hover: &card, Toasts: o.Toasts}.Draw(c, base)
	if got := both.Hit(tx, ty).Region; got != theme.RegionToast {
		t.Errorf("a toast over a hover-card hit %s", got)
	}

	all := o.Draw(c, base)
	mx, my := find(t, all.View, "Remove worktree?")
	if got := all.Hit(mx, my).Region; got != theme.RegionModal {
		t.Errorf("the modal hit %s", got)
	}
	for _, at := range [][2]int{{0, 0}, {tx, ty}, {hx, hy}} {
		if got := all.Hit(at[0], at[1]).Region; got != theme.RegionScrim && got != theme.RegionModal {
			t.Errorf("under an open modal (%d,%d) hit %s", at[0], at[1], got)
		}
	}
	if strings.Contains(ansi.Strip(all.View), "synced") {
		t.Errorf("a toast was drawn over the modal's scrim:\n%s", ansi.Strip(all.View))
	}
}

func TestTheModalIsCentredBorderedAndTitled(t *testing.T) {
	t.Parallel()
	f := theme.Overlays{Modal: &theme.Modal{Title: "Help", Body: "q quit"}}.Draw(overlayComponents(), renderScreen(t, sampleScreen(t), 80, 24))
	plain := strings.Split(ansi.Strip(f.View), "\n")
	x, y := find(t, f.View, "Help")
	i := strings.Index(plain[y], "╭")
	j := strings.Index(plain[y], "╮")
	if i < 0 || j < 0 {
		t.Fatalf("the title is not in the top border: %q", plain[y])
	}
	left, right := ansi.StringWidth(plain[y][:i]), ansi.StringWidth(plain[y][:j])
	if mid := (left + right) / 2; mid < 38 || mid > 41 || x <= left {
		t.Errorf("the modal spans %d–%d, not the centre of 80", left, right)
	}
}

// TestAHoverCardSitsUnderItsRowFlipsNearTheBottomAndIsClamped.
func TestAHoverCardSitsUnderItsRowFlipsNearTheBottomAndIsClamped(t *testing.T) {
	t.Parallel()
	c := overlayComponents()
	base := renderScreen(t, sampleScreen(t), 60, 24)
	at := func(h theme.HoverCard) (int, int) {
		f := theme.Overlays{Hover: &h}.Draw(c, base)
		return find(t, f.View, "branch feat/theme")
	}
	body := "branch feat/theme\n2 commits ahead"

	if _, y := at(theme.HoverCard{Body: body, X: 4, Row: 5}); y != 6 {
		t.Errorf("a card for row 5 starts on row %d, want the row under it", y)
	}
	// Two rows of body: under row 22 it would run off a 24-row frame.
	if _, y := at(theme.HoverCard{Body: body, X: 4, Row: 22}); y >= 22 {
		t.Errorf("a card for row 22 starts on row %d, want it flipped above", y)
	}
	if x, _ := at(theme.HoverCard{Body: body, X: 58, Row: 5}); x+len("2 commits ahead") > 60 {
		t.Errorf("a card anchored at column 58 starts at %d and runs off 60", x)
	}
	if x, y := at(theme.HoverCard{Body: body, X: -9, Row: -9}); x < 0 || y < 0 {
		t.Errorf("a card anchored off the frame is at (%d,%d)", x, y)
	}
}

func TestAToastExpiresOnlyItself(t *testing.T) {
	t.Parallel()
	stack, ids := pushed(t, 3, "one", "two", "three")
	s, pass := theme.Overlays{Toasts: stack}.Update(theme.ToastExpired{ID: ids[1]})
	if pass {
		t.Error("an expiry reached the screen underneath")
	}
	var got []string
	for _, toast := range s.Toasts.Items() {
		got = append(got, toast.Text)
	}
	if strings.Join(got, ",") != "one,three" {
		t.Errorf("after expiring the second: %v", got)
	}
	s, _ = s.Update(theme.ToastExpired{ID: 999})
	if len(s.Toasts.Items()) != 2 {
		t.Errorf("an expiry nobody owns removed a toast: %v", s.Toasts.Items())
	}
}

func TestAPushedToastIsExpiredByATickCarryingItsID(t *testing.T) {
	t.Parallel()
	s := theme.NewToasts(3, time.Millisecond)
	_, id, cmd := s.Push("saved")
	if cmd == nil {
		t.Fatal("a push returned no tick")
	}
	if msg, ok := cmd().(theme.ToastExpired); !ok || msg.ID != id {
		t.Errorf("the tick carried %#v, want expiry of %d", msg, id)
	}
}

func TestTheStackHoldsAtMostNAndDropsTheOldest(t *testing.T) {
	t.Parallel()
	s, _ := pushed(t, 2, "one", "two", "three")
	items := s.Items()
	if len(items) != 2 || items[0].Text != "two" || items[1].Text != "three" {
		t.Errorf("a stack of 2 holds %v", items)
	}
}

func TestToastsStayClearOfTheHeadersStatusSlots(t *testing.T) {
	t.Parallel()
	for _, size := range screenSizes {
		base := renderScreen(t, sampleScreen(t), size[0], size[1])
		s, _ := pushed(t, 3, "one", "two", "three")
		f := theme.Overlays{Toasts: s}.Draw(overlayComponents(), base)
		_, statusY := find(t, base.View, "github failed")
		for _, text := range []string{"one", "two", "three"} {
			if x, y := find(t, f.View, text); y <= statusY+1 || f.Hit(x, y).Region != theme.RegionToast {
				t.Errorf("%v: toast %q at row %d, the status slots end on %d", size, text, y, statusY)
			}
		}
		if _, y := find(t, base.View, "github failed"); f.Hit(size[0]-1, y).Region != theme.RegionStatus {
			t.Errorf("%v: a toast covered the status badges", size)
		}
	}
}

func TestKeysPassThroughAToastAndAHoverCardAndStopAtAModal(t *testing.T) {
	t.Parallel()
	toasts, _ := pushed(t, 3, "saved")
	key := tea.KeyPressMsg{Code: 'j', Text: "j"}
	click := tea.MouseClickMsg{X: 1, Y: 1}
	open := theme.Overlays{Hover: &theme.HoverCard{Body: "x"}, Toasts: toasts}
	for _, msg := range []tea.Msg{key, click} {
		if _, pass := open.Update(msg); !pass {
			t.Errorf("%T stopped at a toast or a hover-card", msg)
		}
	}
	open.Modal = &theme.Modal{Title: "?"}
	for _, msg := range []tea.Msg{key, click} {
		if _, pass := open.Update(msg); pass {
			t.Errorf("%T reached the screen under a modal", msg)
		}
	}
	if _, pass := open.Update(tea.WindowSizeMsg{Width: 80}); !pass {
		t.Error("a resize stopped at the modal")
	}
}

// TestAToastCarriesNoErrorWords: nothing that makes a toast takes an error,
// so a failure's words — a path on this machine, a provider's reply — cannot
// arrive in one by the type.
func TestAToastCarriesNoErrorWords(t *testing.T) {
	t.Parallel()
	errType := reflect.TypeFor[error]()
	for _, typ := range []reflect.Type{reflect.TypeFor[theme.Toasts](), reflect.TypeFor[*theme.Toasts]()} {
		for i := range typ.NumMethod() {
			m := typ.Method(i)
			for j := range m.Type.NumIn() {
				if m.Type.In(j).Implements(errType) {
					t.Errorf("%s takes an error", m.Name)
				}
			}
		}
	}
	for i := range reflect.TypeFor[theme.Toast]().NumField() {
		if f := reflect.TypeFor[theme.Toast]().Field(i); f.Type.Implements(errType) {
			t.Errorf("Toast.%s is an error", f.Name)
		}
	}
}

// TestEveryOverlayIsDrawnOnItsOwnOpaqueGround: every cell an overlay covers
// carries a background, and the modal, the hover-card, the toast and the
// scrim are four grounds.
func TestEveryOverlayIsDrawnOnItsOwnOpaqueGround(t *testing.T) {
	t.Parallel()
	c := overlayComponents()
	grounds := map[theme.Region]string{}
	for _, o := range []theme.Overlays{
		{Hover: &theme.HoverCard{Body: "hover", Row: 6}},
		{Toasts: func() theme.Toasts { s, _ := pushed(t, 1, "toast"); return s }()},
		{Modal: &theme.Modal{Title: "modal", Body: "b"}},
	} {
		f := o.Draw(c, renderScreen(t, sampleScreen(t), 60, 24))
		for _, region := range []theme.Region{theme.RegionHover, theme.RegionToast, theme.RegionModal, theme.RegionScrim} {
			cells := groundsOf(f, region, 60, 24)
			if len(cells) == 0 {
				continue
			}
			for _, bg := range cells {
				if bg == nil {
					t.Fatalf("%s has a cell with no ground", region)
				}
			}
			grounds[region] = fmt.Sprint(cells[len(cells)/2].RGBA())
		}
	}
	seen := map[string]theme.Region{}
	for region, g := range grounds {
		if other, ok := seen[g]; ok {
			t.Errorf("%s and %s share the ground %s", region, other, g)
		}
		seen[g] = region
	}
	if len(grounds) != 4 {
		t.Errorf("grounds measured for %d regions, want 4: %v", len(grounds), grounds)
	}
}

// groundsOf is the background of every cell of f a click on region lands on.
func groundsOf(f theme.Frame, region theme.Region, w, h int) []color.Color {
	canvas := lipgloss.NewCanvas(w, h).Compose(lipgloss.NewCompositor(lipgloss.NewLayer(f.View)))
	var out []color.Color
	for y := range h {
		for x := range w {
			if f.Hit(x, y).Region == region {
				out = append(out, canvas.CellAt(x, y).Style.Bg)
			}
		}
	}
	return out
}

func TestNoColorAndAPipeGetNoANSIFromAnOverlay(t *testing.T) {
	for _, noColor := range []string{"", "1"} {
		t.Setenv("NO_COLOR", noColor)
		var buf bytes.Buffer
		f := sampleOverlays(t, 8).Draw(overlayComponents(), renderScreen(t, sampleScreen(t), 60, 24))
		if _, err := theme.NewWriter(&buf).Write([]byte(f.View)); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(buf.String(), "\x1b") {
			t.Errorf("NO_COLOR=%q reached a pipe styled: %q", noColor, buf.String())
		}
		if !strings.Contains(buf.String(), "Remove worktree?") {
			t.Errorf("NO_COLOR=%q: the modal's title went: %q", noColor, buf.String())
		}
	}
}
