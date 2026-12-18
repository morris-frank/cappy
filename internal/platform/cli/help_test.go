package cli

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// groupedTree is a root with two declared topics and a verb in neither, which
// is the shape every assertion below is about: the alphabetical list Cobra
// would have printed puts `serve` between `board` and `speak`, and the whole
// point of a group is that it does not.
func groupedTree() *cobra.Command {
	root := &cobra.Command{Use: "cappy-worker", Short: "the toolbox", SilenceUsage: true, SilenceErrors: true}

	for _, topic := range []struct {
		id, title string
		verbs     map[string]string
	}{
		{"workspace", "Workspace", map[string]string{"board": "draw the board", "status": "say what changed"}},
		{"speech", "Speech and text", map[string]string{"speak": "say it out loud"}},
	} {
		root.AddGroup(&cobra.Group{ID: topic.id, Title: topic.title})
		for verb, summary := range topic.verbs {
			root.AddCommand(&cobra.Command{Use: verb, Short: summary, GroupID: topic.id, RunE: func(*cobra.Command, []string) error { return nil }})
		}
	}
	root.AddCommand(&cobra.Command{Use: "stray", Short: "in no topic", RunE: func(*cobra.Command, []string) error { return nil }})
	return root
}

// TestTheHelpListsEveryVerbUnderItsTopic is the structure this renderer exists
// for: headings in the order the binary declared them, each verb under its
// own, and a verb in none listed rather than dropped.
func TestTheHelpListsEveryVerbUnderItsTopic(t *testing.T) {
	help := helpText(groupedTree())

	for _, verb := range []string{"board", "status", "speak", "stray"} {
		if !strings.Contains(help, verb) {
			t.Errorf("help = %q, want it to list %s", help, verb)
		}
	}

	var at []int
	for _, heading := range []string{"Workspace:", "Speech and text:", "Other commands:"} {
		i := strings.Index(help, heading)
		if i < 0 {
			t.Fatalf("help = %q, want the heading %q", help, heading)
		}
		at = append(at, i)
	}
	if at[0] >= at[1] || at[1] >= at[2] {
		t.Errorf("headings are at %v, want them in the order the binary declared, ungrouped last", at)
	}

	// The membership, not only the headings: a verb printed above its own
	// heading is listed in somebody else's topic.
	if i := strings.Index(help, "speak"); i < at[1] {
		t.Errorf("speak is listed at %d, before its own heading at %d", i, at[1])
	}
	if i := strings.Index(help, "stray"); i < at[2] {
		t.Errorf("stray is listed at %d, before the ungrouped heading at %d", i, at[2])
	}
}

// TestATreeWithNoTopicsGetsOneHeadingAndNotAnInventedTaxonomy: the nested
// `cappy-corpus graph` declares no groups, because its five verbs are one topic
// already. It must not be told it has "other" commands when it has no others.
func TestATreeWithNoTopicsGetsOneHeadingAndNotAnInventedTaxonomy(t *testing.T) {
	root := &cobra.Command{Use: "cappy-corpus"}
	root.AddCommand(&cobra.Command{Use: "search", Short: "read the tenant", RunE: func(*cobra.Command, []string) error { return nil }})

	help := helpText(root)
	if !strings.Contains(help, "Commands:") {
		t.Errorf("help = %q, want one plain commands heading", help)
	}
	if strings.Contains(help, "Other commands:") {
		t.Errorf("help = %q, want no 'other' heading on a tree with no groups", help)
	}
}

// TestAVerbAndItsSummaryAreTwoColumns pins the alignment theme.Fold hangs a
// long summary under. One space between them would read as a sentence, and a
// summary that folded back to the verb column reads as the next verb in the
// list.
func TestAVerbAndItsSummaryAreTwoColumns(t *testing.T) {
	help := ansi.Strip(helpText(groupedTree()))

	for _, line := range strings.Split(help, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "status ") {
			continue
		}
		gap := len(trimmed) - len(strings.TrimLeft(strings.TrimPrefix(trimmed, "status"), " "))
		if gap < helpGutter {
			t.Errorf("verb and summary are %d columns apart in %q, want at least %d", gap, line, helpGutter)
		}
		return
	}
	t.Errorf("help = %q, want a line listing status", help)
}

// TestAGroupedTreesHelpFitsTheTerminalItIsReadingOn is the width rule applied
// to the structure this change introduced: a heading, a column of verbs, and
// summaries long enough to need folding, at the three widths this repository
// lays out against.
func TestAGroupedTreesHelpFitsTheTerminalItIsReadingOn(t *testing.T) {
	for _, width := range narrowWidths {
		t.Setenv("COLUMNS", strconv.Itoa(width))

		root := groupedTree()
		root.AddGroup(&cobra.Group{ID: "long", Title: "Capture"})
		root.AddCommand(&cobra.Command{
			Use:     "subscription-add",
			Short:   "Add a Claude subscription to the rotation by copying the login on this machine",
			GroupID: "long",
			RunE:    func(*cobra.Command, []string) error { return nil },
		})

		var stdout, stderr bytes.Buffer
		Run(context.Background(), testBinary(root), []string{"--help"}, &stdout, &stderr)

		for _, stream := range []string{stdout.String(), stderr.String()} {
			for _, line := range strings.Split(stream, "\n") {
				if cells := lipgloss.Width(line); cells > width {
					t.Errorf("width %d: line is %d cells wide: %q", width, cells, line)
				}
			}
		}
	}
}

// TestTheHelpListsVerbsInTheBinarysOwnInk: the verbs are what a reader of a
// scrollback holding both tools scans, so they say which tool is listing them
// — and a tree nobody chose an ink for keeps the default verb colour rather
// than borrowing a brand.
func TestTheHelpListsVerbsInTheBinarysOwnInk(t *testing.T) {
	if help := helpText(groupedTree()); !strings.Contains(help, theme.BinaryInk("cappy-worker").Render("board")) {
		t.Errorf("help = %q, want board drawn in cappy-worker's ink", help)
	}

	root := &cobra.Command{Use: "stranger"}
	root.AddCommand(&cobra.Command{Use: "hop", Short: "hop", RunE: func(*cobra.Command, []string) error { return nil }})
	if help := helpText(root); !strings.Contains(help, theme.CLIAt("stranger", theme.Appearance{}, theme.PlainWords(), theme.TerminalProfile()).Verb("stranger", "hop")) {
		t.Errorf("help = %q, want an unbranded tree's verb in its scheme's accent text", help)
	}
}

// helpText is Help without the font, which is what every test buffer gets.
func helpText(cmd *cobra.Command) string {
	return Help(cmd, theme.CLIAt(cmd.Root().Name(), theme.Appearance{}, theme.PlainWords(), theme.TerminalProfile()))
}
