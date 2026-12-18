package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	llmopenrouter "github.com/morris-frank/cappy/internal/llm/adapter/openrouter"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	slackapp "github.com/morris-frank/cappy/internal/surface/slack/app"
	workloop "github.com/morris-frank/cappy/internal/workloop/app"
)

// openrouterCredentialNames lists the environment/.env variable names brief
// accepts for the OpenRouter API key, most specific first — see
// internal/platform/secrets. The generic name is accepted second so a host that
// already exports it for another tool works unchanged.
var openrouterCredentialNames = []string{
	"CAPPY_OPENROUTER_API_KEY",
	"OPENROUTER_API_KEY",
}

// newCompleter builds the port brief talks to. It is a variable rather than a
// direct call so tests can substitute a fake and drive brief() end to end
// without a paid call.
var newCompleter = func(apiKey string) llmapp.Completer {
	return llmopenrouter.New(apiKey)
}

// newDecider builds the port the route and knowledge passes ask through, a
// variable for newCompleter's reason.
var newDecider = func(apiKey string) llmapp.Decider {
	return llmopenrouter.New(apiKey)
}

func newBriefCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "loop-brief")
	cmd.Long = "Rewrite an agent's status message into the operator's brief.\n\n" +
		"The message arrives on stdin and the brief leaves on stdout: one line per task " +
		"with a state, and a sentence or two only where something is actually blocked. " +
		"With no API key configured this exits 4 and prints nothing, which is what lets " +
		"a caller send the original message instead of nothing at all.\n\n" +
		"With --wave the message is the work integrator's NOTIFY, and it is parsed rather " +
		"than rewritten: the wave's Slack message leaves on stdout as mrkdwn, and no " +
		"key is needed."
	var wave bool
	cmd.Flags().BoolVar(&wave, "wave", false, "render NOTIFY's lane lines as the wave's Slack message")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if wave {
			return briefWave(cmd.InOrStdin(), cmd.OutOrStdout())
		}
		return brief(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout())
	}
	return cmd
}

// briefWave is the wave's half of brief: NOTIFY's plain
// lines in, the wave's Slack message out. A flag on brief rather than a verb of
// its own, because it is the same operation — the operator's status from an
// agent's words — with the format held in code instead of in a prompt.
func briefWave(stdin io.Reader, stdout io.Writer) error {
	raw, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("brief: read stdin: %w", err)
	}
	if strings.TrimSpace(string(raw)) == "" {
		return cli.NewExitError(exitInvalidInvocation, fmt.Errorf("brief: nothing on stdin to render"))
	}
	cli.Writef(stdout, "%s\n", slackapp.RenderWave(string(raw)))
	return nil
}

// brief reads a status message from stdin, rewrites it, and writes the result
// to stdout. With no key it exits 4 with an empty stdout, which is what lets a
// caller send the agent's own words instead. Nothing is recorded: the run log holds launches and the artifacts
// they produced, and a rewrite produces neither.
func brief(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
	raw, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("brief: read stdin: %w", err)
	}
	if strings.TrimSpace(string(raw)) == "" {
		// Exit 2 rather than an empty answer: a caller that piped nothing in
		// made a mistake, and answering an empty brief would look like a wave
		// that did nothing.
		return cli.NewExitError(exitInvalidInvocation, fmt.Errorf("brief: nothing on stdin to rewrite"))
	}

	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		// Unwrapped, so exitCodeFor sees secrets.ErrNotFound and reports 4.
		return err
	}

	answer, err := llmapp.NewBriefer(newCompleter(apiKey)).Brief(ctx, string(raw))
	if err != nil {
		return err
	}

	// Plain, and deliberately unstyled: a caller pipes this into a chat
	// message, and a decoration is something a reader would have to
	// look past — PLAN's labels too, which the prompt forbids and a model writes anyway.
	cli.Writef(stdout, "%s\n", workloop.PlainWords(answer))
	return nil
}
