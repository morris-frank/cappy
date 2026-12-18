package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// taskSchedules is where each saved task's schedule is stored: beside the
// library and not inside it, argued at adapter.Schedules.
func taskSchedules(dataDir string) adapter.Schedules {
	return adapter.Schedules{Dir: dataDir + "/schedules"}
}

func newTaskScheduleCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "backlog-schedule")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return taskSchedule(cmd.Context(), args[0], args[1], cmd.OutOrStdout())
	}
	return cmd
}

func newTaskSchedulesCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "backlog-schedules")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return taskScheduleList(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	return cmd
}

func newTaskUnscheduleCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "backlog-unschedule")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return taskUnschedule(cmd.Context(), args[0], cmd.OutOrStdout())
	}
	return cmd
}

// taskSchedule stores a schedule for one saved task. An unknown task or a when
// that is not a schedule is exit 2, a task with another schedule exit 5. Like
// a done mark it records no run: the stored schedule is the record.
func taskSchedule(ctx context.Context, id, when string, stdout io.Writer) error {
	dirs, err := agentRunDirs()
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	schedule, err := agentrun.ScheduleTask(taskLibrary(dirs.dataDir), taskSchedules(dirs.dataDir), id, when, time.Now().UTC())
	switch {
	case errors.Is(err, agentrun.ErrUnknownSavedTask), errors.Is(err, agentrundomain.ErrNotASchedule):
		return cli.NewExitError(exitInvalidInvocation, err)
	case errors.Is(err, agentrundomain.ErrAlreadyScheduled):
		return cli.NewExitError(exitConflict, err)
	case err != nil:
		return err
	}
	cli.Writef(theme.NewWriter(stdout), "%s\n", cliLines(ctx, stdout).Result("cappy-worker", schedule.Task+" scheduled", describeWhen(schedule.When)))
	return nil
}

// taskScheduleList prints one tab-separated line per schedule — task, when,
// created — so it can be cut; nothing scheduled is said on stderr.
func taskScheduleList(ctx context.Context, stdout, stderr io.Writer) error {
	dirs, err := agentRunDirs()
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	schedules, err := agentrun.Schedules(taskSchedules(dirs.dataDir))
	if err != nil {
		return err
	}
	if len(schedules) == 0 {
		cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Note("cappy-worker", "nothing is scheduled"))
		return nil
	}
	rows := make([][]theme.Cell, len(schedules))
	for i, s := range schedules {
		rows[i] = []theme.Cell{{Text: s.Task}, {Text: s.When.Spec}, {Text: s.Created.Format(time.RFC3339)}}
	}
	for _, record := range cliLines(ctx, stdout).Records(rows, true) {
		cli.Writef(stdout, "%s\n", record)
	}
	return nil
}

// taskUnschedule removes one saved task's schedule; an id with none is exit 2.
func taskUnschedule(ctx context.Context, id string, stdout io.Writer) error {
	dirs, err := agentRunDirs()
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	removed, err := agentrun.UnscheduleTask(taskSchedules(dirs.dataDir), id)
	switch {
	case errors.Is(err, agentrun.ErrUnknownSavedTask), errors.Is(err, agentrun.ErrNotScheduled):
		return cli.NewExitError(exitInvalidInvocation, err)
	case err != nil:
		return err
	}
	cli.Writef(theme.NewWriter(stdout), "%s\n", cliLines(ctx, stdout).Result("cappy-worker", removed.Task+" unscheduled;", "it was "+describeWhen(removed.When)))
	return nil
}

func describeWhen(when agentrundomain.When) string {
	if when.IsCron() {
		return fmt.Sprintf("on %q", when.Spec)
	}
	return "every " + when.Spec
}

// boardTaskSchedules is the tasks tab's schedules: the listing taskScheduleList
// prints, each with its next fire in the host's local time as the watch reads
// it, and the tab's writes through the verbs' own ScheduleTask and
// UnscheduleTask, so the tab and the terminal cannot disagree about a rule.
type boardTaskSchedules struct {
	library agentrun.TaskLibrary
	store   adapter.Schedules
	now     func() time.Time
}

func (s boardTaskSchedules) TaskSchedules(context.Context) ([]tui.TaskSchedule, error) {
	schedules, err := agentrun.Schedules(s.store)
	if err != nil {
		return nil, fmt.Errorf("status: read the schedules: %w", err)
	}
	now := s.now().Local()
	out := make([]tui.TaskSchedule, 0, len(schedules))
	for _, sc := range schedules {
		row := tui.TaskSchedule{Task: sc.Task, When: sc.When.Spec, Next: sc.Next(now)}
		task, found, err := s.library.Get(sc.Task)
		if err != nil {
			return nil, fmt.Errorf("status: read the task library: %w", err)
		}
		row.Title, row.Forgotten = task.Title, !found
		out = append(out, row)
	}
	return out, nil
}

func (s boardTaskSchedules) ScheduleTask(_ context.Context, task, when string) (string, error) {
	schedule, err := agentrun.ScheduleTask(s.library, s.store, task, when, s.now().UTC())
	if err != nil {
		return "", err
	}
	return schedule.Task + " scheduled " + describeWhen(schedule.When), nil
}

func (s boardTaskSchedules) UnscheduleTask(_ context.Context, task string) (string, error) {
	removed, err := agentrun.UnscheduleTask(s.store, task)
	if err != nil {
		return "", err
	}
	return removed.Task + " unscheduled; it was " + describeWhen(removed.When), nil
}
