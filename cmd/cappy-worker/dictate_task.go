package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

func newDictateTaskCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "backlog-add")
	cmd.Long = `Write a task down without running it.

The task is the words given as the argument, or stdin without one, drafted
into a title and a prompt by the model pass the launch board's new-task form
runs; the words as typed are kept beside the draft, and saved alone when the
draft is declined. --raw saves them as typed without asking the model.
The task is the operator's, CAPPY_API_OPERATOR, where that is set; --shared
releases it to the team, naming no owner. --idle starts it only while the
work loop's demand is low; --review leaves its pull requests open for a person
to merge. A task split from one passes both on.
A recording is cappy's: ` + "`cappy backlog add --record`" + ` uploads it to the worker.`
	var raw, shared, idle, review bool
	cmd.Flags().BoolVar(&raw, "raw", false, "save the words as typed, without the model's draft")
	cmd.Flags().BoolVar(&shared, "shared", false, "release the task to the team rather than save it as the operator's")
	cmd.Flags().BoolVar(&idle, "idle", false, "start the task only while the work loop's demand is low")
	cmd.Flags().BoolVar(&review, "review", false, "leave the task's pull requests open for a person to merge")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		opts := []agentrun.SaveOption{agentrun.Shared(shared), agentrun.Idle(idle), agentrun.Review(review)}
		return typedTask(cmd.Context(), args, raw, opts, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	return cmd
}

// typedTask saves the typed words, drafted by boardTaskDrafter unless raw.
// It records no run, as the form's n and chat's /add record none: a run is
// the dictation's, and nothing here is custody. No words is exit 2, refused
// before the model is spent. The task is the operator's where
// CAPPY_API_OPERATOR names one, as the worker's loopback API would save it.
func typedTask(ctx context.Context, args []string, raw bool, opts []agentrun.SaveOption, stdin io.Reader, stdout, stderr io.Writer) error {
	var words string
	if len(args) == 1 {
		words = args[0]
	} else {
		in, err := io.ReadAll(stdin)
		if err != nil {
			return fmt.Errorf("task: read stdin: %w", err)
		}
		words = string(in)
	}
	words = strings.TrimSpace(words)
	if words == "" {
		return cli.NewExitError(exitInvalidInvocation, errors.New("task: no words to write down"))
	}

	dirs, err := agentRunDirs()
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	title, prompt := "", words
	if !raw {
		draft := boardTaskDrafter{}.DraftTask(ctx, words)
		title, prompt = draft.Title, draft.Prompt
		if draft.Note != "" {
			cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Note("cappy-worker", fmt.Sprintf("draft declined (%s); saved the words as typed", draft.Note)))
		}
	}
	saved, projection, err := agentrun.SaveTask(ctx, taskLibrary(dirs.dataDir), newTaskProjector(), title, prompt,
		typedOrigin().By(strings.TrimSpace(os.Getenv(envAPIOperator))), time.Now(), opts...)
	if err != nil {
		return fmt.Errorf("task: %w", err)
	}
	if note := projectionNote(projection); note != "" {
		cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Note("cappy-worker", note))
	}
	cli.Writef(theme.NewWriter(stdout), "%s\n", cliLines(ctx, stdout).Result("cappy-worker", "saved", saved.ID+projectedAs(projection)))
	return nil
}

// typedOrigin is the loop's where an agent cappy launched typed the command
// (domain.LaunchEnv), so its follow-up opens no tracker issue, and the
// terminal's otherwise.
func typedOrigin() agentrun.TaskOrigin {
	if os.Getenv(agentrundomain.LaunchEnv) != "" {
		return agentrun.OriginLoop
	}
	return agentrun.OriginTerminal
}
