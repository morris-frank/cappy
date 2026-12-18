package clitest_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// The walk is exercised on a catalogue of its own rather than console.Default,
// so each case below can be one drift and nothing else.
const surface = console.SurfaceCorpus

func catalogue(t *testing.T) console.Catalogue {
	t.Helper()
	bind := func(verb string) []console.Binding {
		return []console.Binding{{Surface: surface, Verb: verb}}
	}
	c, err := console.New([]console.Operation{
		{Name: "none", Summary: "takes nothing", Capability: "test", Bindings: bind("none")},
		{Name: "one", Summary: "takes one", Capability: "test", Arity: console.ArityOne, Argument: "path", Bindings: bind("area one")},
		{Name: "text", Summary: "takes prose", Capability: "test", Arity: console.ArityText, Argument: "task", Bindings: bind("text")},
		{Name: "maybe", Summary: "takes one or none", Capability: "test", Arity: console.ArityOptionalOne, Argument: "path", Bindings: bind("maybe")},
		{Name: "two", Summary: "takes two", Capability: "test", Arity: console.ArityTwo, Argument: "task url", Bindings: bind("area two")},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// tree builds the conforming command tree for catalogue, with args, when it
// names an operation, standing in for what cli.OperationCmd would set.
func tree(t *testing.T, args map[string]cobra.PositionalArgs) *cobra.Command {
	t.Helper()
	c := catalogue(t)
	command := func(name string, positional cobra.PositionalArgs) *cobra.Command {
		op, _ := c.Lookup(name)
		if override, ok := args[name]; ok {
			positional = override
		}
		return &cobra.Command{Use: cli.UseLine(surface, op), Short: op.Summary, Args: positional, RunE: func(*cobra.Command, []string) error { return nil }}
	}
	root := &cobra.Command{Use: "binary"}
	root.AddCommand(
		command("none", cli.NoArgs()),
		command("text", cli.ExactlyOneArg("task")),
		command("maybe", cli.AtMostOneArg("path")),
		cli.Area("area", "a group",
			command("one", cli.ExactlyOneArg("path")),
			command("two", cli.ExactlyTwoArgs("<task> <url>")),
		),
	)
	return root
}

func TestRunnableByPathKeysEveryInvocableCommandByItsPath(t *testing.T) {
	root := tree(t, nil)
	root.AddCommand(&cobra.Command{Use: "legacy", Hidden: true, RunE: func(*cobra.Command, []string) error { return nil }})
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()

	var got []string
	for path := range clitest.RunnableByPath(root) {
		got = append(got, path)
	}
	slices.Sort(got)

	// Not `area`, which runs nothing; not `legacy`, hidden; not Cobra's own.
	want := []string{"area one", "area two", "maybe", "none", "text"}
	if !slices.Equal(got, want) {
		t.Errorf("RunnableByPath() = %v, want %v", got, want)
	}
}

// Each case is one command disagreeing with its row, and the walk must name it.
// The conforming direction is not tested here: the three binaries' own
// conformance walks pass real trees through it, and this file holds only
// what they cannot reach — a walk that never fails would pass all three.
// The arity rows are the union of what the three binaries' walks each
// asserted before they were one: ArityOne refusing a second argument and
// ArityTwo refusing both one and none.
func TestConformanceNamesEachDrift(t *testing.T) {
	for _, test := range []struct {
		name string
		root func(t *testing.T) *cobra.Command
		want string
	}{
		{
			name: "a command the catalogue does not carry",
			root: func(t *testing.T) *cobra.Command {
				root := tree(t, nil)
				root.AddCommand(&cobra.Command{Use: "secretly", RunE: func(*cobra.Command, []string) error { return nil }})
				return root
			},
			want: "secretly",
		},
		{
			name: "an operation no command answers",
			root: func(t *testing.T) *cobra.Command {
				root := tree(t, nil)
				maybe, _, _ := root.Find([]string{"maybe"})
				root.RemoveCommand(maybe)
				return root
			},
			want: "the catalogue offers maybe on cappy-corpus and no command answers it",
		},
		{
			name: "a summary that is not the catalogue's",
			root: func(t *testing.T) *cobra.Command {
				root := tree(t, nil)
				none, _, _ := root.Find([]string{"none"})
				none.Short = "says something else"
				return root
			},
			want: "want the catalogue's summary",
		},
		{
			name: "a usage line that does not name the argument",
			root: func(t *testing.T) *cobra.Command {
				root := tree(t, nil)
				one, _, _ := root.Find([]string{"area", "one"})
				one.Use = "one <file>"
				return root
			},
			want: "want it to name the argument as <path>",
		},
		{
			name: "ArityNone accepting an argument",
			root: func(t *testing.T) *cobra.Command {
				return tree(t, map[string]cobra.PositionalArgs{"none": cobra.ArbitraryArgs})
			},
			want: "none takes no argument in the catalogue and accepted one",
		},
		{
			name: "ArityOne accepting a second argument",
			root: func(t *testing.T) *cobra.Command {
				return tree(t, map[string]cobra.PositionalArgs{"one": cobra.MinimumNArgs(1)})
			},
			want: "one accepted two arguments; a terminal takes its text quoted",
		},
		{
			name: "ArityText accepting none",
			root: func(t *testing.T) *cobra.Command {
				return tree(t, map[string]cobra.PositionalArgs{"text": cobra.MaximumNArgs(1)})
			},
			want: "text takes one argument in the catalogue and accepted none",
		},
		{
			name: "ArityOptionalOne refusing none",
			root: func(t *testing.T) *cobra.Command {
				return tree(t, map[string]cobra.PositionalArgs{"maybe": cobra.ExactArgs(1)})
			},
			want: "maybe takes an optional argument in the catalogue and refused none",
		},
		{
			name: "ArityOptionalOne accepting two",
			root: func(t *testing.T) *cobra.Command {
				return tree(t, map[string]cobra.PositionalArgs{"maybe": cobra.ArbitraryArgs})
			},
			want: "maybe accepted two arguments; optional is at most one",
		},
		{
			name: "ArityTwo accepting one",
			root: func(t *testing.T) *cobra.Command {
				return tree(t, map[string]cobra.PositionalArgs{"two": cobra.RangeArgs(1, 2)})
			},
			want: "two takes two arguments in the catalogue and accepted one",
		},
		{
			name: "ArityTwo accepting none",
			root: func(t *testing.T) *cobra.Command {
				return tree(t, map[string]cobra.PositionalArgs{"two": cobra.MaximumNArgs(2)})
			},
			want: "two takes two arguments in the catalogue and accepted none",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := clitest.Conformance(catalogue(t), surface, test.root(t))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("Conformance() = %v, want it to say %q", err, test.want)
			}
		})
	}
}

// An empty set conforms to an empty set, so the walk refuses a surface the
// catalogue binds nothing to rather than passing it.
func TestConformanceRefusesASurfaceTheCatalogueBindsNothingTo(t *testing.T) {
	err := clitest.Conformance(catalogue(t), console.SurfaceCappy, &cobra.Command{Use: "cappy"})
	if err == nil || !strings.Contains(err.Error(), "the catalogue binds no operation to cappy") {
		t.Errorf("Conformance() = %v, want it to refuse an empty surface", err)
	}
}
