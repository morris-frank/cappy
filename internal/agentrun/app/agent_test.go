package app_test

import (
	"context"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// fakeRuns stands in for the run log the composition root binds, and counts
// what it was given: every assertion below about "exactly one run" is an
// assertion about this slice's length.
type fakeRuns struct {
	runs []app.AgentRun
	err  error
}

func (f *fakeRuns) RecordAgentRun(_ context.Context, run app.AgentRun) error {
	f.runs = append(f.runs, run)
	return f.err
}

type fakeGitRefs struct {
	ref app.GitRef
	err error
	dir string
}

func (f *fakeGitRefs) Ref(_ context.Context, dir string) (app.GitRef, error) {
	f.dir = dir
	if f.err != nil {
		return app.GitRef{}, f.err
	}
	return f.ref, nil
}

// fakeStarter records the argv a Service resolved, so these tests assert the
// binding the caller's agent NAME turned into — never a real subprocess.
type fakeStarter struct {
	argv    []string
	env     []string
	workDir string
	stdin   io.Reader
	// prompt is what a launch handed the agent on stdin as its prompt
	// (Binding.PromptOnStdin), read off as the process would.
	prompt string
	err    error
	// exit is what the started process eventually exits with, reported the way
	// the real starter reports it: through onDone, after Start has returned.
	exit error
	// says is what the process writes to stdout before it exits, which is
	// where a subscription announces it has nothing left.
	says string
}

func (f *fakeStarter) Start(_ context.Context, workDir string, argv, env []string, stdin io.Reader, stdout, _ io.Writer, onDone func(error)) error {
	f.argv, f.env, f.workDir, f.stdin = argv, env, workDir, stdin
	if r, ok := stdin.(*strings.Reader); ok {
		b, _ := io.ReadAll(r)
		f.prompt = string(b)
	}
	if f.says != "" && stdout != nil {
		_, _ = io.WriteString(stdout, f.says)
	}
	if f.err != nil {
		return f.err
	}
	if onDone != nil {
		onDone(f.exit)
	}
	return nil
}

type fakeRunner struct {
	argv  []string
	env   []string
	calls int
	out   []byte
	err   error
	// answers, when non-nil, is consulted per call so a test can fail the
	// first subscription and succeed on the next.
	answers []runnerAnswer
}

type runnerAnswer struct {
	out []byte
	err error
}

func (f *fakeRunner) Run(_ context.Context, argv, env []string) ([]byte, error) {
	f.argv, f.env = argv, env
	f.calls++
	if f.answers != nil {
		answer := f.answers[min(f.calls-1, len(f.answers)-1)]
		return answer.out, answer.err
	}
	return f.out, f.err
}

func TestLaunchRefusesAnEmptyWorkDir(t *testing.T) {
	starter := &fakeStarter{}
	err := app.Service{Starter: starter}.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x"})
	if err == nil {
		t.Fatal("expected an error launching with no validated working directory")
	}
	if starter.argv != nil {
		t.Fatal("nothing may start before a working directory is validated")
	}
}

func TestLaunchResolvesTheAgentNameThroughTheRegistry(t *testing.T) {
	starter := &fakeStarter{}
	req := app.SessionRequest{Agent: "codex", Prompt: "fix the bug", WorkDir: "/tmp/wt"}
	if err := (app.Service{Starter: starter, Runs: &fakeRuns{}}).Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	want := []string{"codex", "exec", "--json", "fix the bug"}
	if !slices.Equal(starter.argv, want) {
		t.Fatalf("argv = %q, want %q — the caller passes a name, the registry decides the argv", starter.argv, want)
	}
	if starter.workDir != "/tmp/wt" {
		t.Fatalf("workDir = %q, want the validated directory passed straight through", starter.workDir)
	}
}

func TestCompleteReturnsTheAgentAnswerVerbatim(t *testing.T) {
	runner := &fakeRunner{out: []byte(`{"project":"atlas"}`)}
	svc := app.Service{Runner: runner}
	out, err := svc.Complete(context.Background(), app.CompletionRequest{Agent: "llm", Prompt: "pick", Schema: "project string"})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if string(out) != `{"project":"atlas"}` {
		t.Fatalf("answer = %q, want it unmodified — this layer never interprets an agent's reply", out)
	}
	want := []string{"llm", "--schema", "project string", "pick"}
	if !slices.Equal(runner.argv, want) {
		t.Fatalf("argv = %q, want %q", runner.argv, want)
	}
}

func TestCompleterBindsOneAgentAndModel(t *testing.T) {
	runner := &fakeRunner{out: []byte("ok")}
	c := app.Completer{Service: app.Service{Runner: runner}, Agent: "llm", Model: "gpt-5"}
	if _, err := c.Complete(context.Background(), "rewrite this", ""); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	want := []string{"llm", "-m", "gpt-5", "rewrite this"}
	if !slices.Equal(runner.argv, want) {
		t.Fatalf("argv = %q, want %q", runner.argv, want)
	}
}

func TestASessionAgentIsNeverAskedForACompletion(t *testing.T) {
	runner := &fakeRunner{}
	svc := app.Service{Runner: runner}
	if _, err := svc.Complete(context.Background(), app.CompletionRequest{Agent: "claude", Prompt: "x"}); err == nil {
		t.Fatal("expected an error: a coding agent's session output is not a one-shot answer")
	}
	if runner.argv != nil {
		t.Fatal("nothing may run once the binding has already refused")
	}
}

func TestAnUnconfiguredServiceRefusesRatherThanNoOps(t *testing.T) {
	if err := (app.Service{}).Launch(context.Background(), app.SessionRequest{Agent: "claude", WorkDir: "/tmp"}); err == nil {
		t.Fatal("expected an error with no process starter wired in")
	}
	if _, err := (app.Service{}).Complete(context.Background(), app.CompletionRequest{Agent: "llm"}); err == nil {
		t.Fatal("expected an error with no command runner wired in")
	}
}

func TestAgentsListsTheRegistry(t *testing.T) {
	svc := app.Service{Registry: domain.Registry{"claude": {Name: "claude"}}}
	if got := svc.Agents(); !slices.Equal(got, []string{"claude"}) {
		t.Fatalf("Agents() = %q, want the configured registry", got)
	}
}

// TestLaunchRecordsExactlyOneRunWhenTheAgentExits is the invariant U17 exists
// for. Four defects shared one cause — nothing wrote a record when a launch
// ended — so the count matters as much as the content: two records would make a
// finished claim ambiguous, and none is the state that made every claimed task
// read as running forever.
func TestLaunchRecordsExactlyOneRunWhenTheAgentExits(t *testing.T) {
	runs := &fakeRuns{}
	starter := &fakeStarter{}
	at := time.Date(2026, 8, 21, 9, 0, 0, 0, time.UTC)
	svc := app.Service{Starter: starter, Runs: runs, Now: func() time.Time { return at }}
	req := app.SessionRequest{
		Agent:   "claude",
		Prompt:  "vault do a filing run over the inbox",
		WorkDir: "/tmp/wt",
		Task:    app.TaskRef{ID: "tg-18", File: "/data/queue/started/2026-08-21 tg-18.md"},
	}
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}

	if len(runs.runs) != 1 {
		t.Fatalf("recorded %d runs, want exactly 1", len(runs.runs))
	}
	got := runs.runs[0]
	if got.Err != nil {
		t.Errorf("Err = %v, want nil for an agent that exited cleanly", got.Err)
	}
	if got.Task.ID != "tg-18" || got.Task.File != "/data/queue/started/2026-08-21 tg-18.md" {
		t.Errorf("Task = %+v, want the claim the launch was running", got.Task)
	}
	// The hash is the join with the claim file, so it is the hash of the bytes
	// handed to the agent and nothing else.
	if want := contenthash.String(req.Prompt); got.PromptHash != want {
		t.Errorf("PromptHash = %q, want %q", got.PromptHash, want)
	}
	if !got.StartedAt.Equal(at) || !got.FinishedAt.Equal(at) {
		t.Errorf("timestamps = (%v, %v), want both from the service's clock", got.StartedAt, got.FinishedAt)
	}
}

