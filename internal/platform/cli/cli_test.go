package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/platform/banner"

	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// TestExitCodeTableIsTheInteractionContract is the contract's table asserted
// once, where the table now lives. AGENTS.md states these numbers; a change
// here is a change to the contract and not a refactor.
//
// Each binary still owes the *walk* that proves its own tree returns them —
// see any cmd/*/interaction_test.go — which is the half that cannot be shared,
// because nothing can reach into a `main` package.
func TestExitCodeTableIsTheInteractionContract(t *testing.T) {
	for _, tt := range []struct {
		name string
		got  int
		want int
	}{
		{"ok", ExitOK, 0},
		{"capability failure", ExitCapabilityFailure, 1},
		{"invalid invocation", ExitInvalidInvocation, 2},
		{"user declined", ExitUserDeclined, 3},
		{"dependency unavailable", ExitDependencyUnavailable, 4},
		{"conflict", ExitConflict, 5},
		{"interrupted", ExitInterrupted, 130},
	} {
		if tt.got != tt.want {
			t.Errorf("%s = %d, want %d", tt.name, tt.got, tt.want)
		}
	}
}

// TestBannerNamesTheFullCommandPath: "cappy-worker · leaf" cues nothing once two
// parents share a child. No shipped command nests today, so the nesting is
// built here rather than borrowed from one — the rule outlives whichever
// command happens to have subcommands.
func TestBannerNamesTheFullCommandPath(t *testing.T) {
	root := &cobra.Command{Use: "cappy-worker"}
	parent := &cobra.Command{Use: "parent"}
	leaf := &cobra.Command{Use: "leaf"}
	parent.AddCommand(leaf)
	root.AddCommand(parent)

	var stderr bytes.Buffer
	printBanner(context.Background(), &stderr, root, leaf, []string{"parent", "leaf"}, testBinary(root))

	if !strings.Contains(stderr.String(), "The worker · parent leaf") {
		t.Errorf("stderr = %q, want the full command path in the banner", stderr.String())
	}
}

// TestABareInvocationGetsTheBannerToo pins the case that used to print
// nothing. Root help names the binary in prose, in the middle of a paragraph,
// which is not what somebody typing a half-remembered name is looking for — so
// the call that most needs a title was the only one without one. The command
// path is empty here and the title stands alone.
func TestABareInvocationGetsTheBannerToo(t *testing.T) {
	root := &cobra.Command{Use: "cappy-worker"}

	var stderr bytes.Buffer
	printBanner(context.Background(), &stderr, root, root, nil, testBinary(root))

	got := stderr.String()
	if !strings.Contains(got, "The worker") {
		t.Errorf("stderr = %q, want the binary's title", got)
	}
	if strings.Contains(got, "·") {
		t.Errorf("stderr = %q, want no command path for a bare invocation", got)
	}
}

// testBinary is the two banner fields printBanner reads, with a mark of the
// shape a real one has.
func testBinary(root *cobra.Command) Binary {
	return Binary{
		Name:    "cappy-worker",
		Title:   "The worker",
		Tagline: "a tagline",
		Root:    root,
		Mark: banner.Mask{
			Rows: []string{
				".....h.h....",
				"...hhhhhh...",
				"..hhmhmhh...",
				"...hmmmhs...",
				"...mmmmm....",
				"..mmmmmmm...",
				".mmmmmmmmm..",
			},
			Highlight: lipgloss.Color("#F4ECE2"),
			Mid:       lipgloss.Color("#44A6BD"),
			Shadow:    lipgloss.Color("#B48240"),
		},
	}
}

func TestMissingCredentialIsADependencyFailure(t *testing.T) {
	// A missing key means cappy never got to try. Exit 1 would say "check your
	// input or the provider"; 4 says "check your configuration".
	err := secrets.ErrNotFound
	if got := exitCodeFor(t.Context(), err); got != ExitDependencyUnavailable {
		t.Errorf("exitCodeFor(ErrNotFound) = %d, want %d", got, ExitDependencyUnavailable)
	}

	wrapped := errors.New("speak: " + err.Error())
	if got := exitCodeFor(t.Context(), wrapped); got == ExitDependencyUnavailable {
		t.Error("a lookalike error that does not wrap ErrNotFound must not be mistaken for it")
	}
}

