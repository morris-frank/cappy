// Command cappy-corpus is the composition root for capture and publication:
// `capture` (`pull` and its sources, `sweep`, `record`), `corpus`
// (`search`, `purge`, `override`, `overrides`, `tag`, `tags`, `rebuild`,
// `duplicates`), `grant` (`grade`, `comply`, `backtest`, `watch`) and bare
// `serve`. A bare invocation is `capture pull`.
//
// The verbs' renames never reached the run log's Tool string: the archive
// spans 31 `mario meetings` runs, and a rename there would make one capability
// read as two.
//
// It is one of the estate's three composition roots, and AGENTS.md's rule
// about those is that convenience does not earn one. This binary's claim is
// the strongest in the estate: **it alone holds the tenant credentials.** The operator's Graph sign-in
// (CAPPY_MSGRAPH_TENANT_ID, CAPPY_MSGRAPH_CLIENT_ID and a Keychain refresh
// token), CAPPY_HUBSPOT_TOKEN, CAPPY_SLACK_TOKEN, CAPPY_ZOTERO_API_KEY and
// CAPPY_JAMIE_API_KEY are reachable through seven tenant connectors —
// internal/intake/adapter/{msgraph,teams,onedrive,hubspot,slack,zotero,jamie}
// — as CAPPY_NCBI_API_KEY is through the literature capture, and with the sweep here,
// "the binary that launches agents cannot sweep the tenant" is a property of
// the import graph rather than of a wiring decision one line could revise.
//
// That property is held by a depguard rule and a test rather than by this file's
// existence. `no-tenant-connectors` denies those eight adapters to every
// binary but this one, written by negating cmd/cappy-corpus rather than by naming
// today's binaries, so a new composition root is covered the day it exists —
// and it is the rule the boundary actually consists of, because without it the
// split is eleven files somebody moved and one import undoes it in silence.
// TestBinaryLinks is the mirror: this binary launches no agent, serves no
// surface but the corpus (public, and behind IAP the attendee rule's team
// corpus, with its transcript writes), replaces no binary and
// reaches no git checkout. That last deny is
// whole again — it was narrowed while `corpus-publish` read a vault and wrote a
// checkout, and the projection it narrowed for no longer exists. scripts/lint-boundaries.sh proves the rule can fail.
//
// # What this binary weakens, stated rather than papered over
//
// AGENTS.md says capture and publication are two operations because they run in
// two places: the sweep is hosted, where there is no vault, and the vault is on
// a workstation, which must not sweep. The workstation no longer publishes a
// vault through this binary — cappy renders each reader's from hosted custody,
// and a workstation pulls no hosted source — but the note publisher is still
// *in* it: `corpus override`, `corpus purge` and the page's transcript
// filing restate a meeting's note where CAPPY_VAULT_DIR names a vault. So the
// artifact a Cloud Run job runs against Slack, Zotero and the public sources
// still contains that publisher, and the artifact an operator runs on the
// workstation still contains every tenant credential's adapter.
//
// Nothing in the estate is worse than it was — a single `mario` had both too —
// but this binary's own claim is narrower than it looks, and the narrowing is
// worth naming: what the boundary buys is that *cappy-worker* cannot sweep, not
// that a sweep cannot publish. The two capabilities still separate at run time
// by which command is invoked and which credentials the deployment holds, which
// is exactly the "must be configured not to" that AGENTS.md rejects as a
// boundary.
//
// What would fix it is deleting that publisher rather than splitting it off:
// `capture render` went to cappy on 2026-11-14, `capture copy` and a
// workstation's meeting rebuild went with the local corpus, and what remains
// writes notes for the three verbs above alone. It is not done here because
// whether they should stop restating a vault an operator names is a product
// decision, not a cleanup.
//
// What this `main` owes, because nothing shared can reach into a `main`
// package, is its own copy of the interaction-contract walk
// (interaction_test.go), its own conformance walk against its own surface
// (console_test.go), and the run-store test helpers (runstore_test.go). The
// machinery those run on — the exit-code table, the error classifier, the arity
// helpers, the catalogue-driven command builder and the run loop — is
// internal/platform/cli's, and this file passes in the two things that
// genuinely differ: the name that prefixes an error, and the surface its
// catalogue rows are read on. It also owes its own entry in TestBinaryLinks, and
// its conformance walk carries a not-empty guard, because an empty set
// conforms to an empty one. It owes nothing to mise.toml, whose build is
// ./cmd/....
//
// # The rule a root exists by
//
// Two operations share a binary only while nothing checkable separates them.
// What earns a root is a boundary a wiring decision cannot hold, and both kinds
// are properties of the import graph rather than preferences: an access
// boundary (what an artifact can reach — a credential, a write path, a corpus)
// and a build-and-link boundary (what an artifact is). Inside one binary
// neither is expressible: a binary that composes every write path can only be
// configured not to use one, and that is a line somebody revises. Refused: a
// root because a subcommand felt crowded, or because a capability felt like it
// deserved its own name.
//
// This root's claim is credential absence, wide. Six adapters resolve
// CAPPY_MSGRAPH_*, CAPPY_HUBSPOT_TOKEN, CAPPY_SLACK_TOKEN,
// CAPPY_ZOTERO_API_KEY, CAPPY_JAMIE_API_KEY and CAPPY_NCBI_API_KEY, and eight
// packages are denied and not six: teams and onedrive re-link Graph, and depguard sees only direct
// imports. Each root has
// a *-only mirror saying what its own binary may link; the negated
// no-tenant-connectors is needed because a mirror cannot say that a package
// lives in exactly one binary, and without it one import undoes the split in
// silence, compiles, and runs.
//
// What this costs: the enforcement is N binaries × M contexts, maintained by
// hand. A new context is two edits; a third root is a third column across
// every context at once. What would fix it is one declared table generating
// the depguard blocks. What should trigger doing it is a third root, or the
// first time a context is added and a mirror is missed in review rather than
// caught by the script. Not before: a generator whose output nobody reads is a
// worse boundary than two lists somebody edits.
//
// And what a boundary is not: Go cannot prevent a side effect, and no
// interface here is provably pure. What is left in these claims is the import
// graph and nothing else.
package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"

	// The zone database, embedded. A meeting's calendar date is resolved in the
	// operator's zone (internal/meeting/domain.DefaultZone), and on a host with
	// no zoneinfo — deploy/job's distroless static base is exactly that —
	// LoadLocation would otherwise fail and every evening meeting would land on
	// the wrong day. It travelled here with the sweep: this is the binary that
	// resolves a calendar date, and the failure it prevents is a wrong date on
	// a published note rather than a crash.
	_ "time/tzdata"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/envfile"
	"github.com/morris-frank/cappy/internal/platform/oldnames"
)