// A launch that never started is still a launch that happened, and the record
// is the only thing that says so: without it the claim it was running would sit
// in started/ with no outcome, indistinguishable from work still going.
func TestLaunchRecordsARunWhenTheProcessNeverStarts(t *testing.T) {
	runs := &fakeRuns{}
	starter := &fakeStarter{err: errors.New("exec: \"claude\": executable file not found in $PATH")}
	svc := app.Service{Starter: starter, Runs: runs}

	err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"})
	if err == nil {
		t.Fatal("Launch() error = nil, want the start failure reported to the caller")
	}
	if len(runs.runs) != 1 {
		t.Fatalf("recorded %d runs, want exactly 1", len(runs.runs))
	}
	if runs.runs[0].Err == nil {
		t.Error("Err = nil, want the failure that stopped the agent from starting")
	}
}

// The agent's own exit error is what the record carries, not a launch error:
// "the agent ran and failed" and "the agent never ran" are different facts and
// a reader that could not tell them apart would have to guess.
func TestLaunchRecordsTheAgentExitError(t *testing.T) {
	runs := &fakeRuns{}
	agentErr := errors.New("exit status 1")
	starter := &fakeStarter{exit: agentErr}
	svc := app.Service{Starter: starter, Runs: runs}

	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(runs.runs) != 1 {
		t.Fatalf("recorded %d runs, want exactly 1", len(runs.runs))
	}
	if !errors.Is(runs.runs[0].Err, agentErr) {
		t.Errorf("Err = %v, want the agent's exit error", runs.runs[0].Err)
	}
}