// TestAMissingExecutableIsADependencyFailure: an executable that is not on
// PATH is the same shape as a credential cappy cannot find — it never got to
// try. Classifying it here is the floor for every root, rather than five
// adapters each remembering to say 4.
func TestAMissingExecutableIsADependencyFailure(t *testing.T) {
	wrapped := fmt.Errorf("run gh: %w", exec.ErrNotFound)
	if got := exitCodeFor(t.Context(), wrapped); got != ExitDependencyUnavailable {
		t.Errorf("exitCodeFor(wrapped exec.ErrNotFound) = %d, want %d", got, ExitDependencyUnavailable)
	}

	lookalike := errors.New("gh: " + exec.ErrNotFound.Error())
	if got := exitCodeFor(t.Context(), lookalike); got == ExitDependencyUnavailable {
		t.Error("a lookalike error that does not wrap exec.ErrNotFound must not be mistaken for it")
	}
}

// TestAnInterruptDistinguishesItselfFromASelfCancellation is why exitCodeFor
// consults ctx and not only the error: a command that cancels its own context
// internally has not been interrupted by anybody.
func TestAnInterruptDistinguishesItselfFromASelfCancellation(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	if got := exitCodeFor(cancelled, context.Canceled); got != ExitInterrupted {
		t.Errorf("a cancelled root context with context.Canceled = %d, want %d", got, ExitInterrupted)
	}
	if got := exitCodeFor(t.Context(), context.Canceled); got != ExitCapabilityFailure {
		t.Errorf("a live root context with context.Canceled = %d, want %d", got, ExitCapabilityFailure)
	}
}

// TestCobraStillProducesTheInvocationErrorsWeMatch guards a text match.
// isCobraInvocationError matches on message text because Cobra offers no typed
// error. If an upstream rewording ever breaks that match, the exit code would
// silently downgrade from 2 to 1 — so assert the shapes here rather than
// discovering it from a user.
//
// It sits in this package rather than beside one command tree because what it
// asserts is a fact about Cobra, and it now covers every binary that matches
// on it. The tree is built here for the same reason: the shapes are Cobra's,
// not any binary's.
func TestCobraStillProducesTheInvocationErrorsWeMatch(t *testing.T) {
	newRoot := func() *cobra.Command {
		root := &cobra.Command{Use: "cappy-worker", SilenceUsage: true, SilenceErrors: true}
		leaf := &cobra.Command{Use: "status", Args: NoArgs(), RunE: func(*cobra.Command, []string) error { return nil }}
		root.AddCommand(leaf)
		grouped := &cobra.Command{Use: "install", Args: NoArgs(), RunE: func(*cobra.Command, []string) error { return nil }}
		for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
			grouped.Flags().Bool(name, false, "")
		}
		grouped.MarkFlagsMutuallyExclusive("a", "b")
		grouped.MarkFlagsRequiredTogether("c", "d")
		grouped.MarkFlagsOneRequired("e", "f")
		root.AddCommand(grouped)
		return root
	}

	for _, tt := range []struct {
		name string
		args []string
	}{
		{"unknown command", []string{"nosuchcommand"}},
		{"unknown flag", []string{"status", "--nonexistent"}},
		{"unknown shorthand flag", []string{"status", "-Z"}},
		{"flag needs an argument", []string{"status", "--help="}},
		{"mutually exclusive flags", []string{"install", "--e", "--a", "--b"}},
		{"flags required together", []string{"install", "--e", "--c"}},
		{"one of the flags required", []string{"install"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := newRoot()
			root.SetArgs(tt.args)
			root.SetOut(&bytes.Buffer{})
			root.SetErr(&bytes.Buffer{})

			err := root.ExecuteContext(t.Context())
			if err == nil {
				t.Fatalf("%v produced no error; the interaction contract assumes it does", tt.args)
			}
			if !isCobraInvocationError(err) {
				t.Errorf("isCobraInvocationError(%q) = false; the exit code would silently be 1 instead of 2", err)
			}
		})
	}
}

