package cli

import (
	"context"
	"io"
	"log/slog"
	"os"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/banner"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// Binary is what a composition root tells this package about itself. Nothing
// here is discoverable from a *cobra.Command, and all of it is per-binary:
// which name prefixes an error and which tree to run. The deployment profile
// is ProfileFor's, from the environment and the target's own declaration.
type Binary struct {
	// Name prefixes every error this binary reports, so a failure from
	// noteblock says noteblock rather than blaming cappy, and names the
	// process in its own boot log line.
	Name string

	// Title is the name the banner prints — the binary's own, capitalised the
	// way a person writes it. Separate from Name, which prefixes errors and is
	// what the shell types, because a header is read and an error is grepped.
	Title string

	// Mark is the wordmark printed beside Title. Per-binary, because
	// these are parallel tools rather than one toolbox: see banner.Mark.
	Mark banner.Mark

	// Root is the command tree, built by the binary's own newRootCmd.
	Root *cobra.Command

	// Tagline is the one line the banner prints under the title: what this
	// binary is, in the width that fits beside the mark. Per-binary because
	// five parallel tools are five different answers — the one line they used
	// to share named the company rather than any of them.
	Tagline string
}

// Run wires the tree to its streams, resolves the target and the profile,
// installs the logger, prints the banner, executes, and returns a process exit
// code — printing any error exactly once on the way out.
//
// This is the whole of the interaction contract's machinery, and it is here so
// that a second Cobra binary costs a Binary literal rather than another copy of
// it. What a binary still owes is the *walk* that proves its own tree obeys the
// contract: AGENTS.md requires that per composition root, because nothing can
// reach into a `main` package, and each cmd/*/interaction_test.go is it.
func Run(ctx context.Context, b Binary, args []string, stdout, stderr io.Writer) int {
	root := b.Root
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	registerGlyphFlag(root)
	installCompletion(root, args)

	// Resolved the same way Cobra resolves args on Execute(), so the banner and
	// any usage text name the same command across a normal run, --help, and an
	// invalid invocation alike. It is resolved before the profile because the
	// command is one of the two things that decide it.
	target := resolveCommand(root, args)

	// Before anything is printed, including the boot log line below: a clear
	// after the first write would erase it. See clearScreen.
	clearScreen(stderr, target, theme.IsTerminal(stderr))

	// The deployment shape is resolved once, here at the composition root, and
	// installs the logger every boundary log flows through. A Workstation keeps
	// its threshold above these lines so a plain invocation's stderr stays the
	// human's, not the machine's; a Daemon or a Job emits them as structured
	// records for a log pipeline, or themed when stderr is a terminal somebody
	// is watching (see runtime.NewLogger). Diagnostics go to stderr per the interaction
	// contract, so the logger writes there.
	profile := ProfileFor(target)
	slog.SetDefault(runtime.NewLogger(stderr, profile))
	// The name goes into this record unstyled, deliberately: under a Daemon or
	// a Job the same message is a structured record a shipper parses, and an
	// escape sequence inside one is a defect in whatever reads it rather than a
	// colour. A binary's brand is for the lines a person reads — see
	// theme.CLI, and bannerBlock and failureLine, which are those lines.
	slog.InfoContext(ctx, b.Name+" starting", "profile", profile.String())

	installHelp(root)

	// Resolved before the banner and carried on the context every command runs
	// under, so the opt-out reaches the first line printed as well as the
	// listing it was typed for. See registerGlyphFlag.
	ctx = withGlyphs(ctx, args, profile)
	ctx = theme.WithAppearance(ctx, theme.ResolveAppearance(os.Getenv(theme.ThemeEnv), backgroundQuery(target, stdout), theme.SystemAppearance))

	if profile == runtime.Workstation {
		// A hosted stderr is a log pipeline's, and a mascot there is bytes in
		// every run's log that nobody looks at.
		printBanner(ctx, stderr, root, target, args, b)
	}

	err := root.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	return report(ctx, stderr, b.Name, target, err)
}

// backgroundQuery is the terminal query the light-or-dark answer may spend:
// none for a command that takes the terminal over, because that is a bubbletea
// program and it asks for itself through theme's Watch — it opens on the
// system's setting until its terminal answers — and none
// unless stdin and stdout are terminals — see theme.TerminalQuery.
func backgroundQuery(target *cobra.Command, stdout io.Writer) theme.BackgroundQuery {
	if target != nil && target.Annotations[AnnotationBanner] == BannerNone {
		return nil
	}
	return theme.TerminalQuery(os.Stdin, stdout)
}
