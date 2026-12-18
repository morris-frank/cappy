package cli

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/banner"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// resolveCommand finds the command args name, falling back to the root for an
// invocation Cobra cannot resolve at all. It never returns nil: an unknown
// command still gets a banner and still gets the root's usage, which is what
// makes `cappy-worker nosuchcommand` say something instead of exiting silently.
func resolveCommand(root *cobra.Command, args []string) *cobra.Command {
	if len(args) == 0 {
		return root
	}
	cmd, _, err := root.Find(args)
	if err != nil || cmd == nil {
		return root
	}
	return cmd
}

// AnnotationBanner is how a command declares what the banner should do above
// it. Cobra annotations are the one place a command can carry a fact the
// composition root reads *before* dispatching to it, which is what this has to
// be: the banner is printed before Execute, and by then the only thing known
// about the invocation is which command it named. cmd/cappy-worker's profile
// annotation is the same mechanism for the same reason.
//
// BannerNone is its one value, and one command carries it. A command that
// takes the terminal over draws its own identity as part of its frame; a
// header printed first lands in the buffer that frame replaces, and is left
// behind in the scrollback when it exits.
const (
	AnnotationBanner = "mario.banner"
	BannerNone       = "none"
)

// clearSequence puts the cursor at the top of the screen and erases what is on
// it. It is deliberately two sequences and not three: ED 3 — "\x1b[3J" — is
// what erases the scrollback, and cappy never sends it. What an operator
// scrolled back to is theirs, and a tool that started a new screen by deleting
// the last hour of their session would be a worse trade than the clutter it
// removed.
const clearSequence = "\x1b[H\x1b[2J"

// clearScreen starts the invocation at the top of a clean screen, so what
// cappy prints is read on its own rather than under whatever the last command
// left behind.
//
// terminal is the whole of the gate and is passed in rather than measured
// here, because the two facts this decision is made of belong to different
// places: whether anybody is watching is the destination's (see
// theme.IsTerminal), and whether this command wants a clean screen at all is
// the command's. A pipe, a file and a test's buffer receive nothing — an erase
// sequence in a captured stream is a defect in whatever parses it, and unlike
// colour there is nothing to downsample it to.
//
// A command declaring BannerNone is skipped for the same reason it prints no
// banner: it takes the alternate screen over, so anything written first lands
// in the buffer that frame replaces — a clear would be one more thing drawn
// into a screen nobody sees, and on exit the operator is returned to a session
// cappy had already erased.
func clearScreen(w io.Writer, target *cobra.Command, terminal bool) {
	if !terminal || target.Annotations[AnnotationBanner] == BannerNone {
		return
	}
	Writef(w, "%s", clearSequence)
}

// printBanner writes the binary's mark and the "<Title> · <command path>"
// header beside it, unless target has opted out — see AnnotationBanner.
//
// The bare invocation gets one too, and that is a change: it used to return
// early on the argument that root help names the binary on its first line
// anyway. It does, in prose, in the middle of a paragraph — which is not what
// somebody typing a name they half-remember is looking for. The header is the
// one place the tool says what it is in the shape of a title, so the call that
// most needs it was the only call without it.
//
// The banner goes to stderr, not stdout: it is decoration, and stdout carries
// only the command's result, so `cappy launch --report | column -t` does not have to
// filter it out.
func printBanner(ctx context.Context, w io.Writer, root, target *cobra.Command, args []string, b Binary) {
	if target.Annotations[AnnotationBanner] == BannerNone {
		return
	}

	out := theme.NewWriter(w)
	Writef(out, "%s\n\n", bannerBlock(theme.CLI(ctx, b.Name, w), b, root, target, args, theme.Width(w)))
}

// bannerBlock is the header as it is styled, before the writer that may strip
// that styling for a pipe or for NO_COLOR.
//
// It is its own function so the styled header is something a test can read.
// Everything printBanner writes goes through theme.NewWriter, which is exactly
// the thing that leaves a captured stream with no colour in it — so a test
// holding a buffer can assert what the operator is left with and nothing about
// what cappy decided.
//
// c is the binary's own seeded scheme rather than Lime's: the title beside
// the mark is drawn in that binary's colour, so a terminal with both of these
// tools in its scrollback says which one is speaking before the name is read.
// See theme.CLI.
func bannerBlock(c theme.Components, b Binary, root, target *cobra.Command, args []string, width int) string {
	// The full path, not the leaf: a nested `cappy-worker a b` announces itself as
	// "cappy-worker · a b". A leaf name cues nothing once two parents share a child.
	// An empty path is the bare invocation, and Line prints the title alone.
	name := ""
	if len(args) > 0 {
		name = strings.TrimSpace(strings.TrimPrefix(target.CommandPath(), root.Name()))
	}

	return banner.Block(c, b.Name, b.Mark, b.Title, name, b.Tagline, width)
}

// failureLine is the one line a failed invocation leaves behind: theme's
// failure line, the binary's own name in its own colour and the message in
// the negative ink of the binary's scheme.
//
// The prefix used to be rendered in the failure ink along with the message. It
// keeps the same text — "cappy-worker: ..." is still what a grep matches — and
// gives up the red on the name alone, because on a stream carrying two of
// these tools the useful thing about the prefix is which tool it is, and the
// message behind it is already saying that something went wrong.
//
// A binary nobody has chosen an ink for draws its name unstyled, which is
// theme's rule and not a gap here.
func failureLine(c theme.Components, binary, message string) string {
	return c.Failure(binary, message)
}

