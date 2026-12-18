package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/launchpad/adapter/focus"
	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// newOpenCmd is `cappy session focus <session-id>`: a session reached by its id.
//
// It resolves the session from the worker's board — the sessions its
// workspace walk finds — and hands it to focusAction, the focus port,
// so the harness's [focus] strategy decides how it is reached. It writes
// nothing: bringing a window forward is not work. A session on a remote
// worker's machine is opened there, over ssh in a new pane (openRemote).
func newOpenCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "session-focus")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		w, err := newWorker(os.Getenv)
		if err != nil {
			return err
		}
		return focusSession(cmd.Context(), w, newBoardReader(w), args[0])
	}
	return cmd
}

// focusSession is session-focus on the active worker: this desk's session
// through the focus port, a remote worker's over ssh in a new pane.
func focusSession(ctx context.Context, w *worker, boards *boardReader, id string) error {
	if !w.workers.active().local() {
		return openRemote(ctx, w, focusAction(), id, exec.LookPath)
	}
	return openSession(ctx, workerSessions(boards), focusAction(), id)
}

// located is the worker's session-locate answer: where a session is
// reopened by hand. Every path in it is the worker's, and none is made here.
type located struct {
	Host, Zone, Project, Dir, Command string
}

// openRemote opens a session on a remote worker in a new pane, the
// terminal handed to its harness there: the worker says where, and the run
// log is its own, so nothing is recorded here. A worker that no longer knows
// the session says so in its words; a desk lacking ssh's tool is exit 4.
func openRemote(ctx context.Context, w *worker, f launchpadapp.Focus, id string, lookPath func(string) (string, error)) error {
	opener, ok := f.(interface {
		OpenLine(ctx context.Context, line string) error
	})
	if !ok {
		return cli.NewExitError(cli.ExitDependencyUnavailable,
			fmt.Errorf("open %s: %w: %s is a template for this desk's sessions, not a remote worker's", id, focus.ErrUnreachable, envFocus))
	}
	a, err := w.readNamed(ctx, "session-locate", id)
	if err != nil {
		return err
	}
	var at located
	if err := json.Unmarshal(a.Data, &at); err != nil || at.Host == "" || at.Dir == "" || at.Command == "" {
		return fmt.Errorf("open %s: the worker's answer names no host, directory and command: %s", id, a.Data)
	}
	line, err := sshLine(w.workers.active(), at, lookPath)
	if err != nil {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("open %s: %w", id, err))
	}
	err = opener.OpenLine(ctx, line)
	if errors.Is(err, focus.ErrUnreachable) {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("open %s: %w", id, err))
	}
	return err
}

// sshLine is the line a new pane types to reach the session: `gcloud compute
// ssh --tunnel-through-iap` for a worker behind IAP, plain `ssh -t` for any
// other remote one, cd'ing into the worker's directory and running its
// resume command there, and saying so where the host did not answer.
//
// It shells out, typed into the dev's own pane, for three gaps: x/crypto/ssh
// would be a client of cappy's in place of the terminal the dev works in; the
// VM has no external IP, and the IAP tunnel and the OS Login key gcloud
// registers to the dev's own identity, no key distributed, are gcloud's alone;
// and the pane is the terminal, so the board's never is. ssh exits 255 for a
// host it could not reach, and gcloud passes that through.
func sshLine(t workerTarget, at located, lookPath func(string) (string, error)) (string, error) {
	remote := quote("cd " + quote(at.Dir) + " && " + at.Command)
	tool, line := "ssh", "ssh -t "+quote(at.Host)+" "+remote
	if t.iap {
		if at.Zone == "" || at.Project == "" {
			return "", fmt.Errorf("the worker %s is behind IAP and did not say its zone and project, so it is no GCE instance gcloud can reach", t)
		}
		tool = "gcloud"
		line = "gcloud compute ssh " + quote(at.Host) + " --project " + quote(at.Project) + " --zone " + quote(at.Zone) +
			" --tunnel-through-iap -- -t " + remote
	}
	if _, err := lookPath(tool); err != nil {
		return "", fmt.Errorf("reaching the worker %s takes %s, and this desk has none on its PATH", t, tool)
	}
	unreachable := quote("cappy: " + at.Host + " did not answer over ssh; is the worker up, and may you reach it?")
	return line + "; [ $? -ne 255 ] || echo " + unreachable, nil
}

// quote is POSIX single quoting: the line is typed into a shell.
func quote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// openSession finds id in the reading and focuses it. A session the strategy
// cannot reach is exit 4, a desktop lacking what it needs; one the reading does
// not hold is said by its id.
func openSession(ctx context.Context, read func(context.Context) ([]workspacedomain.AgentSession, error), f launchpadapp.Focus, id string) error {
	sessions, err := read(ctx)
	if err != nil {
		return fmt.Errorf("open: read the agent sessions: %w", err)
	}
	for _, s := range sessions {
		if s.SessionID != id {
			continue
		}
		err := f.Focus(ctx, focusTarget(s))
		if errors.Is(err, focus.ErrUnreachable) {
			return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("open %s: %w", id, err))
		}
		if err != nil {
			return fmt.Errorf("open %s: %w", id, err)
		}
		return nil
	}
	return fmt.Errorf("open: no agent session %s in the workspace's recent sessions", id)
}

// boardSessionOpener is the launch's open badge, e, enter and the overview's
// session over the focus port, through focusTarget, and a
// remote worker's session over ssh in a new pane.
type boardSessionOpener struct {
	focus launchpadapp.Focus
	w     *worker
}

func (o boardSessionOpener) OpenSession(ctx context.Context, s workspacedomain.AgentSession) error {
	if o.w != nil && !o.w.workers.active().local() {
		return openRemote(ctx, o.w, o.focus, s.SessionID, exec.LookPath)
	}
	return o.focus.Focus(ctx, focusTarget(s))
}

// OpenDir is enter: a shell in dir, where [focus]'s open puts a session. A
// CAPPY_LAUNCHPAD_FOCUS template reaches sessions, and has no spelling for a
// directory.
func (o boardSessionOpener) OpenDir(ctx context.Context, dir string) error {
	d, ok := o.focus.(interface {
		OpenDir(ctx context.Context, dir string) error
	})
	if !ok {
		return fmt.Errorf("%w: %s is a template for sessions, not directories", focus.ErrUnreachable, envFocus)
	}
	return d.OpenDir(ctx, dir)
}

// workerSessions is the agent sessions on the worker's board: a session is
// the worker's machine's, so focus reaches it only where that is this one.
func workerSessions(boards *boardReader) func(context.Context) ([]workspacedomain.AgentSession, error) {
	return func(ctx context.Context) ([]workspacedomain.AgentSession, error) {
		s, err := boards.snapshot(ctx)
		if err != nil {
			return nil, err
		}
		if why, failed := s.Failed["Agents"]; failed {
			return nil, errors.New(why)
		}
		var out []workspacedomain.AgentSession
		for _, sessions := range s.Agents {
			out = append(out, sessions...)
		}
		return out, nil
	}
}
