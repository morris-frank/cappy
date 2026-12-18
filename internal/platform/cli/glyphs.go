package cli

import (
	"context"
	"io"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// GlyphFlag is the one opt-out from the Nerd Font cappy assumes. It is a
// persistent flag on every root this package runs, so both Cobra trees gain it
// from the same line and a third would gain it on the day it exists — which is
// what "turns glyphs off for both trees at once" has to mean if it is not to
// become two flags that drift.
//
// Named for the absence rather than for a font, because a reader reaching for
// it has a column of boxes in front of them and is looking for the word that
// makes them stop, not for the name of what they are missing.
const GlyphFlag = "no-glyphs"

const glyphFlagUsage = "draw sources and file kinds as words, for a terminal with no Nerd Font"

// registerGlyphFlag advertises the opt-out on root so it reaches --help and so
// Cobra accepts it rather than refusing the invocation as an unknown flag.
//
// Nothing reads the variable it binds. The value that renders is resolved by
// glyphsFor below, before Execute, because the banner and any usage text are
// written before a command's flags have been parsed at all — and a header that
// drew glyphs on the way to a command the operator asked for words from would
// be the opt-out working everywhere but the first line.
func registerGlyphFlag(root *cobra.Command) {
	if root.PersistentFlags().Lookup(GlyphFlag) != nil {
		return
	}
	root.PersistentFlags().Bool(GlyphFlag, false, glyphFlagUsage)
}

// glyphsFor reads args for the opt-out and returns the vocabulary to render
// under. A hosted profile is the opt-out without the flag: what a Job or a
// Daemon writes is read by a log pipeline, ASCII only, never a Nerd Font.
//
// It parses with pflag rather than matching the flag's text, so `--no-glyphs`,
// `--no-glyphs=false` and a `--` terminator all mean what pflag says they mean
// rather than what a scanner here guessed. Unknown flags are allowed through
// because this pass sees the whole invocation and knows only this one flag:
// every other flag in it belongs to a command this package has never heard of.
func glyphsFor(args []string, profile runtime.Profile) theme.Glyphs {
	if profile != runtime.Workstation {
		return theme.PlainWords()
	}
	probe := pflag.NewFlagSet(GlyphFlag, pflag.ContinueOnError)
	probe.ParseErrorsAllowlist.UnknownFlags = true
	probe.SetOutput(io.Discard)
	probe.Usage = func() {}

	plain := probe.Bool(GlyphFlag, false, glyphFlagUsage)
	// A parse failure is not this pass's to report: the invocation is about to
	// be parsed properly by Cobra, which owns saying what is wrong with it. All
	// that is lost is the opt-out on an invocation that is going to fail anyway.
	_ = probe.Parse(args)

	if *plain {
		return theme.PlainWords()
	}
	return theme.NerdFont()
}

// withGlyphs carries the resolved vocabulary to every renderer under ctx.
func withGlyphs(ctx context.Context, args []string, profile runtime.Profile) context.Context {
	return theme.WithGlyphs(ctx, glyphsFor(args, profile))
}
