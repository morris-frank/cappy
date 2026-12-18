package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/theme"
	dictateapp "github.com/morris-frank/cappy/internal/transform/dictate/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
)

// A dispatched research question goes to config.toml's [dispatch]
// knowledge_repository, the operator's notes and context repository as the
// workspace walk names it. It is a launchable member only while LOOP-DENY
// leaves it one, and agentrun falls back where it is not; unset, the judge is
// never asked and every dispatch is work. The API's research is the same launch
// with the verb as the verdict, and refuses where this falls back: launchScope.
//
// The judge is asked before resolving, through OpenRouter's decisions
// endpoint and the Decider port: "What's the newest SOTA research on Fusarium
// treatments?" is a research question and not work. Where no verdict stands
// — no key, a refusal, UNSURE, a decision under MinDecisionConfidence (0.65, a
// stated guess), or a repository LOOP-DENY denies — the reason is said on the
// terminal and on the daemon's log, never in chat, since it may carry a
// provider's words; a verdict of work says nothing.

// knowledgeJudge binds agentrun's port to internal/llm's own pass. No key is
// a declined verdict rather than no judge, so a dispatch says why a research
// question was resolved as work.
type knowledgeJudge struct{}

func (knowledgeJudge) Judge(ctx context.Context, request string) (bool, string) {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return false, err.Error()
	}
	verdict := llmapp.NewKnowledgeJudge(newDecider(apiKey)).Judge(ctx, request)
	return verdict.Research, verdict.Declined
}

// launchScope is what a launch is scoped over and who says its words are
// research. A dispatch asks the judge, and agentrun falls back to work where
// it declines or the knowledge repository is not launchable. The API's
// research (apiWorker.Research) asks nobody — the verb is the verdict — and so has no fallback: an unset or
// denied knowledge_repository refuses, because nobody asked for work.
func launchScope(ctx context.Context, cfg config.Config, research bool) ([]agentrun.ProjectConfig, agentrun.KnowledgeJudge, error) {
	if !research {
		scope, err := dispatchScope(ctx, cfg)
		return scope, knowledgeJudge{}, err
	}
	name := cfg.Dispatch.KnowledgeRepository
	if name == "" {
		return nil, nil, errors.New("config.toml's [dispatch] knowledge_repository is unset, so there is nowhere to research")
	}
	scope, err := dispatchScope(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range scope {
		if p.Name == name {
			return scope, researchVerdict{}, nil
		}
	}
	return nil, nil, fmt.Errorf("config.toml's [dispatch] knowledge_repository %s is not a launchable member: %s denies it, or the workspace has no such repository", name, workloopdomain.DenyFile)
}

// researchVerdict is the judge research hands agentrun in place of the
// model's: the operator already said these words are research.
type researchVerdict struct{}

func (researchVerdict) Judge(context.Context, string) (bool, string) { return true, "" }

// dispatchWords is the half of `dispatch` that has nothing to do with a
// recording: scope these words, launch, and wait for the run the launch owes.
// It is shared with `route`, which reaches the same launch by a different
// route — the words there were never captioned, and what decided is an
// inference. Everything about where the work runs is still agentrun's.
//
// member is SessionRequest.Member: the API's caller, and empty from a terminal.
func dispatchWords(ctx context.Context, member, words string, stdout, stderr io.Writer) error {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	agents, err := agentService()
	if err != nil {
		return err
	}
	scope, judge, err := launchScope(ctx, cfg, false)
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	out := theme.NewWriter(stdout)

	// The agent's own output goes to stderr while it runs: stdout carries the
	// command's result, which is the one line saying what was launched.
	done := make(chan error, 1)
	outcome, err := agents.Dispatch(ctx, agentrun.DispatchRequest{
		Request:          words,
		Inference:        projectInference(cfg),
		Projects:         scope,
		Knowledge:        judge,
		KnowledgeProject: cfg.Dispatch.KnowledgeRepository,
		WorkspaceRoot:    workspaceapp.Root(),
		Member:           member,
		Stdout:           stderr,
		Stderr:           stderr,
		OnDone:           func(err error) { done <- err },
	})
	if err != nil {
		return err
	}
	if outcome.Note != "" {
		cli.Writef(out, "%s\n", cliLines(ctx, stdout).Note("cappy-worker", outcome.Note))
	}
	if outcome.Refused {
		// Exit 1 and not 3: nobody declined this. Cappy will not act on a
		// request it could not scope, which is a capability refusing to answer
		// rather than a human saying no.
		cli.Writef(out, "%s\n", cliLines(ctx, stdout).Note("cappy-worker", outcome.Refusal))
		return cli.NewExitError(exitCapabilityFailure, fmt.Errorf("dispatch: %s", outcome.Refusal))
	}

	cli.Writef(out, "%s\n", cliLines(ctx, stdout).Result("cappy-worker", outcome.Agent+" is on it", "in "+outcome.WorkDir))
	// Waited for, because the run is written when the launch ends: a terminal
	// that returned while its agent ran would take the agent down with it and
	// leave the one run it owes unwritten.
	return <-done
}

// dictateWords is `task`'s first half with nothing saved at the end of it:
// the same backend, the same correction pass, the same silence-is-an-answer
// rule. A recording with no speech in it dictates to nothing, and agentrun's
// Dispatch refuses an empty request rather than launching an agent with
// nothing to do. `route` shares it for the same reason `dispatch` has it:
// every operation over a dictation starts here and differs afterwards.
func dictateWords(ctx context.Context, path string, reporter progress.Stages) (llmapp.Correction, error) {
	backend, err := newDictateBackend()
	if err != nil {
		return llmapp.Correction{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return llmapp.Correction{}, fmt.Errorf("dictate: open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	raw, err := dictateapp.NewDictator(backend).Dictate(ctx, f, filepath.Base(path), reporter)
	if err != nil {
		return llmapp.Correction{}, err
	}
	if strings.TrimSpace(raw) == "" {
		return llmapp.Correction{}, nil
	}
	return correctDictation(ctx, raw), nil
}
