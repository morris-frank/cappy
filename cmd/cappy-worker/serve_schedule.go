package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	agentrunadapter "github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/config"
	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
)

// The watch fires each saved task's schedule — what `cappy-worker backlog schedule`
// stored — once a minute, a cron expression's own resolution. The rules of
// when are agentrun's FireDue and Schedule.Due; this file is the clock and the
// launch.
//
// It sits on the desk's side of watch's asymmetry: a schedule is a promise
// this machine made, with nobody waiting on its answer, so a data root that
// will not resolve or a firing that fails is one log line and chat serves on.

// scheduleTick is how often the watch asks what is due. A firing is then at
// most a minute late, which is cron's own granularity.
const scheduleTick = time.Minute

func serveSchedules(ctx context.Context) {
	dirs, err := agentRunDirs()
	if err != nil {
		slog.InfoContext(ctx, "serve: no scheduled tasks without a data root; the daemon is still up", "err", err)
		return
	}
	ticker := time.NewTicker(scheduleTick)
	defer ticker.Stop()
	for {
		// time.Now is the host's local time, and that is the zone a cron
		// expression is read in — what cron and launchd both do, and what an
		// operator typing `0 9 * * 1-5` at this desk means by nine. UTC would
		// fire it at a time nobody chose; a stored zone per schedule would be
		// a second clock the operator never set.
		fireSchedules(ctx, dirs.dataDir, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// fireSchedules is one tick: every due schedule fired, and one log line per
// firing. A firing's launch writes its own `mario agent` run; this records
// nothing of its own. A task forgotten since it was scheduled fires nothing
// and is one log line per window.
func fireSchedules(ctx context.Context, dataDir string, now time.Time) {
	schedules := taskSchedules(dataDir)
	firings, err := agentrun.FireDue(ctx, taskLibrary(dataDir), schedules,
		agentrunadapter.FireMarks(schedules), scheduledLauncher{}, now)
	if err != nil {
		slog.ErrorContext(ctx, "serve: the schedules could not be read; nothing fired, the daemon is still up", "err", err)
		return
	}
	for _, f := range firings {
		switch {
		case f.Fired:
			slog.InfoContext(ctx, "serve: a scheduled task fired", "task", f.Task)
		case f.Missing:
			slog.WarnContext(ctx, "serve: a scheduled task has been forgotten since it was scheduled; nothing fired", "task", f.Task)
		default:
			slog.ErrorContext(ctx, "serve: a scheduled task did not fire; the daemon is still up", "task", f.Task, "err", f.Err)
		}
	}
}

// scheduledLauncher launches a fired task as a dispatch, scoped as chat
// scopes a task picked from /tasks: over the set the work loop plans over,
// and a real tie refused rather than guessed — nobody is there to answer it.
// No knowledge judge, for the same reason chat's library pick has none: the
// words were chosen when they were saved.
//
// It dispatches the task's prompt with DispatchRequest.SavedTask, so each
// firing is one `mario agent` run and projects the task as a chat launch does.
type scheduledLauncher struct{}

func (scheduledLauncher) LaunchScheduled(ctx context.Context, task agentrundomain.SavedTask) error {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return err
	}
	agents, err := agentService()
	if err != nil {
		return err
	}
	scope, err := dispatchScope(ctx, cfg)
	if err != nil {
		return err
	}
	outcome, err := agents.Dispatch(ctx, agentrun.DispatchRequest{
		Request:       task.Prompt,
		Inference:     projectInference(cfg),
		Projects:      scope,
		WorkspaceRoot: workspaceapp.Root(),
		SavedTask:     task.ID,
		Owner:         task.Owner(),
		// A tracker that refused, or a run left started, is said as chat's
		// launch says it; the agent's own output goes nowhere, as a
		// dispatch's does, because nobody is reading it.
		OnProjected: func(p agentrun.TaskProjection) {
			if note := projectionNote(p); note != "" {
				slog.Warn("serve: scheduled task "+note, "task", task.ID)
			}
		},
	})
	if err != nil {
		return err
	}
	if outcome.Refused {
		return errors.New(outcome.Refusal)
	}
	if outcome.SliceNotFetched != "" {
		slog.Warn("serve: scheduled task launched, "+outcome.SliceNotFetched, "task", task.ID)
	}
	return nil
}

var _ agentrun.ScheduledLauncher = scheduledLauncher{}
