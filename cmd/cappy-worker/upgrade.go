package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/selfupdate"
	"github.com/morris-frank/cappy/internal/platform/selfupdate/build"
	"github.com/morris-frank/cappy/internal/platform/selfupdate/handover"
	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
)

// servePIDFile is where `cappy-worker watch` records itself, under the data root
// rather than anywhere conventional: the daemon and the terminal invocation
// that signals it already agree about CAPPY_DATA_DIR, and /var/run is not
// writable by every runtime cappy is started under.
const servePIDFile = "serve.pid"

// Self-upgrade: the composition around internal/platform/selfupdate.
//
// One operation, two entry points, one meaning — the daemon replaces its own
// process image with a newer binary, and nothing else restarts. From chat the
// daemon is this process, so it hands over directly; from a terminal it is
// another process, so this one installs the binary and signals it. Both refuse
// while an agent run is claimed, because a handover kills the launcher and one
// launch writes one run: an agent whose daemon vanished records nothing at all.
//
// What is deliberately not here is the build. Cappy does not compile itself: a
// candidate arrives at `<live>.new` because an agent — or an operator — put it
// there, which keeps "what is about to become the daemon" a thing somebody
// staged rather than a thing this command inferred from a checkout.
func newUpgradeCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "upgrade")
	cmd.Long = "Install the staged cappy-worker binary and hand the running daemon over to it.\n\n" +
		"The candidate is $HOME/bin/cappy-worker.new. Stage one yourself to install exactly those bytes; with nothing " +
		"staged, cappy-worker builds origin/main out of the workspace's own cappy checkout — the ref, never that " +
		"checkout's working tree, which on a machine that runs agents is on whatever branch the last task left. " +
		"It is run once before it is installed, and the binary it replaces is kept at $HOME/bin/cappy-worker.prev " +
		"so a rollback is a move and a restart.\n\n" +
		"The handover is execve: same process, same pid, same open volume. No container restarts and no " +
		"supervisor is involved, which is also why it refuses while any agent run is still claimed."
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return upgrade(cmd.Context(), cmd.OutOrStdout())
	}
	return cmd
}

func upgrade(ctx context.Context, stdout io.Writer) error {
	svc, pidFile, err := upgradeService(ctx)
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}

	installed, err := svc.Prepare(ctx)
	switch {
	case errors.Is(err, selfupdate.ErrNoCandidate):
		return cli.NewExitError(exitDependencyUnavailable, err)
	case errors.Is(err, selfupdate.ErrBusy):
		return cli.NewExitError(exitConflict, err)
	case err != nil:
		return err
	}
	cli.Writef(stdout, "installed cappy-worker %s\n", installed)
	if err := linkOldName(svc.Live); err != nil {
		return err
	}

	pid, err := handover.Signal(pidFile)
	if errors.Is(err, handover.ErrNoDaemon) {
		// Not a failure: the install happened, and the next start runs it.
		// Reporting it as one would make `cappy-worker upgrade` on a workstation
		// look broken for doing exactly what it was asked.
		cli.Writef(stdout, "no daemon to hand over; the next start runs it\n")
		return nil
	}
	if err != nil {
		return err
	}
	cli.Writef(stdout, "handed pid %d over to it\n", pid)
	return nil
}

// upgradeService builds the capability and returns it with the pid file that
// reaches the daemon. Both entry points compose it here so the live path, the
// check and the busy gate cannot differ between a chat message and a terminal.
func upgradeService(ctx context.Context) (selfupdate.Service, string, error) {
	live, err := livePath()
	if err != nil {
		return selfupdate.Service{}, "", err
	}
	dirs, err := agentRunDirs()
	if err != nil {
		return selfupdate.Service{}, "", err
	}
	svc := selfupdate.Service{
		Live:     live,
		Check:    selfupdate.CommandChecker{},
		Handover: handover.Exec{},
		// cappy's own checkout is wherever the workspace says it is: one
		// root, and a repository's name is where it sits under it. There
		// is no second setting naming this directory, and the ref is
		// origin/main rather than that checkout's branch — see
		// build.DefaultRef for why that distinction is the whole
		// point of building here at all.
		Build: build.SourceBuilder{Dir: filepath.Join(workspaceapp.Root(), "morris-frank", "cappy")},
	}
	// A queue cappy cannot open is not a reason to refuse an upgrade, but it
	// is a reason not to claim the gate ran: without it the service keeps a
	// nil Busy and says so in the log rather than reporting an idle machine
	// it never asked about.
	if queue, err := launchQueue(dirs); err == nil {
		svc.Busy = queueBusy{queue: queue}
	} else {
		slog.WarnContext(ctx, "upgrade: no queue to check for running agents", "err", err)
	}
	return svc, filepath.Join(dirs.dataDir, servePIDFile), nil
}

// queueBusy answers the busy gate from the queue's own reconciliation, the one
// the tasks tab and chat's /tasks read as running: claims in started/ minus the ones the run log says have finished. A
// raw directory count would report every task ever claimed as running and no
// upgrade would ever be allowed.
type queueBusy struct{ queue adapter.Queue }

func (q queueBusy) Running(ctx context.Context) (int, error) {
	running, err := q.queue.ListRunning(ctx)
	if err != nil {
		return 0, err
	}
	return len(running), nil
}

// livePath is where a self-installed cappy-worker lives: $HOME/bin/cappy-worker.
// Nothing configures it, and that is deliberate: it is a fact about $HOME,
// not an environment variable that can disagree with it.
//
// It was internal/platform/selfupdate.LivePath, which put one binary's path
// inside shared machinery. Service.Live is a field, so the machinery no longer
// has an opinion about whose binary it is installing.
//
// It was $HOME/bin/mario, then $HOME/bin/rosalina (see linkOldName).
//
// On the containerised worker it is the image's pinned binary instead, so
// chained steps run the release the image carries and an upgrade there fails
// rather than diverging from it.
func livePath() (string, error) {
	if os.Getenv(envAgentContainers) == "1" {
		return imageWorker, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("upgrade: no home directory to install into: %w", err)
	}
	return filepath.Join(home, "bin", "cappy-worker"), nil
}

// linkOldName points $HOME/bin/rosalina, the worker's name before vN, at the
// cappy-worker just installed, so a unit or a shell that still starts the old
// path runs the new binary; the next start of anything finds both. Nothing on
// the containerised worker has that path, so it is a no-op there. Drop it with
// the CAPPY_ env fallback.
func linkOldName(live string) error {
	old := filepath.Join(filepath.Dir(live), "rosalina")
	if fi, err := os.Lstat(old); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	tmp := old + ".link"
	_ = os.Remove(tmp)
	if err := os.Symlink(filepath.Base(live), tmp); err != nil {
		return fmt.Errorf("upgrade: link the old name to %s: %w", live, err)
	}
	return os.Rename(tmp, old)
}