// report prints err exactly once and returns the exit code for it. binary is
// the name that prefixes the message, so an error from noteblock says so
// rather than blaming cappy.
//
// Cobra is configured to print neither errors nor usage, so this is where that
// obligation lands. Commands themselves never print an error — they return one.
// That is what makes it impossible for a new command to be silently
// unsuccessful the way `cappy-worker nosuchcommand` and `cappy-worker launch extra` were.
func report(ctx context.Context, stderr io.Writer, binary string, target *cobra.Command, err error) int {
	out := theme.NewWriter(stderr)
	lines := theme.CLI(ctx, binary, stderr)

	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		Writef(out, "%s\n", failureLine(lines, binary, exitErr.err.Error()))
		if exitErr.usage != nil {
			printUsage(out, exitErr.usage)
		}
		return exitErr.code
	}

	// A failure whose whole fix is one command prints just that command, to
	// copy, rather than the refusal behind it; the exit code is unchanged.
	var fix interface{ Remedy() string }
	if errors.As(err, &fix) {
		Writef(out, "\n %s\n", fix.Remedy())
		return exitCodeFor(ctx, err)
	}

	Writef(out, "%s\n", failureLine(lines, binary, err.Error()))

	// Cobra's own parse failures — unknown command, unknown flag — arrive here
	// as plain errors. They are invalid invocations and deserve usage and exit
	// 2, not the silent exit 1 they produced before.
	if isCobraInvocationError(err) {
		printUsage(out, target)
		return ExitInvalidInvocation
	}

	return exitCodeFor(ctx, err)
}

// ExitCode is the code err produces, without printing anything. It answers the
// same question report does and must keep answering it the same way: report
// returns an ExitError's own code, treats a Cobra parse failure as exit 2, and
// otherwise classifies centrally.
//
// It exists for a command-level test that wants an outcome's exit code without
// also asserting on captured output. TestExitCodeAgreesWithReport pins the two
// together. A nil err is success, as Run returns it, so a test may ask of a
// command that wrongly succeeded and see ExitOK rather than a panic.
func ExitCode(ctx context.Context, err error) int {
	if err == nil {
		return ExitOK
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		return exitErr.code
	}

	// Cobra's own parse failures — unknown command, unknown flag — arrive here
	// as plain errors. They are invalid invocations and deserve exit 2, not the
	// silent exit 1 they produced before.
	if isCobraInvocationError(err) {
		return ExitInvalidInvocation
	}

	return exitCodeFor(ctx, err)
}

func printUsage(w io.Writer, cmd *cobra.Command) {
	// Cobra adds --help lazily during a successful Execute, so a command whose
	// parse failed would otherwise render usage with no Flags: section and no
	// "[flags]" in its use line — usage that silently differs from what
	// `--help` shows for the very same command.
	cmd.InitDefaultHelpFlag()

	Writef(w, "\n%s\n\n%s", cmd.Short, cmd.UsageString())
}

// cobraInvocationErrors are the prefixes Cobra and pflag use for a request that
// could not be parsed. Cobra offers no typed error for any of them, so the text
// is matched — and TestCobraStillProducesTheInvocationErrorsWeMatch, in this
// package, fails loudly if an upstream rewording ever makes this silently stop
// working. It belongs here rather than beside one command tree: what it asserts
// is a fact about Cobra, and it now covers every binary that matches on it.
var cobraInvocationErrors = []string{
	"unknown command",
	"unknown flag",
	"unknown shorthand flag",
	"flag needs an argument",
	"invalid argument",
	"bad flag syntax",
	// A flag group's refusals: mutually exclusive, required together, and
	// one-required, which Cobra checks before RunE and words alike.
	"if any flags in the group",
	"at least one of the flags in the group",
}

// isCobraInvocationError reports whether err is Cobra or pflag refusing to
// parse a request, as opposed to a command failing to carry one out.
func isCobraInvocationError(err error) bool {
	msg := err.Error()
	for _, prefix := range cobraInvocationErrors {
		if strings.HasPrefix(msg, prefix) {
			return true
		}
	}
	return false
}

// exitCodeFor classifies an error a command did not classify for itself.
func exitCodeFor(ctx context.Context, err error) int {
	// ctx.Err() distinguishes "the user interrupted us" from "a command
	// cancelled its own context internally"; only the former is a 130.
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return ExitInterrupted
	}
	// A credential cappy cannot find means it never got to try. That is a
	// dependency problem, not a capability failure: 4 says "check your
	// configuration", 1 would say "check your input or the provider".
	if errors.Is(err, secrets.ErrNotFound) {
		return ExitDependencyUnavailable
	}
	// An executable that is not on PATH is the same shape: cappy never got to
	// run it. Classified here so it is the floor for every root, rather than
	// each adapter that shells out remembering to say 4 for itself.
	if errors.Is(err, exec.ErrNotFound) {
		return ExitDependencyUnavailable
	}
	return ExitCapabilityFailure
}
