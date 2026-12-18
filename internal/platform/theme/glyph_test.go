package theme

import (
	"context"
	"fmt"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// TestEverySourceAndFileKindIsAMarkUnderTheFontAndItsWordWithoutIt is the pair
// this vocabulary exists to keep together. A glyph asserted alone says nothing
// about what the opt-out leaves behind, and the fallback is the half an
// operator on a terminal without the font is actually reading.
func TestEverySourceAndFileKindIsAMarkUnderTheFontAndItsWordWithoutIt(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		vocabulary string
		draw       func(Glyphs, string) string
		keys       map[string]string
	}{
		{"source", Glyphs.Source, sourceGlyphs},
		{"file kind", Glyphs.FileKind, fileGlyphs},
	} {
		for key := range tt.keys {
			glyph := tt.draw(NerdFont(), key)
			if glyph == key {
				t.Errorf("%s %q under the Nerd Font = the word, want a mark", tt.vocabulary, key)
			}
			if width := ansi.StringWidth(glyph); width != 1 {
				t.Errorf("%s %q = %q, %d cells, want one", tt.vocabulary, key, glyph, width)
			}

			if word := tt.draw(PlainWords(), key); word != key {
				t.Errorf("%s %q without the font = %q, want the kind's own word", tt.vocabulary, key, word)
			}
		}
	}
}

// TestEachHarnessIsItsVendorsMarkAndItsWordWithout: an agent session is
// recognised by whose model wrote it, so each harness is drawn as that
// vendor's logo, and the opt-out still says the harness's own name.
func TestEachHarnessIsItsVendorsMarkAndItsWordWithout(t *testing.T) {
	t.Parallel()
	for harness, mark := range map[string]string{
		"claude-code": "", // nf-cod-claude
		"codex":       "", // nf-cod-openai
	} {
		if got := NerdFont().FileKind(harness); got != mark {
			t.Errorf("FileKind(%q) under the font = %q, want %q", harness, got, mark)
		}
		if got := PlainWords().FileKind(harness); got != harness {
			t.Errorf("FileKind(%q) without the font = %q, want the harness's word", harness, got)
		}
	}
}

// TestAKindWithNoMarkIsDrawnAsItsWord: a seventh source is a word nobody has
// chosen a glyph for, and the unknown mark would make it look like whichever
// other source also had none.
func TestAKindWithNoMarkIsDrawnAsItsWord(t *testing.T) {
	t.Parallel()
	const unmapped = "jamie"

	if got := NerdFont().Source(unmapped); got != unmapped {
		t.Errorf("Source(%q) = %q, want the word itself", unmapped, got)
	}
	if got := NerdFont().FileKind(unmapped); got != unmapped {
		t.Errorf("FileKind(%q) = %q, want the word itself", unmapped, got)
	}
}

// TestTheDefaultVocabularyIsTheNerdFontOne: cappy assumes the font, and the
// place that says so is this package rather than each renderer — a renderer
// that had to ask for it would one day be written without asking.
func TestTheDefaultVocabularyIsTheNerdFontOne(t *testing.T) {
	t.Parallel()
	if got := GlyphsFrom(context.Background()).Source("slack"); got == "slack" {
		t.Errorf("Source on an unresolved context = %q, want the mark", got)
	}
	if got := GlyphsFrom(WithGlyphs(context.Background(), PlainWords())).Source("slack"); got != "slack" {
		t.Errorf("Source after opting out = %q, want the word", got)
	}
}

// TestTheZeroValueDrawsWords is the other half of that default, and the one
// that keeps it honest: a Glyphs nobody resolved must not silently assert the
// font, or a renderer that forgot to be handed one would look correct.
func TestTheZeroValueDrawsWords(t *testing.T) {
	t.Parallel()
	var unresolved Glyphs
	if got := unresolved.Source("slack"); got != "slack" {
		t.Errorf("the zero Glyphs drew %q, want the word", got)
	}
}

// TestNoTwoSourcesShareAMark: two sources drawn the same are one column that
// answers for both, which is worse than the words it replaced — and it is the
// mistake a seventh entry makes by being copied from a sixth.
func TestNoTwoSourcesShareAMark(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for kind, glyph := range sourceGlyphs {
		if other, ok := seen[glyph]; ok {
			t.Errorf("%q and %q are both %q", other, kind, glyph)
		}
		seen[glyph] = kind
	}
}

