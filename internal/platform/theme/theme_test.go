package theme_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

func TestNewWriterStripsStylingForANonTerminal(t *testing.T) {
	t.Parallel()
	// A bytes.Buffer is not a terminal, so nothing written through the wrapper
	// may carry ANSI escapes. This is the property that makes every command's
	// output pipeable and every golden test readable — before the theme landed, only
	// "change preview" had it.
	var buf bytes.Buffer
	out := theme.NewWriter(&buf)

	styled := theme.Default(theme.Appearance{}).Deleted.Render("- gone.txt")
	if !strings.Contains(styled, "\x1b[") {
		t.Fatalf("expected the style itself to emit ANSI, got %q", styled)
	}

	if _, err := out.Write([]byte(styled + "\n")); err != nil {
		t.Fatalf("write: %v", err)
	}

	got := buf.String()
	if strings.Contains(got, "\x1b[") {
		t.Errorf("expected ANSI to be stripped for a non-terminal, got %q", got)
	}
	if got != "- gone.txt\n" {
		t.Errorf("expected the plain text to survive, got %q", got)
	}
}

func TestDefaultProfileDistinguishesEveryChangeKind(t *testing.T) {
	t.Parallel()
	// Rendering two different kinds identically would make the styling
	// decorative rather than informative.
	p := theme.Default(theme.Appearance{})
	rendered := map[string]string{
		"added":    p.Added.Render("x"),
		"modified": p.Modified.Render("x"),
		"deleted":  p.Deleted.Render("x"),
		"renamed":  p.Renamed.Render("x"),
	}

	seen := make(map[string]string, len(rendered))
	for kind, out := range rendered {
		if other, clash := seen[out]; clash {
			t.Errorf("%s and %s render identically (%q)", kind, other, out)
		}
		seen[out] = kind
	}
}

// TestAListingsHeadingVerbAndSummaryAreThreeTreatments is the property a help
// screen is read by: a heading, the verb under it and the line explaining that
// verb must not arrive as the same text. Weight carries the heading and colour
// carries the verb, so the distinction survives a terminal that renders one of
// the two badly — and the words survive NO_COLOR, where none of the three
// renders at all.
func TestAListingsHeadingVerbAndSummaryAreThreeTreatments(t *testing.T) {
	t.Parallel()
	p := theme.Default(theme.Appearance{})

	rendered := map[string]string{
		"heading": p.Heading.Render("sample"),
		"verb":    p.Command.Render("sample"),
		"summary": p.Muted.Render("sample"),
	}
	for name, one := range rendered {
		for other, two := range rendered {
			if name < other && one == two {
				t.Errorf("%s and %s render identically as %q", name, other, one)
			}
		}
	}
}
