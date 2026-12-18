package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	slackadapter "github.com/morris-frank/cappy/internal/surface/slack/adapter"
	slackapp "github.com/morris-frank/cappy/internal/surface/slack/app"
	workloopadapter "github.com/morris-frank/cappy/internal/workloop/adapter"
	workloop "github.com/morris-frank/cappy/internal/workloop/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
)

// The work loop's chain — plan, work, supervise, integrate — is reached through
// `--chain` on the two verbs that already run its parts: `pass
// work-orchestrator --chain` is the plan step, `pass work-integrator --chain`
// the integrate step, and `wave --chain` the work step. A flag and not a row,
// for --dry-run's reason: a step is one pass or one wave run as a link of the
// loop, not an operation anybody asks for separately. The rules are
// internal/workloop/domain's chain.go; the sequencing is workloop/app's Chain.
//
// `wave --chain --detached` is the backgrounded supervisor the work step
// starts, and is not something a person types.

type chainOptions struct {
	project, plan, from string
	// trigger is what started this step, which a pass it runs records; empty
	// is a person typing it.
	trigger workloopdomain.Trigger
}

func runChain(ctx context.Context, step workloopdomain.Step, opts chainOptions, stdout, stderr io.Writer) error {
	in, err := resolveChainInputs(opts)
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	return chainExit(composeChain(in, stdout, stderr).Run(ctx, step))
}

// chainInputs is everything a chain is composed from, resolved before any of
// it is: a failure here is a dependency unavailable, never a step run.
type chainInputs struct {
	// project is absolute, the working directory when none was given.
	project, root, plan, from string
	trigger                   workloopdomain.Trigger
	// self is this binary, which the detached wave runs; installed is the one
	// the fresh build replaces.
	self, installed string
	ends            runEnds
}

func resolveChainInputs(opts chainOptions) (chainInputs, error) {
	in := chainInputs{project: opts.project, plan: opts.plan, from: opts.from, trigger: opts.trigger}
	if in.project == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return chainInputs{}, err
		}
		in.project = cwd
	}
	var err error
	if in.project, err = filepath.Abs(in.project); err != nil {
		return chainInputs{}, err
	}
	if in.root, err = loopRoot(); err != nil {
		return chainInputs{}, err
	}
	if in.plan == "" {
		in.plan = workloopdomain.LoopFile(in.root, workloopdomain.LaunchFile)
	}
	if in.trigger == "" {
		in.trigger = workloopdomain.TriggerManual
	}
	if in.self, err = os.Executable(); err != nil {
		return chainInputs{}, err
	}
	if in.installed, err = livePath(); err != nil {
		return chainInputs{}, err
	}
	if in.ends, err = newRunEnds(); err != nil {
		return chainInputs{}, err
	}
	return in, nil
}

// composeChain wires the workloop Chain and its Roll over this binary's
// adapters; it resolves nothing and runs nothing.
func composeChain(in chainInputs, stdout, stderr io.Writer) workloop.Chain {
	logDir := loopLogDir()
	steps := workloopadapter.LoopSteps{
		Project: in.project,
		LogDir:  logDir,
		Binary:  in.installed,
		Wave: append([]string{
			in.self, "loop", "start", "batch", "--project", in.project, "--plan", in.plan,
			"--chain", "--detached",
		}, fromFlag(in.from)...),
		RefillArgs: append([]string{"start", "batch", "--project", in.project, "--plan", in.plan, "--refill"}, fromFlag(in.from)...),
		Stdout:     stdout,
		Stderr:     stderr,
	}
	origin := chainOrigin(in.project, in.root)
	wave := chainWave{project: in.project, root: in.root, plan: in.plan, from: in.from}
	return workloop.Chain{
		Pacing:   pacingState(),
		State:    workloopadapter.ChainStateFiles{Dir: logDir},
		Waves:    workloopadapter.WaveFiles{Dir: logDir},
		Steps:    steps,
		Origin:   origin,
		Checkout: workloopadapter.LoopFiles{Root: in.root, Plan: in.plan},
		Plans:    workloopadapter.PlanSnapshots{Root: in.root, Dir: logDir},
		Notifier: chainNotifier{out: stderr},
		Awake:    workloopadapter.Caffeinate{},
		Wave:     wave,
		Passes:   chainPasses{project: in.project, root: in.root, trigger: in.trigger, stdout: stdout, stderr: stderr},
		Build:    workloopadapter.Build{Project: in.project, Binary: in.installed, Stdout: stdout, Stderr: stderr},
		Out:      stdout,
		FixMain:  workloop.FixMain{Runs: origin, Tasks: librarySavedTasks{}, Saver: loopTaskSaver{}},
		Roll: workloop.Roll{
			Tasks:   librarySavedTasks{},
			Flights: workloopadapter.FlightFile{Dir: logDir},
			Ends:    in.ends,
			Fresh:   steps,
			Image:   workloopadapter.NewImage(in.self),
			Slots:   workloopadapter.SlotFile{Dir: logDir},
			Finish:  wave,
		},
	}
}