// The caller's own callback still runs, and it runs after the record: a chat
// reaction that fired before the outcome was durable would tell a human the
// work was over while the queue still called it running.
func TestLaunchStillCallsTheCallersCallback(t *testing.T) {
	runs := &fakeRuns{}
	starter := &fakeStarter{}
	recordedFirst := false
	svc := app.Service{Starter: starter, Runs: runs}
	req := app.SessionRequest{
		Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt",
		OnDone: func(error) { recordedFirst = len(runs.runs) == 1 },
	}
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if !recordedFirst {
		t.Error("the caller's callback ran before the run was recorded")
	}
}

// An unwritable run log must not swallow the launch: the agent is already
// running, and there is no caller left to return the failure to.
func TestLaunchSurvivesAnUnwritableRunLog(t *testing.T) {
	runs := &fakeRuns{err: errors.New("disk full")}
	starter := &fakeStarter{}
	svc := app.Service{Starter: starter, Runs: runs}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
}

func TestLaunchRefusesWithNoRunLog(t *testing.T) {
	starter := &fakeStarter{}
	err := app.Service{Starter: starter}.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"})
	if err == nil {
		t.Fatal("Launch() error = nil with no run log, want a refusal")
	}
	if starter.argv != nil {
		t.Error("an agent was started for a launch nothing could record")
	}
}

// The run says where the work sat, read before the process starts: reading it
// afterwards would report the agent's own first commit as the state it was
// given.
func TestLaunchRecordsTheGitRefOfTheWorkingDirectory(t *testing.T) {
	runs := &fakeRuns{}
	refs := &fakeGitRefs{ref: app.GitRef{RepoPath: "/tmp/wt", Branch: "tasks-tg-18", Commit: "9f86d081"}}
	svc := app.Service{Starter: &fakeStarter{}, Runs: runs, GitRefs: refs}

	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if refs.dir != "/tmp/wt" {
		t.Errorf("asked about %q, want the launch's own working directory", refs.dir)
	}
	if len(runs.runs) != 1 || len(runs.runs[0].GitRefs) != 1 {
		t.Fatalf("git refs = %+v, want exactly the one repository this launch ran in", runs.runs)
	}
	if got := runs.runs[0].GitRefs[0]; got.Branch != "tasks-tg-18" || got.Commit != "9f86d081" {
		t.Errorf("git ref = %+v, want the branch and commit the reader reported", got)
	}
}

