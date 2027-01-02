// Command cappy is the desk client a dev installs: the hotkeys,
// desktop notifications, playback and the
// `launch` board, each a call to a worker's API. A bare invocation at a
// terminal opens `launch`.
//
// Every operation is the active worker's API row of the same name, its live
// state that worker's /v1/events, and a result naming a local destination is
// applied there (worker.go, speech.go).
//
// It holds no credential, and that is the boundary it is a root for: every
// speech, model, GitHub, Linear and Slack key stays in cmd/cappy-worker, the
// worker, and TestBinaryLinks is what keeps every package that spends one
// out of its link graph. So cappy reads nothing a worker owns from
// disk — not the task library, the run log or the rotation — and a worker
// that cannot be reached is said in words rather than answered from a file.
// It keeps nothing of the worker's either: a recording lives in a temporary
// file until the worker has it. What it keeps is what the reader was given:
// the team vault's checkout, reached as the dev with the
// dev's own IAP token, which git-credential hands a plain git too.
// `cappy watch` keeps that checkout (vault_sync.go's header), a conflict never
// a marker (teamvault/app's Merge), and of the vault root owns only the files
// team/_root/MANIFEST lists (vault_root.go, teamvault/app's InstallRoot,
// domain.Manifest).
// And it renders what the dev's IAP identity may read from `cappy-corpus serve`:
// `capture render` writes it into the vault root's meetings/, never into git
// (vault_changes.go, publish.go's projectionRoot),
// and in the same pass serve's other documents beside it, those MayRead gives
// the dev and nothing new, rendering and pruning only as library.go says, that
// half also on pollLibrary's poll.
//
// Its launchd environment is env.go's envFileName, and who it says the dev is
// to a hosted cappy is tokenSource's.
//
// It links the desk's cgo — the hotkey, the menu bar, the
// Launchpad's host load — on darwin, so the release builds it natively per target.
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
	"github.com/morris-frank/cappy/internal/platform/oldnames"
)

// version is what `cappy --version` reports, stamped by the release
// workflow and "dev" everywhere else, as cappy-worker's is. A flag, never a
// subcommand, so the catalogue stays the one list of what cappy does.
var version = "dev"

func main() {
	os.Exit(execute(os.Args[1:], os.Stdout, os.Stderr))
}

func execute(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Before the tree is built, so a flag's default and the profile read it
	// too; a refusal is returned by the root, before any command runs.
	envErr := errors.New("no home directory to find " + envFileName + " in")
	if home, err := os.UserHomeDir(); err == nil {
		if envErr = loadEnvFile(home, os.LookupEnv, os.Setenv); envErr == nil {
			envErr = oldnames.Bridge(os.Environ(), os.LookupEnv, os.Setenv)
		}
		if envErr == nil {
			envErr = deriveEnv(home, os.LookupEnv, os.Setenv)
		}
	}
	root := newRootCmd()
	if envErr != nil {
		root.PersistentPreRunE = func(*cobra.Command, []string) error { return envErr }
	}
	return cli.Run(ctx, cli.Binary{
		Name:    "cappy",
		Title:   "Cappy",
		Mark:    mark,
		Root:    root,
		Tagline: "the desk, on a worker's API",
	}, args, stdout, stderr)
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "cappy",
		Short:         "The desk: the board, speech and dictation, on a worker's API.",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	launch := newLaunchCmd()
	// Bare is launch, at a terminal or piped, as cappy-corpus's bare is its
	// launch: there is no reading of `cappy` that wants the list instead,
	// save Cappy.app opened from Finder, which is setup or the desk (firstopen.go).
	root.RunE = func(cmd *cobra.Command, args []string) error {
		switch open, plist := bareOpens(cmd); open {
		case openSetup:
			return localFirstOpen(cmd)
		case openDesk:
			return startDesk(cmd.Context(), plist)
		}
		return launch.RunE(cmd, args)
	}
	root.Args = cli.NoArgs()
	root.Annotations = launch.Annotations
	root.Flags().AddFlagSet(launch.Flags())

	// A path is area-first, `<area> <action>`, one topic per area, as
	// cappy-worker's are (its newRootCmd says why); bare under "Desk" are only
	// the full screen, the lifecycle verbs and git's protocol.
	for _, topic := range []struct {
		id, title string
		commands  []*cobra.Command
	}{
		{"speech", "Speech", []*cobra.Command{
			cli.Area("speech", "Say text aloud, narrate it, voice a transcript, or choose the speech model", newSpeakCmd(), newExplainCmd(), newDialogueCmd(), newRevoiceCmd(), newSpeechModelCmd()),
		}},
		{"recording", "Recordings", []*cobra.Command{
			cli.Area("recording", "Transcribe a recording, clean it into text, turn it into work, or score transcripts",
				newTranscribeCmd(), newDictateCmd(), newDispatchCmd(), newRouteCmd(), newScoreCmd(), newGoldCmd()),
		}},
		{"backlog", "Backlog", []*cobra.Command{
			cli.Area("backlog", "Write a task down on the worker, list the open ones, or forget one", newSaveCmd(), newBacklogListCmd(), newBacklogDeleteCmd()),
		}},
		{"session", "Sessions", []*cobra.Command{
			cli.Area("session", "Bring an agent session forward on this desktop, or send the ended ones to the corpus", newOpenCmd(), newSessionPushCmd()),
		}},
		{"account", "Accounts", []*cobra.Command{
			cli.Area("account", "Hand the worker this desk's Claude quota readings", newQuotaPushCmd()),
		}},
		{"capture", "Capture", []*cobra.Command{
			cli.Area("capture", "Render hosted custody into the vault", newPublishCmd()),
		}},
		{"corpus", "Corpus", []*cobra.Command{newSearchCmd(), newListCmd(), newFetchCmd()}},
		{"desk", "Desk", []*cobra.Command{launch, newSetupCmd(), newWatchCmd(), newInstallCmd(), newWorkerCmd(), newUpgradeCmd(), newVaultCmd(), newGitCredentialCmd(), newLoginCmd()}},
	} {
		root.AddGroup(&cobra.Group{ID: topic.id, Title: topic.title})
		for _, cmd := range topic.commands {
			cmd.GroupID = topic.id
			root.AddCommand(cmd)
		}
	}
	return root
}
