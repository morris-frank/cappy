package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/runtime"
)

func TestExecute_UnknownCommandIsAnInvalidInvocation(t *testing.T) {
	// This printed nothing at all and exited 1 before the interaction
	// contract landed.
	var stdout, stderr bytes.Buffer
	code := execute([]string{"nosuchcommand"}, &stdout, &stderr)

	if code != exitInvalidInvocation {
		t.Errorf("execute() = %d, want %d", code, exitInvalidInvocation)
	}
	clitest.AssertBanner(t, stdout.String(), stderr.String(), "cappy-worker")
	if !strings.Contains(stderr.String(), "nosuchcommand") {
		t.Errorf("stderr = %q, want it to name the command that was not understood", stderr.String())
	}
	if !strings.Contains(stderr.String(), "Usage:") {
		t.Errorf("stderr = %q, want usage on an invalid invocation", stderr.String())
	}
}

func TestExecute_BareInvocationPrintsTheHelp(t *testing.T) {
	// The board left with the desk for cappy, so a bare worker is asking what
	// it is: the help, exit 0.
	var stdout, stderr bytes.Buffer
	if code := execute(nil, &stdout, &stderr); code != exitOK {
		t.Errorf("execute(nil) = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Commands:") {
		t.Errorf("stdout = %q, want the help listing the toolbox", stdout.String())
	}
}

func TestExecute_HelpListsTheToolboxAndSucceeds(t *testing.T) {
	// `--help` is the request to see the toolbox, so it is exit 0 and not
	// exit 2, and the help is the command's result, so it goes to stdout
	// where `cappy-worker --help | grep status` can see it.
	var stdout, stderr bytes.Buffer
	code := execute([]string{"--help"}, &stdout, &stderr)

	if code != exitOK {
		t.Errorf("execute(--help) = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	// The toolbox is listed under one heading — see
	// TestEveryVerbIsListedUnderOneHeading.
	if !strings.Contains(stdout.String(), "Commands:") {
		t.Errorf("stdout = %q, want the root help listing the toolbox", stdout.String())
	}
	for _, name := range []string{"backlog", "session", "account", "loop", "watch", "upgrade"} {
		if !strings.Contains(stdout.String(), name) {
			t.Errorf("stdout = %q, want it to list the %s command", stdout.String(), name)
		}
	}
	// The half of the splits that held: these belong to cmd/cappy-corpus, and
	// they are the ones that matter — they left with the tenant credentials,
	// and this binary listing one of them would mean it had linked the
	// connector again.
	//
	// `launchpad` is on this list rather than the one above because it is not
	// a verb here any more and never was: the board came back from a retired binary as
	// `board`, so a tree still answering to the old name would be routing
	// something the catalogue does not carry.
	// launch and open left with the desk: they are cappy's.
	for _, name := range []string{
		"launchpad", "launch", "open",
		"ingest", "meetings", "conversations", "messages", "reindex", "publish",
	} {
		if strings.Contains(stdout.String(), "\n  "+name+" ") {
			t.Errorf("stdout = %q, want no %s command: it moved to another binary", stdout.String(), name)
		}
	}
	// The trim, asserted where an operator would notice it: none of these is
	// a root verb, `save` being `tasks add` and the rest bound elsewhere or
	// retired. Matched as a
	// command-list line rather than as a substring, because `run` is a prefix
	// of `runs` and a bare Contains would pass on the wrong one. `tasks` left
	// this list with the verb map: it is the terminal's group for the task
	// verbs now, and chat's `/tasks` listing stays chat's.
	for _, name := range []string{
		"run", "queue", "save", "projects", "cancel", "clean", "doctor",
		"compose", "rewrite",
	} {
		if strings.Contains(stdout.String(), "\n  "+name+" ") {
			t.Errorf("stdout = %q, want no %s command: the trim is the decision", stdout.String(), name)
		}
	}
	// The banner, and only the banner. Asking for help is asking what this
	// binary is, so it is the call that most needs a title. stdout carries the
	// help; stderr carries the header and nothing else, because there is no
	// error and no diagnostic to report.
	if !strings.Contains(stderr.String(), "cappy-worker") {
		t.Errorf("stderr = %q, want the banner to name this binary", stderr.String())
	}
	if strings.Contains(stderr.String(), "·") {
		t.Errorf("stderr = %q, want no command path on the root help", stderr.String())
	}
}

func TestExecute_UnknownFlagIsAnInvalidInvocation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := execute([]string{"account", "show", "--nonexistent"}, &stdout, &stderr)

	if code != exitInvalidInvocation {
		t.Errorf("execute() = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
	if !strings.Contains(stderr.String(), "nonexistent") {
		t.Errorf("stderr = %q, want it to name the flag", stderr.String())
	}
	if !strings.Contains(stderr.String(), "Usage:") {
		t.Errorf("stderr = %q, want usage on an invalid invocation", stderr.String())
	}
}

func TestCommandsReceiveTheRootContext(t *testing.T) {
	// Guards the wiring rather than the symptom: a command that reverted to
	// context.Background() would still pass the test above by accident if some
	// other layer noticed the cancellation.
	root := newRootCmd()
	root.SetArgs([]string{"account", "show"})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})

	type ctxKey struct{}
	ctx := context.WithValue(t.Context(), ctxKey{}, "threaded")

	var seen any
	statusCmd, _, err := root.Find([]string{"account", "show"})
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	statusCmd.RunE = func(cmd *cobra.Command, _ []string) error {
		seen = cmd.Context().Value(ctxKey{})
		return nil
	}

	if execErr := root.ExecuteContext(ctx); execErr != nil {
		t.Fatalf("ExecuteContext: %v", execErr)
	}
	if seen != "threaded" {
		t.Errorf("command saw context value %v, want the root context to be threaded through", seen)
	}
}

func TestEveryCommandRejectsSurplusArgumentsAsExit2(t *testing.T) {
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, sub := range cmd.Commands() {
			walk(sub)
		}
		if !cmd.Runnable() {
			return
		}

		t.Run(cmd.CommandPath(), func(t *testing.T) {
			if cmd.Args == nil {
				t.Fatal("Args is nil, so the command accepts any number of arguments in silence")
			}

			err := cmd.Args(cmd, []string{"a", "b", "c", "d"})
			if err == nil {
				t.Fatal("four arguments were accepted; no command takes that many")
			}

			var exitErr *cli.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("arity error %q is a plain error, so it exits 1 without usage; use an arity helper", err)
			}
			if exitErr.Code() != exitInvalidInvocation {
				t.Errorf("arity error carries exit %d, want %d", exitErr.Code(), exitInvalidInvocation)
			}
			if exitErr.Usage() == nil {
				t.Error("arity error carries no command, so the refusal prints without usage")
			}
		})
	}

	walk(newRootCmd())
}