// TestAMarkIsOneRuneInThePrivateUseArea is what "a Nerd Font glyph" means as
// something a test can check: an ordinary Unicode character that happened to
// be picked would render on any font and quietly stop being a font decision.
func TestAMarkIsOneRuneInThePrivateUseArea(t *testing.T) {
	t.Parallel()
	for _, vocabulary := range []map[string]string{sourceGlyphs, fileGlyphs, statusGlyphs, badgeGlyphs, bandGlyphs} {
		for kind, glyph := range vocabulary {
			runes := []rune(glyph)
			if len(runes) != 1 {
				t.Errorf("%q = %q, want one rune", kind, glyph)
				continue
			}
			if !privateUse(runes[0]) {
				t.Errorf("%q = %U, want a private-use codepoint", kind, runes[0])
			}
		}
	}
}

// TestAWordVocabularyCarriesNoPrivateUseCodepoints is the opt-out asserted as
// the thing it is for: a terminal with no Nerd Font must receive nothing it
// would draw as a replacement box.
func TestAWordVocabularyCarriesNoPrivateUseCodepoints(t *testing.T) {
	t.Parallel()
	var drawn strings.Builder
	for kind := range sourceGlyphs {
		drawn.WriteString(PlainWords().Source(kind))
	}
	for kind := range fileGlyphs {
		drawn.WriteString(PlainWords().FileKind(kind))
	}

	for _, r := range drawn.String() {
		if privateUse(r) {
			t.Errorf("the word vocabulary drew %U", r)
		}
	}
}

// privateUse covers both blocks a Nerd Font mark can sit in. The vendor logos
// are in the supplementary area rather than the basic one, which is where the
// Material Design block was added, and a check that saw only the basic area
// would read those three as ordinary characters somebody had picked.
func privateUse(r rune) bool {
	return (r >= 0xE000 && r <= 0xF8FF) || (r >= 0xF0000 && r <= 0xFFFFD)
}

// TestEverySourceIsNamedInItsOwnInk. A mark identifies a vendor and half of
// how a vendor is identified is its colour, so every source this vocabulary
// draws has one — and the four that are a brand have one nobody else wears.
func TestEverySourceIsNamedInItsOwnInk(t *testing.T) {
	t.Parallel()
	brands := []string{"teams", "onedrive", "slack", "hubspot"}

	for kind := range sourceGlyphs {
		if Brand(kind).GetForeground() == noInk.GetForeground() {
			t.Errorf("source %q is named in no ink", kind)
		}
	}

	seen := map[string]string{}
	for _, kind := range brands {
		ink := fmt.Sprint(Brand(kind).GetForeground())
		if other, ok := seen[ink]; ok {
			t.Errorf("%q and %q are both %s", other, kind, ink)
		}
		seen[ink] = kind
	}
}

// TestASourceWithNoInkIsDrawnUnstyled is the colour half of
// TestAKindWithNoMarkIsDrawnAsItsWord, and it fails the same way: a seventh
// source wearing a sixth's brand is two vendors that look like one.
func TestASourceWithNoInkIsDrawnUnstyled(t *testing.T) {
	t.Parallel()
	if got := Brand("jamie"); got.GetForeground() != noInk.GetForeground() {
		t.Errorf("Brand(\"jamie\") = %v, want the unstyled fallback", got.GetForeground())
	}
}

// noInk is what an unstyled lipgloss style answers, read from one rather than
// spelled, so the comparison survives whatever lipgloss calls "no colour".
var noInk = lipgloss.NewStyle()

// TestAStatusIsItsMarkAndItsWordUnderTheFontAndTheWordWithout: a badge keeps
// its word either way, so the mark only ever adds, and no two words share a
// mark or a column of badges would answer for two states at once.
func TestAStatusIsItsMarkAndItsWordUnderTheFontAndTheWordWithout(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for word, glyph := range statusGlyphs {
		if got := NerdFont().Status(word); got != glyph+" "+word {
			t.Errorf("Status(%q) under the font = %q, want its mark and its word", word, got)
		}
		if got := PlainWords().Status(word); got != word {
			t.Errorf("Status(%q) without the font = %q, want the word", word, got)
		}
		if ansi.StringWidth(NerdFont().Status(word)) > NerdFont().StatusWidth() {
			t.Errorf("Status(%q) is wider than StatusWidth", word)
		}
		if other, ok := seen[glyph]; ok {
			t.Errorf("%q and %q are both %q", other, word, glyph)
		}
		seen[glyph] = word
	}
}