// The interaction contract's exit codes, this binary's names for the shared
// table in internal/platform/cli.
//
// Exit 3, "user declined", is absent: no command here asks a question. The
// nearest thing is a refresh of meeting bytes a source has revised, and that is
// fail-closed rather than a prompt — it comes back as exit 4 with
// the --on-changed policy the operator did not state. Absent from this list is
// not absent from the contract: the table is whole in cli, and this is the
// subset these commands can return.
const (
	exitOK                    = cli.ExitOK
	exitCapabilityFailure     = cli.ExitCapabilityFailure
	exitInvalidInvocation     = cli.ExitInvalidInvocation
	exitDependencyUnavailable = cli.ExitDependencyUnavailable
	exitConflict              = cli.ExitConflict
	exitInterrupted           = cli.ExitInterrupted
)

// version is what `cappy-corpus --version` reports, stamped by scripts/deploy.sh's
// local build and deploy/job/Dockerfile's, and "dev" everywhere else, as
// cappy-worker's is. A flag, never a subcommand, so the catalogue stays the one
// list of what cappy does.
var version = "dev"

func main() {
	os.Exit(execute(os.Args[1:], os.Stdout, os.Stderr))
}

// execute builds the command tree and runs it under a root context that is
// cancelled on SIGINT or SIGTERM, returning a process exit code. Factored out
// of main so tests can drive it without os.Exit.
//
// The root context is what makes a sweep interruptible: a tenant refresh holds
// a lease and spends many minutes against Graph, and the adapters' ctx.Err()
// checks can only observe a cancellation that reaches them from here.
func execute(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return run(ctx, args, stdout, stderr)
}

// tagline is the one line the banner prints under the title. A const rather
// than a literal in the Binary below because the interaction-contract walk
// asserts the banner carries *this* binary's line, and two spellings of it
// would let the walk pass while the banner said something else.
const tagline = "capture and publication"

// envFileName is a workstation's cappy-corpus environment, under
// $HOME/.config/cappy/ as worker.env and cappy.env are theirs: the tenant
// keys this binary alone spends, so no shell wrapper has to load a checkout's
// mise env for it. Hosted, the file is absent and that is silence.
const envFileName = "corpus.env"