// TestVersionFlagReportsTheStampedVersion pins the half of a release that a
// binary is responsible for: a released artifact has to be able to say which
// release it is. It came from what used to be main_test.go; every binary a
// release names is stamped alike, and this is cappy-worker's copy.
//
// It also pins the two things `--version` must *not* be. It is not a catalogue
// operation — Cobra renders it as a flag, so the command-tree conformance walk
// still sees exactly the catalogued verbs — and its default is "dev" rather
// than a plausible-looking number, so a binary built by `mise run build` cannot
// be mistaken for one built from a tag.
func TestVersionFlagReportsTheStampedVersion(t *testing.T) {
	if version != "dev" {
		t.Errorf("version = %q in a test build, want %q: only the release workflow stamps it", version, "dev")
	}

	var stdout, stderr bytes.Buffer
	code := execute([]string{"--version"}, &stdout, &stderr)

	if code != exitOK {
		t.Errorf("execute(--version) = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	if !strings.Contains(stdout.String(), "cappy-worker version dev") {
		t.Errorf("stdout = %q, want it to name the binary and its version", stdout.String())
	}
}

// TestTheDesksVerbsHaveNoPathHere: speech and a recording are
// typed at the desk and sent by chat and the API, so neither their paths nor
// the legacy aliases they had resolve on the worker's terminal.
func TestTheDesksVerbsHaveNoPathHere(t *testing.T) {
	root := newRootCmd()
	for _, path := range []string{
		"speech say", "speech narrate", "recording transcribe", "recording clean",
		"recording start", "recording decide",
		"speak", "explain", "transcribe", "dictate", "tasks dispatch", "tasks route",
	} {
		if found, _, err := root.Find(strings.Fields(path)); err == nil && found.CommandPath() == "cappy-worker "+path {
			t.Errorf("cappy-worker %s resolves; it is the desk's, chat's and the API's", path)
		}
	}
}

// TestEveryVerbIsListedUnderOneHeading: cappy-worker's areas are its verbs, so
// it declares no topics and --help lists every visible verb under the one
// plain heading internal/platform/cli draws for such a tree.
func TestEveryVerbIsListedUnderOneHeading(t *testing.T) {
	root := newRootCmd()
	if groups := root.Groups(); len(groups) != 0 {
		t.Errorf("the root declares %d topics, want none: each area is already its own verb", len(groups))
	}

	var stdout, stderr bytes.Buffer
	execute([]string{"--help"}, &stdout, &stderr)
	help := stdout.String()
	if strings.Count(help, "Commands:") != 1 || strings.Contains(help, "Other commands:") {
		t.Errorf("--help = %q, want one plain Commands heading", help)
	}
	for _, cmd := range root.Commands() {
		if cmd.IsAvailableCommand() && !strings.Contains(help, "\n  "+cmd.Name()+" ") {
			t.Errorf("--help does not list %s", cmd.Name())
		}
	}
}

// TestAJobProfileRunIsASCIIWithNoBanner: a hosted stderr is a log pipeline's,
// so a Job draws no banner, and every byte it writes is ASCII, which no mark is.
func TestAJobProfileRunIsASCIIWithNoBanner(t *testing.T) {
	t.Setenv(runtime.EnvProfile, runtime.Job.String())

	var stdout, stderr bytes.Buffer
	execute([]string{"nosuchcommand"}, &stdout, &stderr)

	for _, stream := range []string{stdout.String(), stderr.String()} {
		if i := strings.IndexFunc(stream, func(r rune) bool { return r > unicode.MaxASCII }); i >= 0 {
			t.Errorf("non-ASCII at byte %d of %q", i, stream)
		}
	}
}
