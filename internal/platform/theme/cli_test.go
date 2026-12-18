package theme_test

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// TestACLIIsSeededByItsBinary: cappy-worker's lines and cappy-corpus's grow from
// two seeds, and a binary nobody seeded grows from Lime's.
func TestACLIIsSeededByItsBinary(t *testing.T) {
	t.Setenv("COLORTERM", "truecolor")
	draw := func(binary string) string {
		return theme.CLIAt(binary, theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor).Meter(1, true).View
	}
	if draw("cappy-worker") == draw("cappy-corpus") {
		t.Error("cappy-worker and cappy-corpus draw one meter, want each in its own seed's accent")
	}
	lime := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{}, colorprofile.TrueColor).Meter(1, true).View
	if got := draw("stranger"); got != lime {
		t.Errorf("an unseeded binary drew %q, want Lime's %q", got, lime)
	}
}

// TestACLIDrawsNoGlyphToAPipe: a line piped into grep is read for its words,
// whatever the font the invocation asked for.
func TestACLIDrawsNoGlyphToAPipe(t *testing.T) {
	t.Parallel()
	ctx := theme.WithGlyphs(context.Background(), theme.NerdFont())
	var buf bytes.Buffer
	c := theme.CLI(ctx, "cappy-worker", &buf)
	if got := ansi.Strip(c.Result("cappy-worker", "wrote", "out.wav")); got != "cappy-worker: wrote out.wav" {
		t.Errorf("Result to a pipe = %q, want the words alone", got)
	}
}

// TestEveryCLILineReadsWithColourStripped pins the words each line leaves in
// a captured stream.
func TestEveryCLILineReadsWithColourStripped(t *testing.T) {
	t.Parallel()
	c := theme.CLIAt("cappy-worker", theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor)
	for name, tc := range map[string]struct{ got, want string }{
		"result":  {c.Result("cappy-worker", "wrote", "a.md"), "cappy-worker: wrote a.md"},
		"note":    {c.Note("cappy-worker", "nothing is scheduled"), "cappy-worker: nothing is scheduled"},
		"caution": {c.Caution("cappy-worker", "3 stale"), "cappy-worker: 3 stale"},
		"failure": {c.Failure("cappy-worker", "boom"), "cappy-worker: boom"},
		"funnel": {
			c.Funnel("cappy-corpus", []theme.Count{{N: "2", Label: "accounts"}, {N: "0", Label: "fetched"}}, "(1 accounts failed)"),
			"cappy-corpus: 2 accounts > 0 fetched (1 accounts failed)",
		},
		"heading": {c.Heading("rotation"), "rotation"},
		"muted":   {c.Muted("idle"), "idle"},
	} {
		if s := plain(tc.got); s != tc.want {
			t.Errorf("%s = %q, want %q", name, s, tc.want)
		}
	}
}

// TestACautionIsNotAResult: the three kinds of line are told apart by their
// ink as well as by their words.
func TestACautionIsNotAResult(t *testing.T) {
	t.Parallel()
	c := theme.CLIAt("cappy-worker", theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor)
	if c.Caution("cappy-worker", "x") == c.Note("cappy-worker", "x") || c.Caution("cappy-worker", "x") == c.Result("cappy-worker", "x", "") {
		t.Error("a caution draws like a note or a result, want its own ink")
	}
}

// TestPaddedAndTSVRecordsAreOneRenderer: the same rows padded line up by
// cells whatever the styling, and as TSV carry no styling and one record per
// line, a tab between fields.
func TestPaddedAndTSVRecordsAreOneRenderer(t *testing.T) {
	t.Parallel()
	c := theme.CLIAt("cappy-worker", theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor)
	rows := [][]theme.Cell{
		{{Text: "mario"}, {Text: "main", Tone: theme.CellMuted}, {Text: "12s", Right: true}, {Text: "clean"}},
		{{Text: "platform-wide"}, {Text: "feat/x"}, {Text: "3m20s", Right: true}, {Text: "2 ahead", Tone: theme.CellWarning}},
	}
	padded := c.Records(rows, false)
	want := []string{
		"mario          main      12s  clean",
		"platform-wide  feat/x  3m20s  2 ahead",
	}
	for i := range want {
		if got := plain(padded[i]); got != want[i] {
			t.Errorf("padded[%d] = %q, want %q", i, got, want[i])
		}
	}
	if padded[0] == plain(padded[0]) {
		t.Error("a padded record carries no styling, want its tones")
	}
	tsv := c.Records(rows, true)
	for i, wantTSV := range []string{"mario\tmain\t12s\tclean", "platform-wide\tfeat/x\t3m20s\t2 ahead"} {
		if tsv[i] != wantTSV {
			t.Errorf("tsv[%d] = %q, want %q unstyled", i, tsv[i], wantTSV)
		}
	}
}

// TestARecordsViewIsDrawnPaddedAndItsTextTabbed: a cell drawn by another
// component — a meter, a source's mark — is laid out by its cells, and TSV
// takes its words.
func TestARecordsViewIsDrawnPaddedAndItsTextTabbed(t *testing.T) {
	t.Parallel()
	c := theme.CLIAt("cappy-worker", theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor)
	m := c.Meter(0.5, true)
	rows := [][]theme.Cell{{{Text: "a"}, {Text: "50%", View: m.View}, {Text: "x"}}}
	if got := plain(c.Records(rows, false)[0]); got != "a  "+plain(m.View)+"  x" {
		t.Errorf("padded = %q", got)
	}
	if got := c.Records(rows, true)[0]; got != "a\t50%\tx" {
		t.Errorf("tsv = %q, want the cell's text", got)
	}
}

func plain(s string) string {
	var buf bytes.Buffer
	_, _ = io.WriteString(theme.NewPlainWriter(&buf), s)
	return strings.TrimRight(buf.String(), " ")
}