// A launch across several repositories — a work-loop lane — carries one ref
// per repository, which is what gitRefs being a list was for.
func TestALaunchAcrossRepositoriesRecordsARefForEach(t *testing.T) {
	runs := &fakeRuns{}
	svc := app.Service{Starter: &fakeStarter{}, Runs: runs, GitRefs: refsByDir{}}
	if err := svc.Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "x", WorkDir: "/f/lane",
		Repositories: []string{"/f/lane/morris-frank/cappy", "/f/lane/acme/platform"},
	}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(runs.runs) != 1 {
		t.Fatalf("recorded %d runs, want exactly 1", len(runs.runs))
	}
	refs := runs.runs[0].GitRefs
	if len(refs) != 2 || refs[0].RepoPath != "/f/lane/morris-frank/cappy" || refs[1].RepoPath != "/f/lane/acme/platform" {
		t.Errorf("git refs = %+v, want one per repository and none for the directory holding them", refs)
	}
}

type refsByDir struct{}

func (refsByDir) Ref(_ context.Context, dir string) (app.GitRef, error) {
	return app.GitRef{RepoPath: dir, Branch: "feat/both"}, nil
}

// A working directory nothing can describe still launched and is still
// recorded: a project folder that is not a repository is a configuration
// mistake, not a reason to lose the run.
func TestLaunchRecordsARunWhenTheGitRefCannotBeRead(t *testing.T) {
	runs := &fakeRuns{}
	svc := app.Service{
		Starter: &fakeStarter{},
		Runs:    runs,
		GitRefs: &fakeGitRefs{err: errors.New("repository does not exist")},
	}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/plain"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(runs.runs) != 1 {
		t.Fatalf("recorded %d runs, want exactly 1", len(runs.runs))
	}
	if len(runs.runs[0].GitRefs) != 0 {
		t.Errorf("git refs = %+v, want none when nothing could name the repository", runs.runs[0].GitRefs)
	}
}

// recordingContext is a run log that keeps the context it was handed, which is
// the only way to assert what a record was written under.
type recordingContext struct {
	err error
	got bool
}

func (r *recordingContext) RecordAgentRun(ctx context.Context, _ app.AgentRun) error {
	r.err, r.got = ctx.Err(), true
	return nil
}

// A caller that ENDS an agent it started still owes the one run that launch
// writes, so the record is written under a context the cancellation does not
// reach — the run store refuses a cancelled one, and losing exactly the
// launches somebody deliberately stopped is the hole nothing can fill
// afterwards. cappy-worker's board quitting mid-review is what does the stopping.
func TestACancelledLaunchStillRecordsItsRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	runs := &recordingContext{}
	// A starter that ends with its context, the way exec.CommandContext does.
	starter := &contextStarter{}
	svc := app.Service{Starter: starter, Runs: runs}

	if err := svc.Launch(ctx, app.SessionRequest{Agent: "claude", Prompt: "p", WorkDir: "/w"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	cancel()
	<-starter.done

	if !runs.got {
		t.Fatal("a cancelled launch wrote no run at all")
	}
	if runs.err != nil {
		t.Errorf("the run was recorded under a cancelled context (%v), which the run store refuses", runs.err)
	}
}

// contextStarter ends its "process" when the launch's context does.
type contextStarter struct{ done chan struct{} }

func (s *contextStarter) Start(ctx context.Context, _ string, _, _ []string, _ io.Reader, _, _ io.Writer, onDone func(error)) error {
	s.done = make(chan struct{})
	go func() {
		<-ctx.Done()
		onDone(ctx.Err())
		close(s.done)
	}()
	return nil
}

// What the caller said started a launch reaches its run untouched.
func TestLaunchRecordsTheTriggerItWasGiven(t *testing.T) {
	runs := &fakeRuns{}
	svc := app.Service{Starter: &fakeStarter{}, Runs: runs, GitRefs: &fakeGitRefs{}}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/plain", Trigger: "chain"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(runs.runs) != 1 || runs.runs[0].Trigger != "chain" {
		t.Errorf("runs = %+v, want one triggered by chain", runs.runs)
	}
}