// run hands the tree to the shared run loop.
//
// `serve` is the one long-lived command: it answers until it is signalled,
// and a long-lived process is a daemon whether or not the unit file says so.
// Nothing about a host detects that, so the command declares it. Every other
// command carries no annotation, and cli.ProfileFor falls through to
// runtime.Detect, which is what TestMeetingsExitCodeDependsOnTheProfile asserts
// against — it sets CAPPY_PROFILE, and Detect reads it.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	// Before the tree is built, so a flag's default and the profile read it
	// too; a refusal is returned by the root, before any command runs.
	envErr := errors.New("no home directory to find " + envFileName + " in")
	if home, err := os.UserHomeDir(); err == nil {
		envErr = loadEnvFiles(home, envFileName)
	}
	// After the env file, which may name the projection's database.
	ctx = withProjection(ctx)
	root := newRootCmd()
	if envErr != nil {
		root.PersistentPreRunE = func(*cobra.Command, []string) error { return envErr }
	}
	return cli.Run(ctx, cli.Binary{
		Name:    "cappy-corpus",
		Title:   "cappy-corpus",
		Mark:    mark,
		Root:    root,
		Tagline: tagline,
	}, args, stdout, stderr)
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "cappy-corpus",
		Short:         "Capture from Teams, HubSpot and Slack, and publish the notes they become.",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	pullCmd := newPullCmd()
	// A bare `cappy-corpus` is a bare `capture pull`, so the job that ran a bare
	// `cappy-corpus` before the verb map still sweeps and nothing outside this
	// repository has to change for it. On a workstation that is exit 2 naming
	// cappy's capture render, never a sweep.
	root.RunE = pullCmd.RunE
	// A runnable root swallows Cobra's own "unknown command" path: a name
	// Cobra cannot resolve to a subcommand arrives here as a positional
	// argument instead, so this validator restores that message as exit 2
	// with usage, which is what the interaction contract's tree walk requires.
	root.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return nil
		}
		return cli.InvalidInvocation(cmd, "unknown command %q for %q", args[0], cmd.CommandPath())
	}

	captures := []*cobra.Command{pullCmd, newSweepCmd(), newRecordCmd()}
	corpus := []*cobra.Command{
		newCorpusSearchCmd(), newPurgeCmd(),
		newOverrideCmd(), newOverridesCmd(), newTranscriptCmd(), newReindexCmd(), newProjectionCmd(), newTwinsCmd(),
	}

	// The topics `--help` lists under, and the one list that decides them. A
	// group is this binary's to declare — internal/platform/cli renders
	// whatever a root declared and invents no taxonomy. **A path is
	// area-first, `<area> <action>`**, as cappy-worker's and cappy's are, and each
	// area is one topic: capture is what takes custody, corpus what reads,
	// derives and corrects what is held. Bare at the root are only the server, `serve`, and
	// the lifecycle verb, `install`, which schedules captures.
	//
	// A verb added without a group is listed last under "Other commands"
	// rather than dropped, and TestEveryVerbIsListedUnderATopic is what makes
	// that visible before an operator finds it.
	for _, topic := range []struct {
		id, title string
		commands  []*cobra.Command
	}{
		{"capture", "Capture", []*cobra.Command{
			cli.Area("capture", "Take custody from a source", captures...),
		}},
		{"corpus", "Corpus", []*cobra.Command{
			cli.Area("corpus", "Search, derive and correct the corpus cappy holds", corpus...), newServeCmd(),
		}},
		{"grant", "Grant", []*cobra.Command{
			cli.Area("grant", "Grade, check and measure grant drafts against a funder's rules, or watch open calls", newGrantGradeCmd(), newGrantComplyCmd(), newGrantBacktestCmd(), newGrantWatchCmd()),
		}},
	} {
		root.AddGroup(&cobra.Group{ID: topic.id, Title: topic.title})
		for _, cmd := range topic.commands {
			cmd.GroupID = topic.id
			root.AddCommand(cmd)
		}
	}
	return root
}

// loadEnvFiles loads name from the new config directory, then its old name
// from the old one (oldnames.EnvFiles), and reads each MARIO_ variable as its
// CAPPY_ one. Nothing here moves the old directory: on the worker its host
// still mounts it.
func loadEnvFiles(home, name string) error {
	for _, path := range oldnames.EnvFiles(home, name) {
		if err := envfile.Load(path, os.LookupEnv, os.Setenv); err != nil {
			return err
		}
	}
	return oldnames.Bridge(os.Environ(), os.LookupEnv, os.Setenv)
}
