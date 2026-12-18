package cli

import (
	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/console"
)

// OperationCmd starts the Cobra command for one catalogue operation, on the
// surface the calling binary presents.
//
// The verb, the usage line, the one-line summary and the arity all come from
// internal/platform/console, so a CLI cannot advertise a name, a placeholder or
// an argument count the catalogue does not have — and a new command that
// forgets the catalogue does not compile past its binary's conformance walk.
// Flags stay with the command: they are how one operation is asked for
// differently, not a second operation.
//
// surface is the argument that used to be the whole difference between two
// copies of this function. binary names the caller for the two panics, which
// are the only places a shared builder cannot name a binary for themselves.
func OperationCmd(surface console.Surface, binary, name string) *cobra.Command {
	op, ok := console.Default().Lookup(name)
	if !ok {
		// Unreachable: each binary's conformance test walks the catalogue's
		// operations for its surface and its command tree against each other,
		// so a name that is not in the catalogue fails the gate rather than a
		// run.
		panic(binary + ": no catalogue operation named " + name)
	}

	cmd := &cobra.Command{
		Use:   UseLine(surface, op),
		Short: op.Summary,
	}

	switch op.ArityFor(surface) {
	case console.ArityNone:
		cmd.Args = NoArgs()
	case console.ArityOne, console.ArityText:
		// A terminal spells "the rest of the line" as one quoted argument, and
		// that is not a compromise — it is the interaction contract. Every
		// command refuses a surplus argument with exit 2, asserted per binary
		// by TestEveryCommandRejectsSurplusArgumentsAsExit2, and a command that
		// swallowed four bare words as prose would make that refusal
		// unenforceable for itself. Quoting is what a shell already gives an
		// operator and what a chat message cannot, which is why the same
		// operation is ArityText there and one argument here.
		cmd.Args = ExactlyOneArg(op.ArgumentFor(surface))
	case console.ArityOptionalOne:
		cmd.Args = AtMostOneArg(op.ArgumentFor(surface))
	case console.ArityTwo:
		cmd.Args = ExactlyTwoArgs(op.PlaceholderFor(surface))
	default:
		// Unreachable while every catalogue Arity has a helper above, and it
		// says so rather than silently accepting anything: a new arity added
		// without a helper here would otherwise register a command that takes
		// whatever it is handed.
		panic(binary + ": no CLI arity helper for " + name)
	}

	return cmd
}

// UseLine renders the operation as Cobra's Use string on one surface: the
// verb's last word, which is the command's own name — the words before it are
// the groups it is added under — and the placeholder when the operation takes
// an argument.
func UseLine(surface console.Surface, op console.Operation) string {
	line := op.Leaf(surface)
	if placeholder := op.PlaceholderFor(surface); placeholder != "" {
		line += " " + placeholder
	}
	return line
}

// ExactlyOneArg and NoArgs replace the copy-pasted arity closures whose wording
// had already diverged between two binaries, and NoArgs replaces
// cobra.NoArgs, whose error was never wrapped and never printed — so
// `cappy-worker launch extra` exited 1 in silence.
//
// AtMostOneArg is the variant that went with `change` on 2026-08-15 and came
// back on 2026-09-18, when `subscription-add` grew an answer for the argument
// being absent. It refuses a surplus argument exactly as the other two do,
// which is what keeps the interaction contract's exit 2 enforceable for a
// command that takes nothing.
func ExactlyOneArg(argName string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 || args[0] == "" {
			return InvalidInvocation(cmd, "%s requires exactly one <%s> argument", cmd.Name(), argName)
		}
		return nil
	}
}

// AtMostOneArg takes that one argument or none, and refuses an empty one: a
// quoted empty string is a caller naming nothing, which is not the same as a
// caller naming nothing by leaving it out.
func AtMostOneArg(argName string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) > 1 || (len(args) == 1 && args[0] == "") {
			return InvalidInvocation(cmd, "%s takes at most one <%s> argument", cmd.Name(), argName)
		}
		return nil
	}
}

// ExactlyTwoArgs takes exactly two non-empty arguments; placeholder is both
// already bracketed, as the usage line shows them.
func ExactlyTwoArgs(placeholder string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != 2 || args[0] == "" || args[1] == "" {
			return InvalidInvocation(cmd, "%s requires exactly two arguments, %s", cmd.Name(), placeholder)
		}
		return nil
	}
}

// NoArgs refuses any positional argument, with the wording exit 2 carries.
func NoArgs() cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return InvalidInvocation(cmd, "%s accepts no arguments", cmd.Name())
		}
		return nil
	}
}

// Area is the parent of an area's actions. It is not runnable — `cappy-worker
// recording` prints its help — because no area's name alone is an action.
func Area(name, short string, actions ...*cobra.Command) *cobra.Command {
	parent := &cobra.Command{Use: name, Short: short, Args: NoArgs()}
	parent.AddCommand(actions...)
	return parent
}