// Every launch that can be handed an id is, whether or not a caller asked to
// be told it, and its run records that id under the harness that ran it: the
// run's exact join to its transcript and to a held capture of the session.
func TestALaunchRecordsTheSessionItWasHanded(t *testing.T) {
	runs, starter := &fakeRuns{}, &fakeStarter{}
	req := app.SessionRequest{Agent: "claude", Prompt: "fix it", WorkDir: "/tmp/wt"}
	if err := (app.Service{Starter: starter, Runs: runs}).Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	i := slices.Index(starter.argv, "--session-id")
	if i < 0 {
		t.Fatalf("argv = %q, want a session id handed to the launch", starter.argv)
	}
	want := agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: starter.argv[i+1]}
	if len(runs.runs) != 1 || runs.runs[0].Session != want {
		t.Fatalf("runs = %+v, want one recording session %+v", runs.runs, want)
	}
}

// codex names its own thread on stdout before the first turn, and that is the
// session its run records, told to a caller or not.
func TestACodexLaunchRecordsTheThreadItsStreamNamed(t *testing.T) {
	runs := &fakeRuns{}
	svc := app.Service{Starter: &fakeStarter{says: codexStream}, Runs: runs}
	req := app.SessionRequest{Agent: "codex", Prompt: "fix it", WorkDir: "/tmp/wt"}
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	want := agentlog.Identity{Harness: agentlog.HarnessCodex, SessionID: "019a-thread"}
	if len(runs.runs) != 1 || runs.runs[0].Session != want {
		t.Fatalf("runs = %+v, want one recording session %+v", runs.runs, want)
	}
}

// An agent the registry knows nothing about names no harness, so its run
// records no session rather than half of one.
func TestAnUnknownAgentsLaunchRecordsNoSession(t *testing.T) {
	runs := &fakeRuns{}
	req := app.SessionRequest{Agent: "some-future-agent", Prompt: "fix it", WorkDir: "/tmp/wt"}
	if err := (app.Service{Starter: &fakeStarter{}, Runs: runs}).Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(runs.runs) != 1 || runs.runs[0].Session != (agentlog.Identity{}) {
		t.Fatalf("runs = %+v, want one recording no session", runs.runs)
	}
}

// An attributed task spends its owner's subscription and nobody else's: the
// owner's slot is taken over one with more headroom, an owner with none here
// is refused in words with no launch and one run, and a shared task keeps the
// rotation's best slot.
func TestAnAttributedLaunchSpendsOnlyItsOwnersSubscription(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)}
	reset := clock.at.Add(3 * time.Hour)
	reader := &usage{clock: clock, says: map[string]domain.Quota{
		"ada": half(),
		"bo":  {Windows: []domain.QuotaWindow{{Name: "five_hour", Kind: domain.QuotaSession, Utilization: 0.1}}},
		"cy":  spent(reset),
	}}
	launch := func(owner string) (*fakeStarter, *fakeRuns, error) {
		starter, runs := &fakeStarter{}, &fakeRuns{}
		svc := app.Service{
			Starter: starter, Runs: runs, Now: clock.now, Usage: reader,
			Credentials: app.NewCredentials(claude("ada"), claude("bo"), claude("cy"), subscription("codex", "CODEX_HOME", "spare")),
		}
		err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt", Owner: owner})
		return starter, runs, err
	}

	for owner, words := range map[string]string{
		"dee@example.org": "waiting: dee@example.org has no subscription on this worker",
		"cy@example.org":  "waiting: cy@example.org's subscription is out until 12:00",
	} {
		starter, runs, err := launch(owner)
		if err == nil || err.Error() != words {
			t.Errorf("owner %s: err = %v, want %q", owner, err, words)
		}
		if starter.argv != nil {
			t.Errorf("owner %s: launched %q under somebody else's subscription", owner, starter.argv)
		}
		if len(runs.runs) != 1 || runs.runs[0].Err == nil {
			t.Errorf("owner %s: runs = %+v, want one refused run", owner, runs.runs)
		}
	}

	starter, _, err := launch("ADA@example.org")
	if err != nil {
		t.Fatalf("owner's Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/ada"}; !slices.Equal(starter.env, want) {
		t.Errorf("owner's env = %q, want %q", starter.env, want)
	}

	starter, _, err = launch("")
	if err != nil {
		t.Fatalf("shared Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/bo"}; !slices.Equal(starter.env, want) {
		t.Errorf("shared env = %q, want %q, the most headroom", starter.env, want)
	}
}

// This machine's profiles are its operator's: their own launch takes the one
// with most headroom whatever account it is, while anyone else's still waits
// for an account of their own.
func TestTheOperatorsLaunchSpendsThisMachinesProfiles(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 10, 16, 9, 0, 0, 0, time.UTC)}
	reader := &usage{clock: clock, says: map[string]domain.Quota{
		"ada": spent(clock.at.Add(time.Hour)),
		"bo":  half(),
	}}
	launch := func(owner string) (*fakeStarter, error) {
		starter := &fakeStarter{}
		svc := app.Service{
			Starter: starter, Runs: &fakeRuns{}, Now: clock.now, Usage: reader, Operator: "Ada@example.org",
			Credentials: app.NewCredentials(claude("ada"), claude("bo")),
		}
		return starter, svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt", Owner: owner})
	}
	starter, err := launch("ada@example.org")
	if err != nil {
		t.Fatalf("operator's Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/bo"}; !slices.Equal(starter.env, want) {
		t.Errorf("operator's env = %q, want %q", starter.env, want)
	}
	if _, err := launch("dee@example.org"); err == nil {
		t.Error("a stranger's launch spent the operator's profiles")
	}
}

