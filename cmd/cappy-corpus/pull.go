package main

import (
	"context"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/runtime"
)

// envCloudRunJob is set by Cloud Run on every execution of a job, and it is
// the one signal that says this process is the hosted sweep. A named bucket is
// not: a workstation names the same bucket to publish from it, which is
// exactly the case `capture pull` must not answer with a sweep.
const envCloudRunJob = "CLOUD_RUN_JOB"

// newPullCmd is the verb a capture is asked for by, and its nine sources — seven
// read a tenant, `feeds` and `literature` public documents and services, and
// `sessions` this machine — are its subcommands.
//
// A bare `capture pull` answers by where it runs: on the hosted job it sweeps every
// source in turn, and anywhere else it is exit 2 naming cappy's `capture render`.
// **The workstation never sweeps** (operator decision of 2026-09-23), and a
// bare `capture pull` there no longer publishes either: one verb meaning a sweep in one
// place and a publication in another hid which of the two ran, and cappy's
// `capture render` says what it does. `capture sweep` asks the hosted job to run.
//
// `capture pull teams`, `capture pull slack` and the other tenant and public
// sources are the sources one at a time — each its own catalogue row, run
// record and watermark — and they too run on the hosted job only. **The
// workstation never captures a hosted source** (operator decision of
// 2026-11-15, reversing the looser reading that kept a local sweep-and-publish
// path): the hosted corpus is the only corpus, and a second writer beside it is
// a second corpus. Off the hosted job a named source is exit 2 naming
// `capture sweep` (hostedOnly). A bare `capture pull` runs what sweepSources
// lists.
func newPullCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "capture-pull")
	cmd.Long = `Sweep every tenant source on the hosted job.

On the hosted job — Cloud Run names it in CLOUD_RUN_JOB, or CAPPY_PROFILE says
job or daemon outright — this sweeps Slack, Zotero, Jamie, the public feeds
config.toml lists and the saved literature queries in turn, and a failed
source does not stop the others; a job with no Zotero or Jamie key, no feeds
listed or no [[literature]] query skips that source. Then it summarises, for
each address [summaries] readers lists, what that reader may open. Anywhere else a bare pull is refused:
cappy capture render renders hosted custody into the vault.

Name a source to capture that one alone, on the hosted job only; anywhere else
it is refused, and capture sweep asks the hosted job to run.`
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return pull(cmd.Context(), cmd, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	for _, source := range []*cobra.Command{newMeetingsCmd(), newMessagesCmd(), newConversationsCmd(), newZoteroCmd(), newJamieCmd(), newFeedsCmd(), newLiteratureCmd()} {
		cmd.AddCommand(hostedOnly(source))
	}
	return cmd
}

// hostedOnly refuses source off the hosted job before it reads a credential.
func hostedOnly(source *cobra.Command) *cobra.Command {
	run := source.RunE
	source.RunE = func(cmd *cobra.Command, args []string) error {
		if !hostedSweep() {
			return cli.InvalidInvocation(cmd, "%s is captured only on the hosted job, which sweeps it: "+
				"use capture sweep to ask it to run", cmd.CommandPath())
		}
		return run(cmd, args)
	}
	return source
}

// pull is a bare `capture pull`: the sweep and the readers' summaries where this is
// the hosted job, and an invalid invocation everywhere else.
func pull(ctx context.Context, cmd *cobra.Command, stdout, stderr io.Writer) error {
	if hostedSweep() {
		return hostedPass(ctx, cmd, sweepSources(), stdout, stderr)
	}
	return cli.InvalidInvocation(cmd, "%s", workstationPull)
}

// workstationPull is what a bare `capture pull` off the hosted job says instead.
const workstationPull = "a bare capture pull sweeps only on the hosted job: " +
	"use cappy capture render to render hosted custody into the vault, " +
	"or capture sweep to ask the hosted job to run"

// hostedSweep says this process is the hosted job, by Cloud Run's own variable
// or by a profile somebody named outright. runtime.Detect is deliberately not
// asked: it reads a named bucket as a Job, and a workstation names one to
// publish from it.
func hostedSweep() bool {
	if os.Getenv(envCloudRunJob) != "" {
		return true
	}
	profile, named := runtime.Parse(os.Getenv(runtime.EnvProfile))
	return named && profile != runtime.Workstation
}