// TestArityHelpersKeepTheirWording is the reason the helpers exist: four
// copy-pasted arity closures had already drifted in wording, and an operator
// reading two different sentences for one rule cannot tell which is the rule.
func TestArityHelpersKeepTheirWording(t *testing.T) {
	cmd := &cobra.Command{Use: "status"}

	for _, tt := range []struct {
		name string
		args cobra.PositionalArgs
		give []string
		want string
	}{
		{"no arguments", NoArgs(), []string{"extra"}, "status accepts no arguments"},
		{"exactly one, none given", ExactlyOneArg("path"), nil, "status requires exactly one <path> argument"},
		{"exactly one, two given", ExactlyOneArg("path"), []string{"a", "b"}, "status requires exactly one <path> argument"},
		{"exactly one, empty given", ExactlyOneArg("path"), []string{""}, "status requires exactly one <path> argument"},
		{"exactly two, one given", ExactlyTwoArgs("<task> <url>"), []string{"a"}, "status requires exactly two arguments, <task> <url>"},
		{"exactly two, empty given", ExactlyTwoArgs("<task> <url>"), []string{"a", ""}, "status requires exactly two arguments, <task> <url>"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.args(cmd, tt.give)
			if err == nil {
				t.Fatalf("%v was accepted; an arity refusal is the contract's exit 2", tt.give)
			}
			if err.Error() != tt.want {
				t.Errorf("message = %q, want %q", err.Error(), tt.want)
			}

			var exitErr *ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("error %q is a plain error, so it would exit 1 without usage", err)
			}
			if exitErr.Code() != ExitInvalidInvocation {
				t.Errorf("code = %d, want %d", exitErr.Code(), ExitInvalidInvocation)
			}
			if exitErr.usage != cmd {
				t.Error("the refusal carries no command, so no usage would follow it")
			}
		})
	}
}

func TestArityHelpersAcceptValidInvocations(t *testing.T) {
	cmd := &cobra.Command{Use: "status"}

	if err := NoArgs()(cmd, nil); err != nil {
		t.Errorf("NoArgs refused no arguments: %v", err)
	}
	if err := ExactlyOneArg("path")(cmd, []string{"one"}); err != nil {
		t.Errorf("ExactlyOneArg refused one argument: %v", err)
	}
	if err := ExactlyTwoArgs("<a> <b>")(cmd, []string{"one", "two"}); err != nil {
		t.Errorf("ExactlyTwoArgs refused two arguments: %v", err)
	}
}

// TestExitCodeAgreesWithReport pins the two classifiers together. ExitCode
// exists so a test can ask for a code without capturing output, which is only
// safe while it answers exactly what report answers.
func TestExitCodeAgreesWithReport(t *testing.T) {
	cmd := &cobra.Command{Use: "status", Short: "status"}

	for _, tt := range []struct {
		name string
		err  error
	}{
		{"an exit error", NewExitError(ExitConflict, errors.New("would clobber"))},
		{"an arity refusal", InvalidInvocation(cmd, "status accepts no arguments")},
		{"a cobra parse failure", errors.New("unknown flag: --nope")},
		{"a missing credential", secrets.ErrNotFound},
		{"a missing executable", fmt.Errorf("run gh: %w", exec.ErrNotFound)},
		{"a plain failure", errors.New("the vendor said no")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			reported := report(t.Context(), &stderr, "cappy-worker", cmd, tt.err)

			if got := ExitCode(t.Context(), tt.err); got != reported {
				t.Errorf("ExitCode = %d, report = %d; they must not disagree", got, reported)
			}
			if stderr.Len() == 0 {
				t.Error("report printed nothing; a command's error is printed exactly once, here")
			}
		})
	}
}

