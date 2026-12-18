package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/hubspot"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// conversationsResultVersion versions this payload, which travels inside the
// console result envelope for the same reason meetings' does: the envelope is
// shared by every operation and is schema'd, the payload is this operation's own
// and is not.
const conversationsResultVersion = 1

type conversationsOptions struct {
	full      bool
	onChanged string
	asJSON    bool
	verbose   bool
}

// newConversationsCmd builds `cappy-corpus capture pull hubspot`.
//
// Named for what it captures rather than for HubSpot, the way `cappy-corpus meetings`
// is not `cappy-corpus capture pull teams`: the command's subject is the conversation corpus, and
// the portal it comes from is a detail of today's adapter. What the name does
// not promise is interpretation — this captures bytes into custody and projects
// nothing, because cappy has no message document contract to project into.
func newConversationsCmd() *cobra.Command {
	var opts conversationsOptions

	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "capture-pull-hubspot")
	cli.Reads(cmd, string(intakedomain.SourceKindHubSpot), hubspot.KindMessage)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return conversations(cmd.Context(), cmd, opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}

	cmd.Flags().BoolVar(&opts.full, "full", false,
		"Read from the beginning of the inbox instead of from the stored watermark")
	cmd.Flags().StringVar(&opts.onChanged, "on-changed", "",
		"What to do when a source revises bytes cappy already stored: skip, or capture (the default)")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false,
		"Write one versioned result object to stdout instead of a human summary")
	cmd.Flags().BoolVarP(&opts.verbose, "verbose", "v", false,
		"Name every message as it is stored, instead of a progress indicator")

	return cmd
}

func conversations(ctx context.Context, cmd *cobra.Command, opts conversationsOptions, stdout, stderr io.Writer) error {
	onChanged, err := messagePolicy(cmd, opts.onChanged)
	if err != nil {
		return err
	}

	// Progress goes to stderr whatever --json says, so the result stream stays
	// the result stream.
	progress := newCaptureProgress(stderr, opts.verbose)
	defer progress.stop()

	result, err := captureConversations(ctx, conversationsRun{
		onChanged: onChanged,
		full:      opts.full,
		progress:  progress,
	})
	if err != nil {
		if errors.Is(err, artifactstore.ErrChanged) {
			// Unreachable under the default, which captures (messagePolicy);
			// kept so the mapping is the meetings refresh's if that changes.
			return cli.NewExitError(exitDependencyUnavailable, err)
		}
		return err
	}

	progress.stop()
	return renderConversations(ctx, result, opts, stdout, stderr)
}

// conversationsRun is what a capture needs from the invocation.
type conversationsRun struct {
	onChanged artifactstore.OnChanged
	// full reads from the beginning of the inbox. It is the only way back past
	// the watermark, which has no leeway of its own.
	full     bool
	progress *captureProgress
}

// conversationsResult is the --json object and the human summary's source, so
// the two modes cannot describe different runs.
type conversationsResult struct {
	SchemaVersion int `json:"schemaVersion"`
	// Threads is how many threads the sweep read, including the ones that held
	// nothing cappy captures. A thread read and found empty and a thread never
	// read are different facts, and only the first advances the watermark.
	Threads int `json:"threads"`
	// Messages is how many capturable messages those threads held.
	Messages int `json:"messages"`
	// Outcomes counts every message by what taking custody of it did — created,
	// unchanged, skipped, captured-new. A run over an inbox cappy has already
	// captured is almost all "unchanged", and that is the successful case.
	Outcomes map[string]int `json:"outcomes,omitempty"`
	// Watermark is the position this run left behind, and is empty when the run
	// did not move it. Reported because it is the one piece of state a capture
	// writes that decides what the next one asks for.
	Watermark string `json:"watermark,omitempty"`
}

// summary is the one counted line describing the capture — the same string the
// human summary prints and the --json envelope carries.
func (r conversationsResult) summary() string {
	return fmt.Sprintf("%d threads read, %d messages, %d newly captured",
		r.Threads, r.Messages, r.created())
}

// created is how many messages this run took custody of for the first time.
func (r conversationsResult) created() int {
	return r.Outcomes[string(artifactstore.OutcomeCreated)] +
		r.Outcomes[string(artifactstore.OutcomeCaptureNew)]
}

func renderConversations(ctx context.Context, result conversationsResult, opts conversationsOptions, stdout, stderr io.Writer) error {
	result.SchemaVersion = conversationsResultVersion

	if opts.asJSON {
		return console.Result{
			Operation: "capture-pull-hubspot",
			// Never partial: a sweep that exhausted its retries aborts
			// rather than continuing, because a watermark past a dropped
			// item is a permanent hole. So a capture either completed or
			// left through the error path.
			Status:  console.StatusOK,
			Summary: result.summary(),
			Data:    result,
		}.WriteJSON(stdout)
	}

	out := theme.NewWriter(stderr)
	cli.Writef(out, "%s\n", cliLines(ctx, stderr).Result("cappy-corpus", result.summary(), ""))

	// A capture that did not move the watermark is the case worth saying out
	// loud: the next run will ask the same question again, and an operator who
	// expected to have made progress should not have to read a JSON object to
	// find out they did not.
	if result.Watermark == "" {
		cli.Writef(out, "%s\n", cliLines(ctx, stderr).Note("cappy-corpus", "the watermark did not move"))
		return nil
	}
	cli.Writef(out, "%s\n", cliLines(ctx, stderr).Note("cappy-corpus", "watermark at "+result.Watermark))
	return nil
}
