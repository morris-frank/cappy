// Command cappy-worker is the credentialed worker: the speech transforms, the
// task library and the agents it launches, the subscriptions, the daemon and
// its API, and the self-upgrade. A bare invocation prints `--help`.
//
// It also composes the agent runner, and does not offer a verb for it. Ten
// commands were trimmed on 2026-09-15 — `run`, `queue`, `save`, `tasks`,
// `projects`, `cancel`, `clean` and `doctor` left with no terminal binding,
// `compose` and `rewrite` deleted outright — because the run log covering the
// month they existed records zero agent launches from any surface. **None of
// that made them chat's.** A surface is a way in to the catalogue and not a
// toolbox of its own: the rows are still there, the rules are still
// agentrun/app's, and `serve` — started from this binary — is what makes them
// reachable. What was removed is eight lines of `--help` for a queue nobody
// drove from here, and adding one back is a Binding and a command. `run`,
// `queue`, `cancel` and `clean` later lost their rows too, on 2026-09-24, once
// a bare chat message dispatched; `save` came back as `tasks add`.
//
// It is what is left of `mario` after the splits that held, and the name
// changed with the shape. There is no binary called `mario` any more — cappy is
// the repository and the module path — because "the CLI" had stopped naming one
// thing: every binary here is a Cobra tree, and a surface is one place
// an operation can be offered from.
//
// Somebody can be handed it and run agents without
// holding a tenant credential, and TestBinaryLinks is what
// makes that a property of the import graph rather than of this file's list of
// subcommands.
//
// "Or a speech vendor key" used to be in that sentence and is not any more.
// cmd/noteblock held `speak` and `transcribe` on the claim that the binary an
// operator runs all day must not be able to spend money at a priced endpoint —
// and the claim was true, but it priced a whole composition root and its
// interaction-contract walk against two commands that resolve a key through
// internal/platform/secrets and exit 4 when there is none. An absent key is
// already the refusal; a second binary was a second place to look for it. What
// is gone with `no-speech-vendors` is the guarantee that an import cannot bring
// the adapter back here — that was real, and it is the cost of this fold rather
// than something the fold pretends away.
//
// The desk is not here. The hotkeys,
// desktop notifications, playback and the `launch` board are cmd/cappy's, a
// client of this binary's API holding no credential, so the worker on a VM
// serves exactly what one on a laptop does and this build links no desk cgo
// on either platform. Before 2026-10-04 they were here, and cappy-worker was the
// cgo artifact the release built on a macOS runner; now cappy is.
//
// No `time/tzdata`, and it left with the sweep. The embedded zone database was
// here for one caller — a meeting's calendar date resolved in
// internal/meeting/domain.DefaultZone — and TestBinaryLinks now denies this
// binary that context, so the import would be 413 KB of a released asset
// justified by a code path the test forbids it to link. It belongs to
// cmd/cappy-corpus, which makes the only time.LoadLocation call in the tree.
//
// As a composition root, cappy-worker is not a boundary at all, and is named as
// such. What makes it shareable is what is absent: no tenant connector, which
// is a consequence of cappy-corpus's split. It earns no root — it is the root the
// other was carved out of. Its TestBinaryLinks entry exists anyway, because
// a list nobody checks grows back.
//
// The estate was five roots, and three left. One build-and-link claim was
// measurably false, as above; noteblock's was real but bought nothing a deny
// could not; the other two binaries were retired. The folds are the
// evidence for the rule, not exceptions to it — a boundary nothing checks is
// files somebody moved. cappy is a root by the other measure: it holds no
// credential, and TestBinaryLinks is what makes that checkable.
package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/envfile"
	"github.com/morris-frank/cappy/internal/platform/oldnames"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// version is what `cappy-worker --version` reports. It is stamped at build time —
// `-X main.version=$(git describe)` in scripts/deploy.sh's local and worker
// builds, since cappy and not cappy-worker is the released asset — and stays "dev"
// for every other build, including a plain `mise run build`. That asymmetry is the point: a binary that cannot be traced back to
// a tag should say so rather than name a version it might not be.
var version = "dev"

// The interaction contract's exit codes, this binary's names for the shared
// table in internal/platform/cli. AGENTS.md states the contract; that package
// is it in code, and these are the names the commands below read.
//
// Bound rather than restated: a value cannot drift from the contract, and a
// name bound to a constant that stopped existing does not compile.
const (
	exitOK                    = cli.ExitOK
	exitCapabilityFailure     = cli.ExitCapabilityFailure
	exitInvalidInvocation     = cli.ExitInvalidInvocation
	exitUserDeclined          = cli.ExitUserDeclined
	exitDependencyUnavailable = cli.ExitDependencyUnavailable
	exitConflict              = cli.ExitConflict
	exitInterrupted           = cli.ExitInterrupted
)