// TestExitCodeOfNoErrorIsOK: a command that succeeded, where a test expected
// it to fail, is exit 0 to compare against, not a panic in the classifier.
func TestExitCodeOfNoErrorIsOK(t *testing.T) {
	if got := ExitCode(t.Context(), nil); got != ExitOK {
		t.Errorf("ExitCode(nil) = %d, want %d", got, ExitOK)
	}
}

type remedied struct{ error }

func (remedied) Remedy() string  { return "gcloud auth application-default login" }
func (r remedied) Unwrap() error { return r.error }

// TestReportPrintsOnlyTheRemedy: a failure whose fix is one command prints that
// command, not the failure, and keeps its exit code.
func TestReportPrintsOnlyTheRemedy(t *testing.T) {
	err := fmt.Errorf("cloud run: %w", remedied{fmt.Errorf("refused: %w", secrets.ErrNotFound)})
	var stderr bytes.Buffer
	code := report(t.Context(), &stderr, "cappy-corpus", &cobra.Command{Use: "sweep"}, err)

	if got := stderr.String(); got != "\n gcloud auth application-default login\n" {
		t.Errorf("stderr = %q, want only the remedy", got)
	}
	if code != ExitDependencyUnavailable || ExitCode(t.Context(), err) != code {
		t.Errorf("exit = %d, want %d from both classifiers", code, ExitDependencyUnavailable)
	}
}

// TestOperationCmdReadsTheCatalogueForItsOwnSurface is the property that keeps
// two binaries from describing one operation two ways: the verb, the summary
// and the arity all come from the catalogue row, on the surface the caller
// passes.
func TestOperationCmdReadsTheCatalogueForItsOwnSurface(t *testing.T) {
	for _, surface := range console.Surfaces() {
		ops := console.Default().For(surface)
		if len(ops) == 0 {
			continue
		}
		op := ops[0]

		cmd := OperationCmd(surface, "cappy-worker", op.Name)

		if want := op.Leaf(surface); !strings.HasPrefix(cmd.Use, want) {
			t.Errorf("%s: Use = %q, want it to start with the catalogued verb's leaf %q", surface, cmd.Use, want)
		}
		if cmd.Short != op.Summary {
			t.Errorf("%s: Short = %q, want the catalogued summary %q", surface, cmd.Short, op.Summary)
		}
		if cmd.Args == nil {
			t.Errorf("%s: %q has no arity helper, so it would accept whatever it is handed", surface, op.Name)
		}
	}
}

// TestOperationCmdNamesTheBinaryItPanicsFor: the two panics are the only place
// a shared builder cannot name a binary for themselves.
func TestOperationCmdNamesTheBinaryItPanicsFor(t *testing.T) {
	defer func() {
		got, ok := recover().(string)
		if !ok {
			t.Fatal("an uncatalogued operation did not panic; it would register a command instead")
		}
		if !strings.HasPrefix(got, "noteblock: ") {
			t.Errorf("panic = %q, want it to name the binary that asked", got)
		}
	}()

	OperationCmd(console.SurfaceWorker, "noteblock", "no-such-operation")
}

// TestACommandThatDrawsItsOwnScreenGetsNoBanner pins the opt-out. `cappy-worker
// status` takes the alternate screen over, so a banner printed first is drawn
// into the buffer the board replaces and is what the operator is left looking
// at when they quit it. The annotation is read before dispatch, because that is
// the only point at which anything is known about the invocation.
func TestACommandThatDrawsItsOwnScreenGetsNoBanner(t *testing.T) {
	root := &cobra.Command{Use: "cappy-worker"}
	board := &cobra.Command{
		Use:         "status",
		Annotations: map[string]string{AnnotationBanner: BannerNone},
	}
	root.AddCommand(board)

	var stderr bytes.Buffer
	printBanner(context.Background(), &stderr, root, board, []string{"status"}, testBinary(root))

	if got := stderr.String(); got != "" {
		t.Errorf("stderr = %q, want nothing above a command that draws its own screen", got)
	}

	// The opt-out is the command's, not the tree's: its siblings are unchanged.
	var other bytes.Buffer
	sibling := &cobra.Command{Use: "runs"}
	root.AddCommand(sibling)
	printBanner(context.Background(), &other, root, sibling, []string{"runs"}, testBinary(root))

	if !strings.Contains(other.String(), "The worker · runs") {
		t.Errorf("stderr = %q, want the banner above a command that did not opt out", other.String())
	}
}

