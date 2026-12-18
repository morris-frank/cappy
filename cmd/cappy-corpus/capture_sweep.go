package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/automation/adapter/cloudrun"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// Where the hosted job is: scripts/deploy.sh's, which creates it there, in
// the project config.toml's [job] names.
const (
	sweepRegion  = "europe-west3"
	sweepJobName = "mario-intake-sweep"
)

// newSweepJob is mario-intake-sweep in project, called with the token the
// bucket is read with — googleTokens, the operator's ADC on a workstation.
func newSweepJob(project string) cloudrun.Job {
	return cloudrun.New(project, sweepRegion, sweepJobName, googleTokens())
}

// sweepRun is `capture sweep`'s run: a line on stderr per reading, and a
// "cappy-corpus: " line at the end, which is the outcome.
func sweepRun(ctx context.Context, job cloudrun.Job, stderr io.Writer) error {
	exec, err := job.Run(ctx, stderr)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stderr, "cappy-corpus: %s succeeded, %d of %d tasks\n", exec.Short(), exec.SucceededCount, exec.TaskCount)
	return nil
}

// newSweepCmd is `capture sweep`: the hosted job, started once from here and
// followed to its end.
func newSweepCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "capture-sweep")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		project, err := sweepProject()
		if err != nil {
			return err
		}
		return sweepRun(cmd.Context(), newSweepJob(project), cmd.ErrOrStderr())
	}
	return cmd
}

// sweepProject is config.toml's [job] project, or why there is no job to
// start from here.
func sweepProject() (string, error) {
	if hostedSweep() {
		return "", cli.NewExitError(cli.ExitInvalidInvocation, errors.New("this is the hosted job"))
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return "", err
	}
	if cfg.Job.Project == "" {
		return "", cli.NewExitError(cli.ExitDependencyUnavailable, errors.New(config.FileName+" has no [job] project"))
	}
	return cfg.Job.Project, nil
}
