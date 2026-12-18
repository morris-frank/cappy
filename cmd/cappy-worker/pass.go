package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	workloopadapter "github.com/morris-frank/cappy/internal/workloop/adapter"
	workloop "github.com/morris-frank/cappy/internal/workloop/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
)

// One of the work loop's four single-agent passes — the auditor, the
// orchestrator, the integrator, the compactor — the first three once the last
// `claude -p` invocations in `.claude/work-loop.sh`.
//
// They are here for `wave`'s reason and for one more. Every launch cappy makes
// writes exactly one run, and a launcher outside cappy cannot: the shell
// reported each of these after the fact with `cappy-worker record-launch`, which
// meant a pass that never started recorded nothing, a pass whose shell was
// killed recorded nothing, and the subscription rotation — which is the whole
// of how cappy decides what a launch is paid for — saw none of the three.
// Running them through agentrun/app makes all of that ordinary, and the verb
// that papered over it is deleted in the same change.
//
// This verb runs one pass and returns its exit. With --chain the orchestrator
// and the integrator are the loop's plan and integrate steps, at
// wave_chain.go; when the audit runs is the schedule's alone.

func newPassCmd() *cobra.Command {
	var (
		project string
		scope   string
		chain   bool
		trigger string
	)

	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "loop-step")
	cmd.Long = "Run one of the work loop's scheduled agent passes.\n\n" +
		"Hands the named agent definition to a fresh session in this checkout, under " +
		"the allowlist that pass runs with, and returns when it has ended. The launch " +
		"writes exactly one run.\n\n" +
		"The definition is the checkout's own " + workloopdomain.AgentDir + "/<agent>.md, " +
		"or the copy built into this binary where the checkout has none. " + envAgentDir +
		" names a directory of definitions instead, and one missing from it is exit 4 " +
		"rather than a pass quietly running the built-in words.\n\n" +
		"The passes are: " + passList() + "."
	// A bare `loop step` names the passes, as a typo does (errUnknownPass).
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return cli.InvalidInvocation(cmd, "%s requires one <agent>; the passes are %s", cmd.Name(), passList())
		}
		return cli.ExactlyOneArg("agent")(cmd, args)
	}
	cmd.Flags().StringVar(&project, "project", "", "the checkout the pass runs in (default: the working directory)")
	// One word, given meaning by the agent file and none by cappy. Only the
	// auditor reads one — `incremental` or `full` — and a pass that does not
	// read one ignores it rather than refusing: the word selects a section of
	// somebody's prompt, and a scheduled pass must not fail on a hint.
	cmd.Flags().StringVar(&scope, "scope", "", "one word this pass's agent file gives meaning to")
	cmd.Flags().BoolVar(&chain, "chain", false,
		"run the orchestrator as the loop's plan step, or the integrator as its integrate step, and chain what comes next")
	// Hidden, as wave's --detached is: the schedule, the chain and the
	// supervisor say what started them, and a person typing a pass is manual.
	cmd.Flags().StringVar(&trigger, "trigger", string(workloopdomain.TriggerManual), "what started this pass")
	_ = cmd.Flags().MarkHidden("trigger")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		by, ok := triggerOf(trigger)
		if !ok {
			return cli.NewExitError(exitInvalidInvocation,
				fmt.Errorf("pass: --trigger %q is not one of %s", trigger, triggerList()))
		}
		if chain {
			step, ok := chainStep(args[0])
			if !ok {
				return cli.NewExitError(exitInvalidInvocation,
					errors.New("pass: --chain is "+workloopdomain.PassOrchestrator+"'s and "+workloopdomain.PassIntegrator+"'s; the audit is the clock's alone"))
			}
			return runChain(cmd.Context(), step, chainOptions{project: project, trigger: by}, cmd.OutOrStdout(), cmd.ErrOrStderr())
		}
		root, err := loopRoot()
		if err != nil {
			return cli.NewExitError(exitDependencyUnavailable, err)
		}
		// The first audit took 2h16m of which 2h02m was the laptop asleep; a
		// chained pass holds the same through Chain's Awake.
		defer workloopadapter.Caffeinate{}.Hold(cmd.Context())()
		return runPass(cmd.Context(), args[0], scope, project, root, by, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	return cmd
}