type fakeOrigins map[string]string

func (f fakeOrigins) Origin(dir string) string { return f[dir] }

// On a hosted worker a saved task's launch runs in the agent container, in its
// owner's home there or mario-shared's, through `docker exec`; the GitHub token and the
// subscription's environment reach that container on stdin alone, never in
// argv or an environment docker would record. Only a login that travels in
// that environment pays — the owner's stored token — never a profile directory
// of the worker's that container does not mount, nor the worker's config
// directory for the token. A launch carrying no saved task, and every launch
// with no AsOwner, is as before.
func TestASavedTasksLaunchRunsInItsOwnersHome(t *testing.T) {
	launch := func(owner, savedTask string) (*fakeStarter, *fakeRuns) {
		starter, runs := &fakeStarter{}, &fakeRuns{}
		svc := app.Service{
			Starter: starter, Runs: runs,
			Credentials: app.NewCredentials(claude("ada")),
			Owners:      &ownerTokens{held: []app.OwnerToken{{Owner: "ada@example.org", Token: adaToken, ConfigDir: "/data/claude-owners/ada"}}},
			AsOwner: &app.AsOwner{
				Worker: "/srv/w/bin/cappy-worker", Homes: "/data/homes", GitHubToken: func() string { return "ghs_secret" },
				Origins: fakeOrigins{"/tmp/wt": "https://github.com/o/r.git"},
			},
		}
		req := app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt", Owner: owner, SavedTask: savedTask}
		if err := svc.Launch(context.Background(), req); err != nil {
			t.Fatalf("owner %q: Launch: %v", owner, err)
		}
		return starter, runs
	}

	// A run attributed to no one has no login that travels: the worker's
	// profiles are directories mario-shared does not mount, so none is handed.
	paid := map[string][]string{"Ada@example.org": {domain.ClaudeTokenEnv + "=" + adaToken}, "": nil}
	for owner, home := range map[string]string{"Ada@example.org": "mario-ada", "": "mario-shared"} {
		starter, runs := launch(owner, "measure-it")
		head := []string{"docker", "exec", "-i", "-e", "HOME=/data/homes/" + home, "agent", "/srv/w/bin/cappy-worker", "agent", "launch"}
		if len(starter.argv) < len(head)+3 || !slices.Equal(starter.argv[:len(head)], head) {
			t.Fatalf("owner %q: argv = %q, want it to start %q", owner, starter.argv, head)
		}
		if rest := starter.argv[len(head)+1:]; rest[0] != "--" || rest[1] != "claude" {
			t.Errorf("owner %q: argv = %q, want <branch> -- and the agent's own argv", owner, starter.argv)
		}
		if starter.env != nil || slices.ContainsFunc(starter.argv, func(a string) bool { return strings.Contains(a, "ghs_secret") || strings.Contains(a, adaToken) }) {
			t.Errorf("owner %q: the token or env crossed into the container outside stdin: argv %q env %q", owner, starter.argv, starter.env)
		}
		handoff, err := domain.ReadHandoff(starter.stdin)
		if err != nil {
			t.Fatalf("owner %q: ReadHandoff: %v", owner, err)
		}
		want := domain.Handoff{Origin: "https://github.com/o/r.git", GitHubToken: "ghs_secret", Env: paid[owner]}
		if !reflect.DeepEqual(handoff, want) {
			t.Errorf("owner %q: handoff = %+v, want %+v", owner, handoff, want)
		}
		if len(runs.runs) != 1 {
			t.Errorf("owner %q: %d runs, want exactly one", owner, len(runs.runs))
		}
	}

	if starter, _ := launch("", ""); starter.argv[0] != "claude" || starter.prompt != "x" {
		t.Errorf("a launch with no saved task: argv %q, want the agent itself", starter.argv)
	}
}