// TestABadgeIsItsMarkAndItsLabelUnderTheFontAndTheLabelWithout: the label
// carries the target either way, so --no-glyphs loses a mark and never a
// badge.
func TestABadgeIsItsMarkAndItsLabelUnderTheFontAndTheLabelWithout(t *testing.T) {
	t.Parallel()
	for kind, glyph := range badgeGlyphs {
		if got := NerdFont().Badge(kind, "label"); got != glyph+" label" {
			t.Errorf("Badge(%q) under the font = %q, want its mark and its label", kind, got)
		}
		if got := PlainWords().Badge(kind, "label"); got != "label" {
			t.Errorf("Badge(%q) without the font = %q, want the label", kind, got)
		}
	}
}

// TestEveryTaskOriginIsAMarkUnderTheFontAndItsWordWithoutIt: each place a
// saved task can be written down is one cell under the font and its own word
// without it, and an origin nothing recorded is its own unknown mark rather
// than any recorded origin's.
func TestEveryTaskOriginIsAMarkUnderTheFontAndItsWordWithoutIt(t *testing.T) {
	t.Parallel()
	marks := map[string]string{}
	for _, origin := range []string{"terminal", "microphone", "board", "telegram", "chat-reply", "api", ""} {
		mark := NerdFont().Origin(origin)
		if width := ansi.StringWidth(mark); width != 1 {
			t.Errorf("Origin(%q) = %q, %d cells, want one", origin, mark, width)
		}
		if other, taken := marks[mark]; taken {
			t.Errorf("Origin(%q) and Origin(%q) are one mark", origin, other)
		}
		marks[mark] = origin

		want := origin
		if origin == "" {
			want = "unknown"
		}
		if word := PlainWords().Origin(origin); word != want {
			t.Errorf("Origin(%q) without the font = %q, want %q", origin, word, want)
		}
		if width := PlainWords().OriginWidth(); ansi.StringWidth(want) > width {
			t.Errorf("OriginWidth() without the font = %d, too narrow for %q", width, want)
		}
	}
	if got, want := NerdFont().Origin("api:x@y"), NerdFont().Origin("api"); got != want {
		t.Errorf("Origin(%q) = %q, want api's mark %q", "api:x@y", got, want)
	}
	if got := PlainWords().Origin("api:x@y"); got != "api" {
		t.Errorf("Origin(%q) without the font = %q, want its kind's word", "api:x@y", got)
	}
	if got := NerdFont().OriginWidth(); got != 1 {
		t.Errorf("OriginWidth() under the font = %d, want 1", got)
	}
}

func TestEveryBandIsAMarkUnderTheFontAndItsWordWithoutIt(t *testing.T) {
	t.Parallel()
	for _, word := range []string{"live", "blocked", "act", "wait", "tidy", "quiet"} {
		if got, want := NerdFont().Band(word), bandGlyphs[word]; want == "" || got != want {
			t.Errorf("NerdFont().Band(%q) = %q, want its mark %q", word, got, want)
		}
		if got := PlainWords().Band(word); got != word {
			t.Errorf("PlainWords().Band(%q) = %q, want the word", word, got)
		}
	}
}

func TestAStatusMarkIsTheMarkAloneUnderTheFontAndTheWordWithoutIt(t *testing.T) {
	t.Parallel()
	for _, word := range []string{"dirty", "unpushed", "unknown"} {
		if got, want := NerdFont().StatusMark(word), statusGlyphs[word]; want == "" || got != want {
			t.Errorf("NerdFont().StatusMark(%q) = %q, want its mark %q", word, got, want)
		}
		if got := PlainWords().StatusMark(word); got != word {
			t.Errorf("PlainWords().StatusMark(%q) = %q, want the word", word, got)
		}
	}
}