// chainExit is a run's error as the interaction contract reads it: an
// unreachable origin is a dependency unavailable.
func chainExit(err error) error {
	if errors.Is(err, workloop.ErrUnreachable) {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	return err
}

// envSlackWaveChannel is the Slack channel, by id, the wave is posted to with
// the Slack app's bot token (serve_slack.go's), which must be in it. Unset is
// no wave in Slack, said on out: where the loop's waves go is the operator's
// to choose, and no default channel is guessed.
const envSlackWaveChannel = "CAPPY_SLACK_WAVE_CHANNEL"

// chainNotifier sends the integrator's NOTIFY as agentrun's wave Notice
// through the Notifier port: posted once to CAPPY_SLACK_WAVE_CHANNEL as the
// wave's mrkdwn message, through slack/app's WaveNotifier. It was Telegram's
// until chat left, and `.claude/work-loop.sh notify` before that. No
// credentials or no channel is a line and the message on out, never a failed
// step: a status message is not the work.
//
// No desk notification card: a Mac runs no cappy-worker (cmd/cappy's newSetupCmd),
// so the worker has no notification centre to post to.
type chainNotifier struct {
	out io.Writer
	// server is Slack's Web API, empty for the real one.
	server string
}

func (n chainNotifier) Notify(ctx context.Context, message string) error {
	wave := agentrun.WaveNotice(message)
	token, err := secrets.Resolve(envSlackBotToken)
	channel, chErr := secrets.Resolve(envSlackWaveChannel)
	if err != nil || chErr != nil {
		cli.Writef(n.out, "notify: no %s or %s in the environment; message not sent\n%s\n", envSlackBotToken, envSlackWaveChannel, message)
		return nil
	}
	var opts []slackadapter.Option
	if n.server != "" {
		opts = append(opts, slackadapter.WithBaseURL(n.server))
	}
	client := slackadapter.New(token, "", opts...)
	return slackapp.WaveNotifier{Slack: client, Channel: channel}.Notify(ctx, wave)
}

// chainWave is the WaveRunner port: a dry run of the wave verb's own service.
type chainWave struct{ project, root, plan, from string }

func (w chainWave) Would(ctx context.Context) (workloopdomain.Refilled, error) {
	wave, err := waveService(w.project, w.root, w.plan, w.from).Run(ctx, true)
	return wave.Refilled(time.Now()), err
}

// Finish is the supervisor's Finisher: the same service, marking through
// libraryFinisher.
func (w chainWave) Finish(ctx context.Context, branches []string) []string {
	return waveService(w.project, w.root, w.plan, w.from).FinishMerged(ctx, branches, libraryFinisher{})
}

// libraryFinisher is the TaskFinisher over agentrun's MarkTaskDone, the one
// `cappy-worker backlog finish` calls, projected as that is.
type libraryFinisher struct{}

func (libraryFinisher) FinishTask(ctx context.Context, id, pullRequest string) error {
	dirs, err := agentRunDirs()
	if err != nil {
		return err
	}
	library := taskLibrary(dirs.dataDir)
	_, _, err = agentrun.MarkTaskDone(ctx, library, newTaskTracker(library), id, pullRequest, time.Now().UTC())
	if errors.Is(err, agentrundomain.ErrDoneByAnotherPullRequest) {
		return fmt.Errorf("%w: %w", workloop.ErrDoneElsewhere, err)
	}
	return err
}

// loopTaskSaver is FixMain's TaskSaver over agentrun's SaveTask, into the
// library `/add` writes to, under OriginLoop, which the tracker never projects.
type loopTaskSaver struct{}

func (loopTaskSaver) SaveTask(ctx context.Context, title, prompt string) (string, error) {
	dirs, err := agentRunDirs()
	if err != nil {
		return "", err
	}
	saved, _, err := agentrun.SaveTask(ctx, taskLibrary(dirs.dataDir), newTaskProjector(), title, prompt, agentrun.OriginLoop, time.Now())
	return saved.ID, err
}

// chainPasses is the PassRunner port over the pass verb.
type chainPasses struct {
	project, root  string
	trigger        workloopdomain.Trigger
	stdout, stderr io.Writer
}

func (p chainPasses) RunPass(ctx context.Context, agent string) error {
	return runPass(ctx, agent, "", p.project, p.root, p.trigger, p.stdout, p.stderr)
}

// fromFlag passes --from on only when one was given: empty is each
// repository's own default branch, which a flag spelled out would override.
func fromFlag(from string) []string {
	if from == "" {
		return nil
	}
	return []string{"--from", from}
}