type fakeMembers []string

func (f fakeMembers) Members(string) []string { return f }

// A shared task saved from a workstation's workspace root runs there among
// every member repository; on the worker its launch is handed each member's
// origin at its path under the root, so its clone holds what the root held. A
// member with no origin, or outside the root, is not handed.
func TestAnOwnerLaunchAtTheWorkspaceRootIsHandedItsMembers(t *testing.T) {
	starter := &fakeStarter{}
	svc := app.Service{
		Starter: starter, Runs: &fakeRuns{},
		Credentials: app.NewCredentials(claude("ada")),
		AsOwner: &app.AsOwner{
			Worker: "/srv/w/bin/cappy-worker",
			Origins: fakeOrigins{
				"/srv/code/acme/hub": "https://github.com/o/hub.git",
				"/srv/code/mario":    "https://github.com/o/mario.git",
				"/elsewhere/x":       "https://github.com/o/x.git",
			},
			Members: fakeMembers{"/srv/code/acme/hub", "/srv/code/mario", "/srv/code/scratch", "/elsewhere/x"},
		},
	}
	req := app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/srv/code", SavedTask: "find-hub"}
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	handoff, err := domain.ReadHandoff(starter.stdin)
	if err != nil {
		t.Fatalf("ReadHandoff: %v", err)
	}
	want := []domain.HandedRepository{
		{Path: "acme/hub", Origin: "https://github.com/o/hub.git"},
		{Path: "mario", Origin: "https://github.com/o/mario.git"},
	}
	if handoff.Origin != "" || !reflect.DeepEqual(handoff.Repositories, want) {
		t.Errorf("handoff = %+v, want no origin and repositories %+v", handoff, want)
	}
}

// A launch handed its owner's slice still tells its caller it is done, and
// only once the staging is removed.
func TestASlicedLaunchTellsItsCallerAfterRemovingTheSlice(t *testing.T) {
	source := &fakeSlices{held: map[string]map[string]string{"ada@example.org": {"sha256:a": "ada's meeting"}}}
	svc := app.Service{
		Starter: &readingStarter{}, Runs: &fakeRuns{},
		Credentials: app.NewCredentials(), Owners: twoOwners(),
		AsOwner: &app.AsOwner{Worker: "/srv/w/bin/cappy-worker", Slices: source},
	}
	told, stagedWhenTold := 0, -1
	err := svc.Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt", Owner: "ada@example.org", SavedTask: "measure-it",
		OnDone: func(error) { told++; stagedWhenTold = source.staged },
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if told != 1 || stagedWhenTold != 0 {
		t.Errorf("told %d times with %d slices staged, want once with none", told, stagedWhenTold)
	}
}