// narrowWidths are the three this repository lays out against: 50 is the pane
// somebody has split twice and the floor cappy must be acceptable at, 60 is the
// width it must be readable at, and 80 is what a terminal opens at.
var narrowWidths = []int{50, 60, 80}

// TestEveryStreamFitsTheTerminalItIsReadingOn drives a whole tree — banner,
// help, an error with its usage, and a long summary Cobra would otherwise emit
// at whatever width the longest one happens to be — and asks the only question
// a narrow terminal asks: does any line run off the right-hand edge.
//
// It measures cells rather than bytes, because the mark and a summary in
// Japanese are both several bytes per column, and it drives Run rather than the
// helpers underneath so that a future stream nobody folded fails here.
func TestEveryStreamFitsTheTerminalItIsReadingOn(t *testing.T) {
	for _, width := range narrowWidths {
		t.Setenv("COLUMNS", strconv.Itoa(width))

		for _, invocation := range [][]string{
			nil,
			{"--help"},
			{"sweep", "--help"},
			{"sweep", "one", "two"},
			{"nosuchcommand"},
		} {
			root := &cobra.Command{
				Use:           "cappy-worker",
				Short:         "the workspace board, speech, the endpoint prices, and the daemon",
				SilenceUsage:  true,
				SilenceErrors: true,
			}
			sweep := &cobra.Command{
				Use:   "sweep <path>",
				Short: "Sweep every source this tenant has, in turn, and take custody of what comes back",
				RunE:  func(*cobra.Command, []string) error { return nil },
			}
			sweep.Args = ExactlyOneArg("path")
			root.AddCommand(sweep)

			var stdout, stderr bytes.Buffer
			Run(context.Background(), testBinary(root), invocation, &stdout, &stderr)

			for _, stream := range []string{stdout.String(), stderr.String()} {
				for _, line := range strings.Split(stream, "\n") {
					if cells := lipgloss.Width(line); cells > width {
						t.Errorf("width %d, %v: line is %d cells wide: %q", width, invocation, cells, line)
					}
				}
			}
		}
	}
}

// TestAnInvocationStartsAtTheTopOfACleanScreen pins the clear: every tree this
// package runs starts where the operator is looking rather than under whatever
// the last command left on the screen.
func TestAnInvocationStartsAtTheTopOfACleanScreen(t *testing.T) {
	root := &cobra.Command{Use: "cappy-worker"}
	runs := &cobra.Command{Use: "runs"}
	root.AddCommand(runs)

	var stderr bytes.Buffer
	clearScreen(&stderr, runs, true)

	if got := stderr.String(); got != "\x1b[H\x1b[2J" {
		t.Errorf("stderr = %q, want the cursor home and the screen erased", got)
	}
}

// TestTheScrollbackSurvivesTheClear is the half that is easy to lose and
// impossible to notice: ED 3 erases what the operator scrolled back to, and a
// tool that deleted an hour of somebody's session to tidy its own first line
// would have made a worse trade than the clutter it removed.
func TestTheScrollbackSurvivesTheClear(t *testing.T) {
	if strings.Contains(clearSequence, "[3J") {
		t.Errorf("clearSequence = %q, want no erase-scrollback sequence in it", clearSequence)
	}
}

