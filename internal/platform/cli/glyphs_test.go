package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// drawingTree is a tree whose one command renders a source the way a listing
// does, so what a test reads back is the vocabulary the run loop resolved
// rather than a flag variable it set.
func drawingTree() (*cobra.Command, *bytes.Buffer) {
	var stdout bytes.Buffer

	leaf := &cobra.Command{Use: "list", Short: "list"}
	leaf.RunE = func(cmd *cobra.Command, _ []string) error {
		_, err := cmd.OutOrStdout().Write([]byte(theme.GlyphsFrom(cmd.Context()).Source("slack")))
		return err
	}

	root := &cobra.Command{Use: "cappy-worker"}
	root.SilenceErrors, root.SilenceUsage = true, true
	root.AddCommand(leaf)
	root.SetOut(&stdout)
	return root, &stdout
}

// TestACommandDrawsGlyphsUnlessTheInvocationAsksForWords is the pair kept
// together at the flag rather than at the vocabulary: the default is the font
// for a command that asked for nothing, and one word on the command line is
// the whole of the opt-out.
func TestACommandDrawsGlyphsUnlessTheInvocationAsksForWords(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"by default", []string{"list"}, theme.NerdFont().Source("slack")},
		{"opted out", []string{"list", "--" + GlyphFlag}, "slack"},
		{"opted out before the verb", []string{"--" + GlyphFlag, "list"}, "slack"},
		{"opted out and back in", []string{"list", "--" + GlyphFlag + "=false"}, theme.NerdFont().Source("slack")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root, stdout := drawingTree()

			var stderr bytes.Buffer
			if code := Run(t.Context(), testBinary(root), tt.args, stdout, &stderr); code != ExitOK {
				t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
			}
			if got := stdout.String(); got != tt.want {
				t.Errorf("drew %q, want %q", got, tt.want)
			}
		})
	}
}

// TestTheOptOutIsOnEveryTreeThisPackageRuns: the flag is registered by Run and
// not by a binary, which is what makes "one flag for both Cobra trees" a
// property of the machinery rather than two lines that can drift apart.
func TestTheOptOutIsOnEveryTreeThisPackageRuns(t *testing.T) {
	root, stdout := drawingTree()

	var stderr bytes.Buffer
	Run(t.Context(), testBinary(root), []string{"list"}, stdout, &stderr)

	if root.PersistentFlags().Lookup(GlyphFlag) == nil {
		t.Fatalf("--%s is not on the tree Run drove", GlyphFlag)
	}

	// And it is inherited rather than root-only: a leaf that refused it would
	// leave the opt-out untypeable exactly where somebody reaches for it.
	if root.Commands()[0].InheritedFlags().Lookup(GlyphFlag) == nil {
		t.Errorf("--%s does not reach the leaf", GlyphFlag)
	}
}

// TestTheOptOutIsAdvertisedInHelp. An opt-out nobody can find is an opt-out
// nobody has: the reader looking for it has a column of replacement boxes in
// front of them and no reason to guess a flag name.
func TestTheOptOutIsAdvertisedInHelp(t *testing.T) {
	root, stdout := drawingTree()

	var stderr bytes.Buffer
	Run(t.Context(), testBinary(root), []string{"--help"}, stdout, &stderr)

	if !strings.Contains(stdout.String(), "--"+GlyphFlag) {
		t.Errorf("help = %q, want it to name --%s", stdout.String(), GlyphFlag)
	}
}

// TestAnUnknownFlagDoesNotCostTheOptOut. The pass that resolves the vocabulary
// sees the whole invocation and knows one flag of it; every other flag belongs
// to a command this package has never heard of, and a pass that refused them
// would drop the opt-out on every real invocation.
func TestAnUnknownFlagDoesNotCostTheOptOut(t *testing.T) {
	got := glyphsFor([]string{"conversations", "--query", "trial", "--" + GlyphFlag}, runtime.Workstation)

	if drawn := got.Source("slack"); drawn != "slack" {
		t.Errorf("drew %q beside an unknown flag, want the opt-out honoured", drawn)
	}
}

// TestAHostedProfileDrawsWordsAndNoBanner: a Job or a Daemon writes for a log
// pipeline, so it draws words without the flag and no banner, and a
// Workstation still draws both.
func TestAHostedProfileDrawsWordsAndNoBanner(t *testing.T) {
	for _, profile := range []runtime.Profile{runtime.Workstation, runtime.Job, runtime.Daemon} {
		t.Run(profile.String(), func(t *testing.T) {
			t.Setenv(runtime.EnvProfile, profile.String())
			root, stdout := drawingTree()
			b := testBinary(root)

			var stderr bytes.Buffer
			if code := Run(t.Context(), b, []string{"list"}, stdout, &stderr); code != ExitOK {
				t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
			}
			hosted := profile != runtime.Workstation
			if got, words := stdout.String(), stdout.String() == "slack"; words != hosted {
				t.Errorf("drew %q under %s", got, profile)
			}
			if banner := strings.Contains(stderr.String(), b.Title); banner == hosted {
				t.Errorf("stderr under %s = %q, banner drawn = %t", profile, stderr.String(), banner)
			}
		})
	}
}