// chainStep is which step of the chain a chainable pass is.
func chainStep(agent string) (workloopdomain.Step, bool) {
	switch agent {
	case workloopdomain.PassOrchestrator:
		return workloopdomain.StepPlan, true
	case workloopdomain.PassIntegrator:
		return workloopdomain.StepIntegrate, true
	default:
		return "", false
	}
}

// envAgentDir names a directory of agent definitions to run the passes from,
// in place of the checkout's own and of the copy built into this binary. One
// setting and not a flag per invocation: which definitions a machine runs is a
// property of that machine, and a schedule that could pass a different
// directory each time would be a loop whose agents nobody can name.
const envAgentDir = "CAPPY_AGENT_DIR"

func passList() string { return strings.Join(workloopdomain.PassAgents(), ", ") }

func triggerOf(word string) (workloopdomain.Trigger, bool) {
	for _, t := range workloopdomain.Triggers() {
		if string(t) == word {
			return t, true
		}
	}
	return "", false
}

func triggerList() string {
	words := make([]string, 0, len(workloopdomain.Triggers()))
	for _, t := range workloopdomain.Triggers() {
		words = append(words, string(t))
	}
	return strings.Join(words, ", ")
}

func runPass(ctx context.Context, agent, scope, project, root string, trigger workloopdomain.Trigger, stdout, stderr io.Writer) error {
	if project == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return cli.NewExitError(exitDependencyUnavailable, err)
		}
		project = cwd
	}
	project, err := filepath.Abs(project)
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	if _, ok := workloopdomain.PassOf(agent); !ok {
		// Exit 2 and not 1: a name that is not a pass is an invocation nobody
		// can act on, and the message names the passes there are rather than
		// leaving a scheduled job to guess at a typo.
		return cli.NewExitError(exitInvalidInvocation,
			errUnknownPass{agent: agent, passes: passList()})
	}

	service, err := agentService()
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	// The agent's own output is the pass's log — a launchd job's stdout — and
	// is deliberately not discarded the way a wave's is: there is one of it,
	// and a failed audit with nothing but an exit code is an audit nobody can
	// act on.
	loop := workloop.Service{
		Project:     project,
		Root:        root,
		Trigger:     trigger,
		Deny:        loopDeny(root),
		Agents:      agentLauncher{service: service, stdout: stdout, stderr: stderr},
		Definitions: workloopadapter.AgentDefinitions{Dir: os.Getenv(envAgentDir)},
		Tasks:       librarySavedTasks{},
		Pacing:      pacingState(),
		Refills:     workloopadapter.FlightFile{Dir: loopLogDir()},
		Members:     workspaceMembers{root: root},
		Branches:    workloopadapter.Worktrees{Root: root},
		// The compactor's fenced tree is cut the way a lane's is.
		Worktrees: workloopadapter.Worktrees{Root: root},
	}
	if err := loop.RunPass(ctx, agent, scope); err != nil {
		if errors.Is(err, workloopadapter.ErrNoDefinition) || errors.Is(err, workloop.ErrDenylistUnread) {
			// Exit 4 and not 1: the words the pass was going to follow are not
			// on this machine, which is the same shape as a missing
			// credential — nothing ran, and nothing about the tree changed.
			return cli.NewExitError(exitDependencyUnavailable, err)
		}
		// The agent's own exit, reported as a capability failure: the run
		// saying so is already written, and what the schedule needs from this
		// process is that the pass did not do its work.
		return cli.NewExitError(exitCapabilityFailure, err)
	}
	return nil
}

// librarySavedTasks is workloop's SavedTasks port over the same library
// `/add` and the board's `n` write to. It lists and does nothing else — the
// orchestrator is handed the library, and nothing imports into it or deletes
// from it on the pass's behalf. A data root that would not resolve is the
// library's error, so the pass says it rather than reading an empty list.
type librarySavedTasks struct{}

func (librarySavedTasks) SavedTasks(context.Context) ([]workloopdomain.SavedTask, error) {
	dirs, err := agentRunDirs()
	if err != nil {
		return nil, err
	}
	return taskLibrary(dirs.dataDir).List()
}

// errUnknownPass says what was asked for and what there is, in one sentence,
// because the caller is a shell script and the message is the whole of what it
// leaves behind.
type errUnknownPass struct{ agent, passes string }

func (e errUnknownPass) Error() string {
	return e.agent + " is not one of the work loop's passes; they are " + e.passes
}
