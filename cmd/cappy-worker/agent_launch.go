package main

import (
	"errors"
	"os"
	"os/exec"

	"github.com/spf13/cobra"

	agentrunadapter "github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// newAgentLaunchCmd is `cappy-worker agent launch <branch> -- <agent argv>`, which
// agentrun/app's AsOwner starts in the hosted worker's agent container with
// `docker exec`, HOME the owner's home folder.
func newAgentLaunchCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "agent-launch")
	one := cmd.Args
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if dash := cmd.ArgsLenAtDash(); dash >= 0 {
			args = args[:dash]
		}
		return one(cmd, args)
	}
	cmd.Annotations = map[string]string{cli.AnnotationBanner: cli.BannerNone}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) < 2 {
			return cli.NewExitError(exitInvalidInvocation, errors.New("agent launch takes the agent's argv after --"))
		}
		return agentLaunch(cmd, args[0], args[1:])
	}
	return cmd
}

// agentLaunch reads the worker's handoff off stdin, clones into this member's
// home, writes any slice handed after it into home/slice, and runs the agent
// there with the rest of stdin as its own. It records
// no run: the worker's launch records the one this is.
//
// It runs the agent because running that process is the operation, a child
// rather than an execve for runAs's reason; its exit is the worker's onDone.
func agentLaunch(cmd *cobra.Command, branch string, argv []string) error {
	handoff, err := domain.ReadHandoff(os.Stdin)
	if err != nil {
		return cli.NewExitError(exitInvalidInvocation, err)
	}
	// The owner's home folder, made on their first launch.
	home, err := os.UserHomeDir()
	if err == nil {
		err = agentrunadapter.OwnerHome(home)
	}
	if err != nil {
		return err
	}
	dir, err := agentrunadapter.OwnerWorktree(cmd.Context(), home, branch, handoff)
	switch {
	case errors.Is(err, os.ErrExist):
		return cli.NewExitError(exitConflict, err)
	case err != nil:
		return err
	}
	env := agentrunadapter.OwnerEnv(handoff)
	if handoff.Slice != nil {
		// Removed however the agent ends, the worker having no right to.
		slice, err := agentrunadapter.ReceiveSlice(home, branch, handoff.Slice, os.Stdin)
		switch {
		case errors.Is(err, os.ErrExist):
			return cli.NewExitError(exitConflict, err)
		case err != nil:
			return err
		}
		defer func() { _ = os.RemoveAll(slice) }()
		env = append(env, domain.SliceEnv+"="+slice)
	}
	child := exec.Command(argv[0], argv[1:]...) //nolint:gosec,noctx // the agent is the operation; see the doc comment.
	child.Dir = dir
	child.Env = append(os.Environ(), env...)
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, cmd.OutOrStdout(), cmd.ErrOrStderr()
	return child.Run()
}