func main() {
	os.Exit(execute(os.Args[1:], os.Stdout, os.Stderr))
}

// execute builds the command tree and runs it under a root context that is
// cancelled on SIGINT or SIGTERM, returning a process exit code. It is factored
// out of main so tests can drive it without os.Exit.
//
// That root context is what finally arms the ctx.Err() checks the adapters
// already contain — including assemblyai's poll loop, which handled ctx.Done()
// correctly but could never observe it, because every command used to construct
// its own context.Background().
func execute(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return run(ctx, args, stdout, stderr)
}

// workerEnvFile is the worker's own environment file, under $HOME/.config/cappy/
// as cappy.env is the desk's. Read before Secret Manager's, so a key it holds wins as the VM
// unit's worker.env does; an absent file is silence, as it is on the VM.
const workerEnvFile = "worker.env"

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	// Before the tree is built, so a flag's default and the profile read it
	// too; a refusal is returned by the root, before any command runs.
	envErr := errors.New("no home directory to find " + workerEnvFile + " in")
	if home, err := os.UserHomeDir(); err == nil {
		envErr = loadEnvFiles(home, workerEnvFile)
	}
	fetchWorkerSecrets(ctx, secrets.MetadataURL, func(project string) secrets.Store { return secretManager(project) })
	exportGitHubToken()
	root := newRootCmd()
	if envErr != nil {
		root.PersistentPreRunE = func(*cobra.Command, []string) error { return envErr }
	}
	return cli.Run(ctx, cli.Binary{
		Name:    "cappy-worker",
		Title:   "cappy-worker",
		Mark:    mark,
		Root:    root,
		Tagline: "the worker: speech, tasks, and the daemon",
	}, args, stdout, stderr)
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "cappy-worker",
		Short: "The worker: speech, the task library, subscriptions, and the daemon.",
		// Cobra turns this into a `--version` flag and nothing else — no
		// `version` subcommand — so the catalogue stays the one list of what
		// cappy-worker *does*. Asking a binary what it is is not an operation.
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	// cappy-corpus's verbs are cmd/cappy-corpus's, for the same shape of reason
	// and a larger claim: they left with CAPPY_MSGRAPH_*, CAPPY_HUBSPOT_TOKEN
	// and CAPPY_SLACK_TOKEN, so the binary that launches agents can no longer
	// sweep the tenant. `no-tenant-connectors` is what makes that a property
	// of the import graph rather than of this list.
	//
	// **A path is area-first, `<area> <action>`**: the backlog of saved
	// tasks, a session, an agent, the workspace, an account, and the loop.
	// Speech and a recording are the desk's to type and chat's and the API's
	// to send, and have no path here. Verb-first (`delete branch`, `list runs`) was rejected because it
	// scatters one area across every verb's parent. Bare at the root are only
	// the lifecycle verbs, full screens, servers and git's protocol — here
	// `watch`, `install` and `upgrade`.
	//
	// No topic is declared: each area is already one verb, so a heading per
	// area only repeated it, and internal/platform/cli draws its one plain
	// heading for a tree declaring none (TestEveryVerbIsListedUnderOneHeading).
	root.AddCommand(
		cli.Area("backlog", "Write saved tasks down, finish and schedule them",
			newDictateTaskCmd(), newTaskDoneCmd(), newTaskScheduleCmd(), newTaskSchedulesCmd(), newTaskUnscheduleCmd()),
		cli.Area("session", "Start an agent session as one of the rotation's accounts", newRunAsCmd()),
		cli.Area("agent", "Run an agent as this user, as the hosted worker starts a saved task", newAgentLaunchCmd()),
		cli.Area("github", "Hand gh and git the worker's GitHub App credential", newGitHubTokenCmd()),
		cli.Area("account", "Show what a launch would be paid for, and the runs recorded", newQuotaCmd(), newRunsCmd()),
		cli.Area("loop", "Run the work loop's steps and batches, and brief them",
			newPassCmd(), cli.Area("start", "Start the work loop's implementing agents", newWaveCmd()),
			newBriefCmd()),
		newServeCmd(), newUpgradeCmd(),
	)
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
