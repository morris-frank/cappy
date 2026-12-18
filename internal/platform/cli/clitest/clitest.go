// Package clitest holds the catalogue-conformance walk every Cobra binary's
// tests run against its own tree, and the fixtures (fixtures.go) those tests
// had each kept a copy of.
//
// Package cli's doc keeps the walk per-binary, because nothing can reach into
// a `main` package to build its tree; it does not need the walk's body
// copied. Three copies of it had already drifted — one binary's held
// ArityOne to no surplus argument and another's did not — so the body lives
// here once and each binary calls it with its own root. A tree is still only
// ever walked by the binary that owns it.
//
// It is imported by test files alone, which is why it may be as strict as it
// likes and why no binary links it (binary_links_test.go).
package clitest

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/console"
)

// cobraOwned are the subcommands Cobra generates for itself. They are
// deliberately absent from the catalogue: `help` renders the tree Cobra already
// holds, and `completion` is derived from the tree, so it cannot fall behind it.
var cobraOwned = map[string]bool{"help": true, "completion": true}

// RunnableByPath walks root and returns every command an operator can invoke,
// minus Cobra's own and any hidden one, keyed by its path below the root —
// `backlog add`, `capture pull teams` — which is what a catalogue Binding's
// verb is.
//
// A path rather than a name because the verb map nests, and a name is only
// unique per level: two groups may each hold an `add`. A path is unique by
// construction.
func RunnableByPath(root *cobra.Command) map[string]*cobra.Command {
	out := map[string]*cobra.Command{}
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, sub := range cmd.Commands() {
			if cobraOwned[sub.Name()] || sub.Hidden {
				continue
			}
			if sub.Runnable() {
				out[strings.TrimPrefix(sub.CommandPath(), root.Name()+" ")] = sub
			}
			walk(sub)
		}
	}
	walk(root)
	return out
}

// Conformance walks root against what catalogue binds to surface and returns
// every disagreement, joined, or nil when there is none.
//
// It holds three things. The tree and the catalogue name the same set of
// operations — a command registered without a row is a capability no other
// surface can discover. Each row is its command's source: the summary, the
// usage line's placeholder and the arity all come from it. And the surface is
// not empty, the direction set equality cannot see: a catalogue whose rows had
// all moved elsewhere would leave a binary routing nothing, and an empty set
// conforms to an empty set.
func Conformance(catalogue console.Catalogue, surface console.Surface, root *cobra.Command) error {
	var errs []error
	commands := RunnableByPath(root)

	if len(catalogue.For(surface)) == 0 {
		errs = append(errs, fmt.Errorf("the catalogue binds no operation to %s, so it answers nothing", surface))
	}

	routed := make([]string, 0, len(commands))
	for verb := range commands {
		if op, known := catalogue.Resolve(surface, verb); known {
			routed = append(routed, op.Name)
			continue
		}
		// Passed through as its own name so Conformance reports it as an
		// operation the catalogue does not carry.
		routed = append(routed, verb)
	}
	if err := catalogue.Conformance(surface, routed); err != nil {
		errs = append(errs, err)
	}

	for _, op := range catalogue.For(surface) {
		cmd, found := commands[op.Verb(surface)]
		if !found {
			errs = append(errs, fmt.Errorf("the catalogue offers %s on %s and no command answers it", op.Name, surface))
			continue
		}
		if cmd.Short != op.Summary {
			errs = append(errs, fmt.Errorf("%s: Short = %q, want the catalogue's summary %q", op.Name, cmd.Short, op.Summary))
		}
		if placeholder := op.PlaceholderFor(surface); placeholder != "" && !strings.Contains(cmd.Use, placeholder) {
			errs = append(errs, fmt.Errorf("%s: Use = %q, want it to name the argument as %s", op.Name, cmd.Use, placeholder))
		}
		errs = append(errs, arity(surface, op, cmd)...)
	}

	return errors.Join(errs...)
}

// arity is the half a usage line cannot prove: the catalogue says how many
// arguments the operation takes, and this is the command refusing anything
// else. A command with no Args accepts anything, so it fails every refusal.
func arity(surface console.Surface, op console.Operation, cmd *cobra.Command) []error {
	accepts := func(args ...string) bool {
		return cmd.Args == nil || cmd.Args(cmd, args) == nil
	}
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	switch op.ArityFor(surface) {
	case console.ArityNone:
		if !accepts() {
			fail("%s refuses its own zero arguments", op.Name)
		}
		if accepts("x") {
			fail("%s takes no argument in the catalogue and accepted one", op.Name)
		}
	// ArityText is chat's "rest of the line", and a terminal expresses it as
	// one quoted argument — so the CLI holds it to exactly the same refusals
	// as ArityOne. That is the assertion, not an accommodation: a command that
	// took four bare words as prose would be the one command in the tree that
	// could not refuse a surplus argument, which is the interaction contract's
	// exit 2.
	case console.ArityOne, console.ArityText:
		if !accepts("x") {
			fail("%s takes one argument in the catalogue and refused one", op.Name)
		}
		if accepts() {
			fail("%s takes one argument in the catalogue and accepted none", op.Name)
		}
		if accepts("x", "y") {
			fail("%s accepted two arguments; a terminal takes its text quoted", op.Name)
		}
	case console.ArityOptionalOne:
		if !accepts() {
			fail("%s takes an optional argument in the catalogue and refused none", op.Name)
		}
		if !accepts("x") {
			fail("%s takes an optional argument in the catalogue and refused one", op.Name)
		}
		if accepts("x", "y") {
			fail("%s accepted two arguments; optional is at most one, not any number", op.Name)
		}
	case console.ArityTwo:
		if !accepts("x", "y") {
			fail("%s takes two arguments in the catalogue and refused two", op.Name)
		}
		if accepts("x") {
			fail("%s takes two arguments in the catalogue and accepted one", op.Name)
		}
		if accepts() {
			fail("%s takes two arguments in the catalogue and accepted none", op.Name)
		}
	default:
		fail("%s has arity %v, which no CLI command can express today", op.Name, op.ArityFor(surface))
	}
	return errs
}