// TestNothingIsClearedWhereNobodyIsWatching is the rule stated the other way. A
// pipe, a file and a test's buffer are not terminals, and an escape sequence
// written into a captured stream is a defect in whatever parses it — unlike
// colour, there is nothing to downsample it to. COLUMNS is in play because it
// gives a buffer a width and says nothing about what is on the other end: the
// gate is theme.IsTerminal and deliberately not a width.
func TestNothingIsClearedWhereNobodyIsWatching(t *testing.T) {
	t.Setenv("COLUMNS", "80")

	root := &cobra.Command{Use: "cappy-worker", SilenceUsage: true, SilenceErrors: true}
	runs := &cobra.Command{Use: "runs", RunE: func(*cobra.Command, []string) error { return nil }}
	root.AddCommand(runs)

	var stdout, stderr bytes.Buffer
	Run(context.Background(), testBinary(root), []string{"runs"}, &stdout, &stderr)

	for name, stream := range map[string]string{"stdout": stdout.String(), "stderr": stderr.String()} {
		if strings.Contains(stream, "\x1b[2J") {
			t.Errorf("%s = %q, want no erase sequence written to a buffer", name, stream)
		}
	}

	if theme.IsTerminal(&stderr) {
		t.Error("a bytes.Buffer is not a terminal, whatever COLUMNS says")
	}
}

// TestACommandThatDrawsItsOwnScreenIsNotClearedFirst is the banner opt-out read
// once more. `cappy launch` takes the alternate screen over, so a clear
// before it lands in the buffer that frame replaces — and on quitting the
// operator is returned to a session cappy had already erased for nothing.
func TestACommandThatDrawsItsOwnScreenIsNotClearedFirst(t *testing.T) {
	root := &cobra.Command{Use: "cappy-worker"}
	board := &cobra.Command{
		Use:         "status",
		Annotations: map[string]string{AnnotationBanner: BannerNone},
	}
	root.AddCommand(board)

	var stderr bytes.Buffer
	clearScreen(&stderr, board, true)

	if got := stderr.String(); got != "" {
		t.Errorf("stderr = %q, want nothing before a command that draws its own screen", got)
	}
}

// TestTheBannerAndAFailureNameTheBinaryInItsOwnColour is the brand where this
// package spends it: the two lines cli writes that name the binary rather than
// the command. What is asserted is that the styling follows the *name*, since
// that is the only thing a second binary changes here — the colour itself is
// theme's to choose and theme's to test.
func TestTheBannerAndAFailureNameTheBinaryInItsOwnColour(t *testing.T) {
	root := &cobra.Command{Use: "cappy-worker"}
	worker := testBinary(root)
	corpus := worker
	corpus.Name = "cappy-corpus"

	at := func(binary string) theme.Components {
		return theme.CLIAt(binary, theme.Appearance{}, theme.PlainWords(), colorprofile.TrueColor)
	}
	if bannerBlock(at("cappy-worker"), worker, root, root, nil, 0) == bannerBlock(at("cappy-corpus"), corpus, root, root, nil, 0) {
		t.Error("two binaries draw the same header, want each one's title in its own colour")
	}
	if failureLine(at("cappy-worker"), "cappy-worker", "boom") == failureLine(at("cappy-corpus"), "cappy-corpus", "boom") {
		t.Error("two binaries report a failure identically, want each name in its own colour")
	}
}

// TestAFailureStillReadsAndGrepsAsItAlwaysDid: the brand is added to the
// prefix and changes no text. "cappy-worker: boom" is what an operator reads and
// what a log search matches, whether or not the colour survived.
func TestAFailureStillReadsAndGrepsAsItAlwaysDid(t *testing.T) {
	var buf bytes.Buffer
	out := theme.NewWriter(&buf)
	Writef(out, "%s\n", failureLine(theme.CLI(context.Background(), "cappy-worker", &buf), "cappy-worker", "boom"))

	if got := buf.String(); got != "cappy-worker: boom\n" {
		t.Errorf("a captured stream received %q, want the line it always carried", got)
	}
}
