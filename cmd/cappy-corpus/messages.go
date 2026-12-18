package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/slack"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// messagesResultVersion versions this payload, which travels inside the console
// result envelope for the same reason conversations' does: the envelope is
// shared by every operation and is schema'd, the payload is this operation's own
// and is not.
//
// 2 is where the huddle-notes capture joined this verb: the payload grew a
// second counted object beside the message counts, and a consumer reading
// version 1 would report a `slack` run's whole huddle half as nothing.
const messagesResultVersion = 2

type messagesOptions struct {
	full      bool
	onChanged string
	asJSON    bool
	verbose   bool
}

// newMessagesCmd builds `cappy-corpus capture pull slack`.
//
// A sibling of `cappy-corpus capture pull hubspot` and not a flag on it. The two read
// different sources, hold different credentials and keep separate watermarks, so
// one command sweeping both would fail wholly whenever either source did — and
// would leave an operator unable to re-read one without re-reading the other.
//
// What the name does not promise, and the PR that added it says the same:
// nothing here interprets a message, resolves which project it is about, or
// writes to any database. It takes bytes into custody. That is the whole
// operation, and it is worth doing on its own because the corpus is currently
// retained nowhere.
//
// **It reads the workspace twice: messages, then huddle notes.** The huddle
// capture was a verb somebody had to type until 2026-09-18, on the argument
// that a summary of a private conversation should not start arriving on the
// next scheduled run with nobody having chosen it; the operator has now chosen
// it, so `slack` — and therefore a bare `cappy-corpus` — runs both halves, and
// since 2026-11-13 is the only way in: the separate `capture pull huddles` verb
// went unused. What did not move is anything the huddle capture owns: it reads
// its own watermark and writes its own `mario huddles` run record
// (captureHuddles).
func newMessagesCmd() *cobra.Command {
	var opts messagesOptions

	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "capture-pull-slack")
	cli.Reads(cmd, string(intakedomain.SourceKindSlack), slack.KindMessage, slack.KindHuddleNotes)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return messages(cmd.Context(), cmd, opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}

	cmd.Flags().BoolVar(&opts.full, "full", false,
		"Read from the beginning of each channel instead of from the stored watermark")
	cmd.Flags().StringVar(&opts.onChanged, "on-changed", "",
		"What to do when a source revises bytes cappy already stored: skip, or capture (the default)")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false,
		"Write one versioned result object to stdout instead of a human summary")
	cmd.Flags().BoolVarP(&opts.verbose, "verbose", "v", false,
		"Name every message as it is stored, instead of a progress indicator")

	return cmd
}

func messages(ctx context.Context, cmd *cobra.Command, opts messagesOptions, stdout, stderr io.Writer) error {
	onChanged, err := messagePolicy(cmd, opts.onChanged)
	if err != nil {
		return err
	}

	// Progress goes to stderr whatever --json says, so the result stream stays
	// the result stream.
	progress := newCaptureProgress(stderr, opts.verbose)
	defer progress.stop()

	result, err := captureMessages(ctx, messagesRun{
		onChanged: onChanged,
		full:      opts.full,
		progress:  progress,
	})
	if err != nil {
		return slackCaptureError(err)
	}

	// Second, and only after the messages are stored. The two halves are
	// independent sweeps against one credential, so the order costs nothing and
	// buys one thing: a huddle capture that fails leaves a message capture that
	// already stored its bytes, moved its own watermark and recorded its own
	// run. The failure is still this verb's failure — a `slack` run reported
	// complete while the huddle half was never read is exactly the coverage
	// hole that looks like a quiet week — and the two run records are what say
	// which half it was.
	notes, err := captureHuddles(ctx, huddlesRun{
		onChanged:  onChanged,
		full:       opts.full,
		progress:   progress,
		invocation: "cappy-corpus capture pull slack",
	})
	if err != nil {
		return slackCaptureError(err)
	}
	result.Huddles = &notes

	progress.stop()
	return renderMessages(ctx, result, opts, stdout, stderr)
}

// slackCaptureError classifies what either half of this verb returned.
//
// ErrChanged is unreachable under the default, which captures (messagePolicy);
// the mapping is kept so it is the meetings refresh's if that changes.
func slackCaptureError(err error) error {
	if errors.Is(err, artifactstore.ErrChanged) {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	return err
}

// messagesRun is what a capture needs from the invocation.
type messagesRun struct {
	onChanged artifactstore.OnChanged
	// full reads from the beginning of each channel. It is the only way back
	// past the watermark, which has no leeway of its own — and the only way to
	// pick up a reply posted into a thread older than the watermark, which an
	// incremental sweep cannot see.
	full     bool
	progress *captureProgress
}

// messagesResult is the --json object and the human summary's source, so the two
// modes cannot describe different runs.
type messagesResult struct {
	SchemaVersion int `json:"schemaVersion"`
	// Channels is how many channels the sweep read, including the ones that held
	// nothing cappy captures. A channel read and found empty and a channel never
	// read are different facts, and only the first is behind the watermark.
	Channels int `json:"channels"`
	// Messages is how many capturable messages those channels held.
	Messages int `json:"messages"`
	// Outcomes counts every message by what taking custody of it did — created,
	// unchanged, skipped, captured-new. A run over channels cappy has already
	// captured is almost all "unchanged", and that is the successful case.
	Outcomes map[string]int `json:"outcomes,omitempty"`
	// Watermark is the position this run left behind, and is empty when the run
	// did not move it. Reported because it is the one piece of state a capture
	// writes that decides what the next one asks for.
	Watermark string `json:"watermark,omitempty"`
	// Huddles is the huddle-notes half of the same run, nested rather than
	// flattened: it counts different things against a watermark of its own, and
	// a merged object would report one position for two positions.
	Huddles *huddlesResult `json:"huddles,omitempty"`
}

// summary is the one counted line describing the capture — the same string the
// human summary prints and the --json envelope carries.
func (r messagesResult) summary() string {
	return fmt.Sprintf("%d channels read, %d messages, %d newly captured",
		r.Channels, r.Messages, r.created())
}

// created is how many messages this run took custody of for the first time.
func (r messagesResult) created() int {
	return r.Outcomes[string(artifactstore.OutcomeCreated)] +
		r.Outcomes[string(artifactstore.OutcomeCaptureNew)]
}

func renderMessages(ctx context.Context, result messagesResult, opts messagesOptions, stdout, stderr io.Writer) error {
	result.SchemaVersion = messagesResultVersion
	if result.Huddles != nil {
		// Its own version, nested: the object counts against its own watermark
		// and changes on its own terms, so it says what it is.
		result.Huddles.SchemaVersion = huddlesResultVersion
	}

	if opts.asJSON {
		return console.Result{
			Operation: "capture-pull-slack",
			// Never partial: a sweep that could not read a channel aborts rather
			// than continuing, because a watermark past a channel nobody read is
			// a permanent hole. So a capture either completed or left through
			// the error path.
			Status:  console.StatusOK,
			Summary: result.summary(),
			Data:    result,
		}.WriteJSON(stdout)
	}

	out := theme.NewWriter(stderr)
	cli.Writef(out, "%s\n", cliLines(ctx, stderr).Result("cappy-corpus", result.summary(), ""))
	// Its own line and not a clause in the first: the two halves read the same
	// channels and count different things, and one sentence holding both counts
	// is where somebody reads a huddle number as a message number.
	if result.Huddles != nil {
		cli.Writef(out, "%s\n", cliLines(ctx, stderr).Result("cappy-corpus", result.Huddles.summary(), ""))
	}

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
