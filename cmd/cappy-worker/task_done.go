package main

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/spf13/cobra"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

func newTaskDoneCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "backlog-finish")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return taskDone(cmd.Context(), args[0], args[1], cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	return cmd
}

// taskDone marks one saved task done by the pull request that finished it. An
// unknown slug or a pull request that is not a URL is the operator's mistake,
// exit 2; a task already done by another pull request is exit 5. It records no
// run: the done mark in the library is the record, and a second one in the run
// log would be two places for one fact.
func taskDone(ctx context.Context, id, pullRequest string, stdout, stderr io.Writer) error {
	dirs, err := agentRunDirs()
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	library := taskLibrary(dirs.dataDir)
	done, projection, err := agentrun.MarkTaskDone(ctx, library, newTaskTracker(library), id, pullRequest, time.Now().UTC())
	switch {
	case errors.Is(err, agentrun.ErrUnknownSavedTask), errors.Is(err, agentrundomain.ErrNotAPullRequestURL):
		return cli.NewExitError(exitInvalidInvocation, err)
	case errors.Is(err, agentrundomain.ErrDoneByAnotherPullRequest):
		return cli.NewExitError(exitConflict, err)
	case err != nil:
		return err
	}
	if note := projectionNote(projection); note != "" {
		cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Note("cappy-worker", note))
	}
	cli.Writef(theme.NewWriter(stdout), "%s\n", cliLines(ctx, stdout).Result("cappy-worker", done.ID+" done", "by "+done.PullRequest+projectedAs(projection)))
	return nil
}
