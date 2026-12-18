package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/theme"
	workloopadapter "github.com/morris-frank/cappy/internal/workloop/adapter"
	workloop "github.com/morris-frank/cappy/internal/workloop/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/agentsession"
	githubsource "github.com/morris-frank/cappy/internal/workspace/adapter/github"
	"github.com/morris-frank/cappy/internal/workspace/adapter/gogit"
	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// One wave of the work loop, and the two decisions that moved out of the shell
// to get here: how many agents may run at once, and how each one is started.
//
// The cap was the literal 2 in `.claude/work-loop.sh` — a number nothing could
// fail on, nothing could read and nothing could narrow when the machine was
// busy. It is internal/workloop/domain.CapOf now, over the same burn
// `cappy-worker account show` draws — which is what makes the two boards one fact rather
// than two — with the subscription readings left holding one veto rather than
// the number, since counting accounts measured nothing about what any of them
// could afford. And every agent is started through agentrun/app's Service.Launch, so a wave's launches reach the run log under
// `mario agent` like every other launch cappy makes, rather than being
// reported after the fact from a shell.
//
// This verb runs one wave and returns. Run with --chain it is the loop's work
// step instead, at wave_chain.go, which backgrounds the supervisor; the
// integrator's judgement about whether refills go on stays the integrator's.

// loopHarness and loopModel are what every agent the work loop starts runs
// under — a lane's and a pass's alike. Both are constants here and not flags,
// for the reason the dictation chord is a constant: a launch whose model an
// invocation could choose is a launch whose run record describes work nobody
// can reproduce.
//
// The allowlist is deliberately NOT here. It differs between a lane and the
// auditor, so it travels on the launch from internal/workloop/domain, where
// widening any of the lists is one review of one file.
const (
	loopHarness = "claude"
	loopModel   = "opus"
)

func newWaveCmd() *cobra.Command {
	var f waveFlags

	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "loop-start-batch")
	cmd.Long = "Run one wave of the work loop's implementing agents.\n\n" +
		"Reads the plan's machine-readable tail, works out how many agents may run " +
		"at once from how fast this machine has been spending against its own median, " +
		"scopes each item to the repositories its lane's PLAN header names, " +
		"cuts one worktree per repository for each item that fits, inside the workspace fence, and runs an " +
		"agent for each until they have all ended. Every launch writes exactly one run.\n\n" +
		"--dry-run reports the decision and starts nothing, which is what the loop's " +
		"own pacing step reads."
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "decide the wave and start nothing")
	cmd.Flags().BoolVar(&f.asJSON, "json", false, "write the wave as one console result object")
	cmd.Flags().StringVar(&f.project, "project", "", "the shared checkout a chained pass runs in (default: the working directory)")
	cmd.Flags().StringVar(&f.planAt, "plan", "", "the plan's machine-readable tail (default: $"+workspaceapp.EnvRoot+"/"+workloopdomain.LaunchFile+")")
	// A named ref and never the working tree, which is `upgrade`'s rule for the
	// same reason: the shared checkout of a machine that runs agents is on
	// whatever branch the last task left it, and a lane cut from that is a lane
	// rebasing against a tree nobody meant it to see.
	cmd.Flags().StringVar(&f.from, "from", "", "the ref every lane branch starts at (default: each repository's default branch on origin)")
	// --cap is a ceiling over whatever decided the wave, the readings or a live
	// boost; a boost itself is a number and not a ceiling (domain.Boosted).
	cmd.Flags().IntVar(&f.capFlag, "cap", 0, "an upper bound on the agents this wave may run; 0 means the readings decide")
	cmd.Flags().BoolVar(&f.pacing.show, "pacing", false, "report the loop's pacing state and start nothing")
	cmd.Flags().BoolVar(&f.budget, "budget", false, "print the facts the integrator paces from, one key=value a line, and start nothing")
	cmd.Flags().StringVar(&f.pacing.record, "record", "", "count a pass that started a wave (started) or nothing (empty)")
	cmd.Flags().StringVar(&f.pacing.decide, "decide", "", "act on the integrator's WAVE line: continue, hold <minutes>, or stop")
	cmd.Flags().StringVar(&f.pacing.boost, "boost", "", "open a boost of whole hours at --cap, or close one with off")
	cmd.Flags().StringVar(&f.pacing.hold, "hold", "", "hold the loop for whole minutes (at most 8h), or lift a hold with off")
	cmd.Flags().StringVar(&f.pacing.reason, "reason", "", "why --hold holds, shown wherever the hold is")
	cmd.Flags().BoolVar(&f.chain, "chain", false, "run the loop's work step: decide whether there is work, and background the supervisor")
	cmd.Flags().BoolVar(&f.detached, "detached", false, "the backgrounded supervisor --chain starts")
	_ = cmd.Flags().MarkHidden("detached")
	// The supervisor's two halves, which it starts and nobody types: a refill
	// of the free slots, and the one-lane wave each refilled slot is.
	cmd.Flags().BoolVar(&f.refill, "refill", false, "fill the supervisor's free slots, each with a detached one-lane wave")
	cmd.Flags().StringVar(&f.only, "only", "", "run the one plan item on this branch")
	_ = cmd.Flags().MarkHidden("refill")
	cmd.Flags().StringArrayVar(&f.waiting, "waiting", nil, "a lane whose exit waits for integration; its items are not refilled")
	_ = cmd.Flags().MarkHidden("only")
	_ = cmd.Flags().MarkHidden("waiting")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := checkWaveFlags(cmd, f); err != nil {
			return err
		}
		return dispatchWave(cmd, f)
	}
	return cmd
}

// waveFlags is everything newWaveCmd's flags bind, read by its check and its
// dispatch.
type waveFlags struct {
	dryRun   bool
	asJSON   bool
	project  string
	planAt   string
	from     string
	capFlag  int
	pacing   pacingOptions
	budget   bool
	chain    bool
	detached bool
	refill   bool
	only     string
	waiting  []string
}

// checkWaveFlags refuses, exit 2, an invocation asking for two modes at once
// or a flag without the one it qualifies. Checked here rather than by Cobra's
// flag groups, whose refusal reaches the classifier as a capability failure
// and not exit 2.
func checkWaveFlags(cmd *cobra.Command, f waveFlags) error {
	modes := 0
	for _, name := range []string{"pacing", "budget", "record", "decide", "boost", "hold", "dry-run", "chain", "refill"} {
		if cmd.Flags().Changed(name) {
			modes++
		}
	}
	if modes > 1 {
		return cli.NewExitError(exitInvalidInvocation,
			errors.New("wave: --pacing, --budget, --record, --decide, --boost, --hold, --dry-run, --chain and --refill are one at a time"))
	}
	if cmd.Flags().Changed("reason") && !cmd.Flags().Changed("hold") {
		return cli.NewExitError(exitInvalidInvocation, errors.New("wave: --reason is --hold's"))
	}
	if f.detached && !f.chain {
		return cli.NewExitError(exitInvalidInvocation, errors.New("wave: --detached is --chain's"))
	}
	return nil
}

// dispatchWave runs the one mode a checked invocation asked for: the chain,
// the budget, the pacing state, or else a wave.
func dispatchWave(cmd *cobra.Command, f waveFlags) error {
	switch {
	case f.chain:
		step := workloopdomain.StepWork
		if f.detached {
			step = workloopdomain.StepSupervise
		}
		return runChain(cmd.Context(), step, chainOptions{project: f.project, plan: f.planAt, from: f.from},
			cmd.OutOrStdout(), cmd.ErrOrStderr())
	case f.budget:
		return runBudget(cmd.Context(), cmd.OutOrStdout(), waveOptions{dryRun: true, project: f.project, plan: f.planAt, from: f.from, cap: f.capFlag})
	case f.pacing.any():
		f.pacing.cap = f.capFlag
		return runPacing(cmd.Context(), cmd.OutOrStdout(), f.asJSON, f.pacing)
	}
	return runWave(cmd.Context(), cmd.OutOrStdout(), waveOptions{
		dryRun: f.dryRun, asJSON: f.asJSON, project: f.project, plan: f.planAt, from: f.from, cap: f.capFlag,
		refill: f.refill, only: f.only, waiting: f.waiting,
	})
}

type waveOptions struct {
	dryRun  bool
	asJSON  bool
	project string
	plan    string
	from    string
	cap     int
	refill  bool
	only    string
	waiting []string
}

// loopRoot is the workspace root the loop's files live at, resolved once per
// invocation through workspace/app's Root and handed to whatever reads them.
// Absolute, because a pass is told it and runs in another directory.
func loopRoot() (string, error) {
	return filepath.Abs(workspaceapp.Root())
}

// loopDeny is the loop's denylist at the workspace root, read by every wave
// and pass before anything launches. A list that could not be read or is not
// there refuses the launch with exit 4 (workloop.ErrDenylistUnread), because
// an empty list launches everywhere.
func loopDeny(root string) workloopadapter.DenyFile {
	return workloopadapter.DenyFile{Path: workloopdomain.LoopFile(root, workloopdomain.DenyFile)}
}

func runWave(ctx context.Context, stdout io.Writer, opts waveOptions) error {
	service, project, plan, err := prepareWave(ctx, opts)
	if err != nil {
		return err
	}

	var result workloop.Wave
	if opts.refill {
		result, err = waveRefill(ctx, service, project, plan, opts.from)
	} else {
		result, err = service.Run(ctx, opts.dryRun)
	}
	if errors.Is(err, workloop.ErrDenylistUnread) {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	if err != nil {
		return err
	}

	payload := wavePayloadOf(result, opts.dryRun)
	if opts.asJSON {
		return payload.result().WriteJSON(stdout)
	}
	renderWave(theme.NewWriter(stdout), theme.Default(theme.AppearanceFrom(ctx)), payload)
	// A failed agent is not a failed wave — it has a run record saying so and
	// the other lanes are unaffected — but a wave where every launch failed is
	// one nothing came of, and a schedule reading exit codes has to see that.
	if len(result.Started) > 0 && result.Failed() == len(result.Started) {
		return cli.NewExitError(exitCapabilityFailure,
			errors.New("every agent this wave started ended badly"))
	}
	return nil
}

// prepareWave is the wave runWave and --budget's dry run both decide: this
// machine's readings, the live boost and the configured floor, with the
// project and plan it resolved.
func prepareWave(ctx context.Context, opts waveOptions) (workloop.Service, string, string, error) {
	// Abs of "" is the working directory, --project's default.
	project, err := filepath.Abs(opts.project)
	if err != nil {
		return workloop.Service{}, "", "", cli.NewExitError(exitDependencyUnavailable, err)
	}
	root, err := loopRoot()
	if err != nil {
		return workloop.Service{}, "", "", cli.NewExitError(exitDependencyUnavailable, err)
	}
	plan := opts.plan
	if plan == "" {
		plan = workloopdomain.LoopFile(root, workloopdomain.LaunchFile)
	}

	service := waveService(project, root, plan, opts.from)
	service.Only, service.Waiting = opts.only, opts.waiting
	// The launcher is resolved only where one is needed, so a dry run neither
	// opens the run log nor refuses for want of one.
	if !opts.dryRun && !opts.refill {
		agents, err := waveAgents()
		if err != nil {
			return workloop.Service{}, "", "", cli.NewExitError(exitDependencyUnavailable, err)
		}
		service.Agents = agents
	}

	// A live boost is the number the wave runs at, read here so the wave and
	// the loop's report of it are one fact; --cap bounds whichever decided. One
	// instant answers both, so a boost ending between them cannot split them.
	state, err := pacingState().Read(ctx)
	if err != nil {
		return workloop.Service{}, "", "", cli.NewExitError(exitDependencyUnavailable, err)
	}
	now := time.Now()
	service.Boost, service.Ceiling = state.BoostAgents(now), opts.cap
	gate := state.GateAt(now)
	service.Gate = &gate
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return workloop.Service{}, "", "", cli.NewExitError(exitDependencyUnavailable, err)
	}
	service.Floor = cfg.Loop.QuotaFloor
	return service, project, plan, nil
}

// waveService is one wave over this machine's readings, launching nothing
// until a caller gives it Agents.
func waveService(project, root, plan, from string) workloop.Service {
	prs, sessions := waveReadings()
	return workloop.Service{
		PullRequests: prs,
		Sessions:     sessions,
		Root:         root,
		Deny:         loopDeny(root),
		Plan:         workloopadapter.PlanFile{Path: plan},
		Lanes:        workloopadapter.PlanLanes{Path: workloopdomain.LoopFile(root, workloopdomain.PlanFile)},
		Members:      workspaceMembers{root: root},
		Rotation:     storedSubscriptions{},
		Pace:         transcriptBurn{},
		Memory:       workloopadapter.MemInfo{},
		Tasks:        librarySavedTasks{},
		Operator:     os.Getenv(envAPIOperator),
		Worktrees:    workloopadapter.Worktrees{Root: root, From: from},
		Project:      project,
	}
}

// waveReadings answers what a stalled lane is resumed on: whether a pull
// request is open from its branch, and whether an agent is still in its trees.
// Both are the status board's own sources, so the wave and the board cannot
// disagree about either. A variable so a test can answer without GitHub.
var waveReadings = func() (workloop.PullRequests, workloop.Sessions) {
	return newOpenPullRequests(githubsource.New(githubToken())), treeSessions{}
}

// githubCredentialNames are the names a read-only GitHub token is resolved
// from, most specific first — see internal/platform/secrets. GH_TOKEN and
// GITHUB_TOKEN follow so a host that exports one for gh or CI works unchanged.
// The token reaches no stream, log or error.
var githubCredentialNames = []string{"CAPPY_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"}

// githubToken is the token the pull-request readings spend, or "" — which is
// the source being off, never a workspace with no pull requests. Where the
// worker's GitHub App is configured it is the App's, with an hour to live at
// most, so a holder outliving one asks again rather than keeping it.
func githubToken() string {
	if app := githubApp(); app != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		token, err := app.Token(ctx)
		if err != nil {
			slog.Warn("github: the worker's GitHub App minted no token", "err", err)
		}
		return token
	}
	token, err := secrets.Resolve(githubCredentialNames...)
	if err != nil {
		return ""
	}
	return token
}

// chainOrigin is the chain's Origin for the checkout at project: its GitHub
// coordinate read the way the board reads it, and the same token. A project
// that is no checkout is the workspace root a schedule installed without
// --project runs in, and there it fetches the launchable members it plans.
func chainOrigin(project, root string) workloopadapter.Origin {
	var owner, name string
	if remote := gogit.Origin(project); remote != nil {
		owner, name = remote.Owner, remote.Name
	}
	var opts []workloopadapter.OriginOption
	if _, err := os.Stat(filepath.Join(project, ".git")); errors.Is(err, fs.ErrNotExist) {
		opts = append(opts, workloopadapter.FetchingEach(launchableMembers{root: root}))
	}
	return workloopadapter.NewOrigin(project, owner, name, githubToken, opts...)
}

// workspaceMembers is the Members port over workspace/app's walk, crossing
// as the work loop's own value because contexts meet at application APIs and
// never at each other's types.
type workspaceMembers struct{ root string }

func (m workspaceMembers) Members(ctx context.Context) ([]workloopdomain.Repository, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	found, err := workspaceapp.Members(m.root)
	if err != nil {
		return nil, err
	}
	repos := make([]workloopdomain.Repository, 0, len(found))
	for _, member := range found {
		repos = append(repos, workloopdomain.Repository{Name: member.Name, Checkout: member.Path})
	}
	return repos, nil
}

// launchableMembers is the workspace walk minus what LOOP-DENY names: the
// repositories a lane may name, so the ones a plan is built on.
type launchableMembers struct{ root string }

func (m launchableMembers) Members(ctx context.Context) ([]workloopdomain.Repository, error) {
	deny, err := loopDeny(m.root).Denylist(ctx)
	if err != nil {
		return nil, err
	}
	found, err := workspaceMembers(m).Members(ctx)
	if err != nil {
		return nil, err
	}
	var members []workloopdomain.Repository
	for _, repo := range found {
		if deny.Refusal(repo.Name) == nil {
			members = append(members, repo)
		}
	}
	return members, nil
}

// openPullRequests is the PullRequests port over the board's GitHub reading,
// each repository's page read at most once per wave pass, a failed read
// included: a refill asks about every item and tree, and asking GitHub each
// time spent the GraphQL quota the board and agents' gh share. waveService
// builds one per pass, so nothing is remembered across passes; a cache file
// shared by passes was rejected, a stale page hiding a fresh merge.
type openPullRequests struct {
	source githubsource.Source
	mu     sync.Mutex
	pages  map[workspacedomain.Remote]pullRequestPage
}

// pullRequestPage is one remote's reading: its pull requests, or why there
// are none to read.
type pullRequestPage struct {
	prs []workspacedomain.PullRequest
	err error
}

func newOpenPullRequests(source githubsource.Source) *openPullRequests {
	return &openPullRequests{source: source, pages: map[workspacedomain.Remote]pullRequestPage{}}
}

func (p *openPullRequests) Open(ctx context.Context, tree workloopdomain.Tree, branch string) (string, error) {
	return p.find(ctx, tree.Repo, branch, workspacedomain.PROpen)
}

// Merged reads the same page, the repository's most recently updated pull
// requests, which a merge of the last waves is among.
func (p *openPullRequests) Merged(ctx context.Context, repo workloopdomain.Repository, branch string) (string, error) {
	return p.find(ctx, repo, branch, workspacedomain.PRMerged)
}

// find is the URL of repo's pull request from branch in state, or "" where
// its page holds none.
func (p *openPullRequests) find(ctx context.Context, repo workloopdomain.Repository, branch string, state workspacedomain.PRState) (string, error) {
	remote := gogit.Origin(repo.Checkout)
	if remote == nil {
		return "", fmt.Errorf("origin of %s names no GitHub repository", repo.Name)
	}
	page := p.page(ctx, *remote)
	if page.err != nil {
		return "", page.err
	}
	for _, pr := range page.prs {
		if pr.HeadRef == branch && pr.State == state {
			return pr.URL, nil
		}
	}
	return "", nil
}

// page is remote's reading, asked of GitHub on the pass's first call alone.
func (p *openPullRequests) page(ctx context.Context, remote workspacedomain.Remote) pullRequestPage {
	p.mu.Lock()
	defer p.mu.Unlock()
	page, read := p.pages[remote]
	if !read {
		var found map[string][]workspacedomain.PullRequest
		found, page.err = p.source.PullRequests(ctx, []workspacedomain.Remote{remote})
		for _, prs := range found {
			page.prs = append(page.prs, prs...)
		}
		p.pages[remote] = page
	}
	return page
}

// treeSessions is the Sessions port over the board's session reading, taken
// under every profile directory a launch runs under — burnRoots' rule — since
// a lane's agent keeps its registry in the rotation member that paid for it.
type treeSessions struct{}

// agentSessions is the board's session reading under every profile directory
// burnRoots names, which is the one place a caller chooses them. The repos
// tab, the sessions tab's running half, a resume's session location, the
// questions tab's liveness and the wave's treeSessions all take this one
// reading.
func agentSessions(home string) agentsession.Source {
	return agentsession.New(home,
		agentsession.WithClaudeRoots(burnRoots(os.Getenv)...),
		agentsession.WithCodexHome(os.Getenv("CODEX_HOME")))
}

func (treeSessions) Occupancy(ctx context.Context, dir string) (workloopdomain.Occupancy, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return workloopdomain.Unmeasured, err
	}
	found, err := agentSessions(home).Sessions(ctx, []string{dir})
	if err != nil {
		return workloopdomain.Unmeasured, err
	}
	occupancy := workloopdomain.Vacant
	for _, session := range found[dir] {
		switch session.Live {
		case workspacedomain.LivenessRunning:
			return workloopdomain.Occupied, nil
		case workspacedomain.LivenessUnknown:
			occupancy = workloopdomain.Unmeasured
		}
	}
	return occupancy, nil
}

// storedSubscriptions is the Rotation port over the readings `quota` already
// draws. It reuses subscriptionQuotaRows rather than measuring again,
// so the number a wave is capped at and the number an operator reads on the
// board cannot disagree.
//
// rows is a reading the caller already holds, as a board read does; nil reads afresh.
type storedSubscriptions struct {
	rows func(context.Context) []subscriptionQuota
}

func (s storedSubscriptions) Subscriptions(ctx context.Context) ([]workloopdomain.Subscription, error) {
	read := s.rows
	if read == nil {
		read = subscriptionQuotaRows
	}
	rows := read(ctx)
	subs := make([]workloopdomain.Subscription, 0, len(rows))
	for _, row := range rows {
		// An unreadable quota is not a spent one, and that rule lives here as
		// well as in agentrun: a row whose reading failed crosses as usable,
		// because parking it would narrow a wave on strictly less evidence
		// than launching anyway.
		sub := workloopdomain.Subscription{
			Name:    row.Name,
			Account: row.Account,
			Spent:   row.out(),
			Owned:   row.Owner != "",
		}
		switch {
		case row.out():
			// Skipped — spent, spend-capped or seatless — is no session left,
			// which is how a rotation out throughout reaches the wave's floor.
			sub.SessionKnown = true
		case row.Err == nil:
			sub.SessionKnown, sub.SessionLeft = sessionLeft(row.Quota)
		}
		subs = append(subs, sub)
	}
	return subs, nil
}

// sessionLeft is the share of a reading's 5-hour window still unspent — the
// most-spent one, where a vendor states more than one — and false where the
// reading stated none.
func sessionLeft(q agentrundomain.Quota) (bool, float64) {
	used, found := 0.0, false
	for _, w := range q.Windows {
		if w.Kind == agentrundomain.QuotaSession && (!found || w.Utilization > used) {
			used, found = w.Utilization, true
		}
	}
	return found, min(max(1-used, 0), 1)
}

// transcriptBurn is the Pace port over the same reading the quota board's
// fourth block draws, through the burn sources a caller keeps.
type transcriptBurn struct{ kept *burnSources }

func (t transcriptBurn) Burn(ctx context.Context) (workloopdomain.Burn, error) {
	return heldBurn{burnRowsFrom(ctx, os.Getenv, t.kept)}.Burn(ctx)
}

// heldBurn is the Pace port over a burn already read, so one board read
// counts the transcripts once however many of its readings pace by them.
type heldBurn struct{ reading burnReading }

func (b heldBurn) Burn(context.Context) (workloopdomain.Burn, error) {
	if !b.reading.known() {
		return workloopdomain.Burn{}, nil
	}
	return workloopdomain.Burn{Known: true, Ratio: b.reading.Burn.Ratio}, nil
}

// agentLauncher is the Agents port over agentrun's Service.Launch, and the one
// thing it adds is waiting.
//
// Launch returns as soon as the process has started and reports the exit
// through OnDone, which is what a chat surface wants; the work loop wants the
// opposite, because one launch writes one run at the moment it ends and a
// process that exited while its agents ran would owe records it never wrote.
//
// stdout and stderr are nil for a wave and the command's own for a pass, which
// is the one place the two callers differ. A wave of concurrent agents
// interleaved onto one terminal is several transcripts nobody can read apart,
// and what says how a lane went is its run record; a pass is one agent whose
// output is the launchd job's log, and discarding it would leave a failed
// audit with nothing to read but an exit code.
type agentLauncher struct {
	service        agentrun.Service
	stdout, stderr io.Writer
}

func waveAgents() (workloop.Agents, error) {
	service, err := agentService()
	if err != nil {
		return nil, err
	}
	return agentLauncher{service: service}, nil
}

func (l agentLauncher) Run(ctx context.Context, launch workloop.Launch) error {
	done := make(chan error, 1)
	err := l.service.Launch(ctx, agentrun.SessionRequest{
		Agent:        loopHarness,
		About:        launch.About,
		Repositories: launch.Repositories,
		Prompt:       launch.Prompt,
		WorkDir:      launch.WorkDir,
		Model:        loopModel,
		Tools:        launch.Tools,
		Mode:         launch.PermissionMode,
		// A lane is billed to its task's owner (workloop's Launch.Owner);
		// every pass, and a lane nobody can be resolved for, to no one.
		Owner:  launch.Owner,
		Stdout: l.stdout,
		Stderr: l.stderr,
		// A lane's closing question has a reader — the tasks tab's first section — so the
		// agent is told how to ask one, and agentrun records it; a pass is
		// told nothing and records nothing (workloop's Launch.MayAsk). A lane
		// that ends on a question is not done: its pull request stays open,
		// and the integrator's NOTIFY line for it names the question
		// (.claude/agents/work-integrator.md). The run's PromptHash stays the
		// plan's request, since agentrun hashes Prompt before appending.
		MayAsk:  launch.MayAsk,
		Trigger: string(launch.Trigger),
		OnDone:  func(err error) { done <- err },
	})
	if err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		// The launch's own run is still written — agentrun records under a
		// context cancellation does not reach — so an interrupted wave leaves
		// the launches somebody stopped in the log rather than out of it.
		return ctx.Err()
	}
}

// renderWave draws the same projection --json writes, so the two cannot disagree.
func renderWave(out io.Writer, palette theme.Profile, wave waveResult) {
	cli.Writef(out, "%s\n", palette.Heading.Render(fmt.Sprintf("%d agent(s): %s", wave.Agents, wave.Reason)))
	for _, started := range wave.Started {
		line := fmt.Sprintf("%s  %s  %s  [%s]", wave.verb(), started.Branch, started.Lane, strings.Join(started.Repositories, ", "))
		if started.Resumed {
			line += "  resumed"
		}
		switch {
		case started.Error != "":
			cli.Writef(out, "%s\n", palette.Warn.Render(line+": "+started.Error))
		default:
			cli.Writef(out, "%s\n", palette.Added.Render(line))
		}
	}
	for _, skipped := range wave.Skipped {
		cli.Writef(out, "%s\n", palette.Muted.Render("skipped  "+skipped.Branch+": "+skipped.Reason))
	}
	for _, note := range wave.Notes {
		cli.Writef(out, "%s\n", palette.Muted.Render("note  "+note))
	}
}

// waveResult is the envelope half. The capacity is carried whether or not
// anything started, because that number is what the loop's pacing reads and a
// wave with nothing to do still answers it.
type waveResult struct {
	Agents int    `json:"agents"`
	Reason string `json:"reason"`
	DryRun bool   `json:"dryRun"`
	// StartedCount is len(Started), carried as a scalar for a reader with no
	// JSON parser.
	StartedCount int          `json:"startedCount"`
	Started      []waveLaunch `json:"started"`
	Skipped      []waveSkip   `json:"skipped"`
	Notes        []string     `json:"notes,omitempty"`
}

type waveLaunch struct {
	Branch string `json:"branch"`
	Lane   string `json:"lane"`
	// Repositories is the lane's set as the wave resolved it, dry run or not,
	// so a pacing read says where a wave would work and not only how wide.
	Repositories []string `json:"repositories"`
	WorkDir      string   `json:"workDir,omitempty"`
	// Resumed is a launch in the trees an earlier wave left for the lane.
	Resumed bool `json:"resumed,omitempty"`
	// Error is the agent's own exit error. It is carried rather than reduced to
	// a boolean because a wave where one lane failed and three did not is the
	// ordinary case, and which one failed is the whole of what a reader needs.
	Error string `json:"error,omitempty"`
}

type waveSkip struct {
	Branch string `json:"branch"`
	Lane   string `json:"lane"`
	Reason string `json:"reason"`
}

func wavePayloadOf(wave workloop.Wave, dryRun bool) waveResult {
	result := waveResult{
		Agents:  wave.Capacity.Agents,
		Reason:  wave.Capacity.Reason,
		DryRun:  dryRun,
		Started: make([]waveLaunch, 0, len(wave.Started)),
		Skipped: make([]waveSkip, 0, len(wave.Skipped)),
		Notes:   wave.Notes,
	}
	result.StartedCount = len(wave.Started)
	for _, started := range wave.Started {
		launch := waveLaunch{
			Branch: started.Item.Branch, Lane: started.Item.Lane, WorkDir: started.WorkDir, Resumed: started.Resumed,
			Repositories: make([]string, 0, len(started.Scope)),
		}
		for _, repo := range started.Scope {
			launch.Repositories = append(launch.Repositories, repo.Name)
		}
		if started.Err != nil {
			launch.Error = started.Err.Error()
		}
		result.Started = append(result.Started, launch)
	}
	for _, skipped := range wave.Skipped {
		result.Skipped = append(result.Skipped, waveSkip{
			Branch: skipped.Item.Branch, Lane: skipped.Item.Lane, Reason: skipped.Reason,
		})
	}
	return result
}

func (w waveResult) result() console.Result {
	status := console.StatusOK
	parts := []string{fmt.Sprintf("%s %d of %d agent(s)", w.verb(), len(w.Started), w.Agents)}
	// Partial where something the plan named did not start. A skip is an
	// outcome and not a failure — an item at capacity waits for the next pass —
	// but a consumer that read a wave as complete would stop asking.
	if failed := w.failed(); failed > 0 {
		status = console.StatusPartial
		parts = append(parts, fmt.Sprintf("%d ended badly", failed))
	}
	if len(w.Skipped) > 0 {
		status = console.StatusPartial
		parts = append(parts, fmt.Sprintf("%d item(s) waiting", len(w.Skipped)))
	}
	return console.Result{
		Operation: "loop-start-batch",
		Status:    status,
		Summary:   strings.Join(parts, "; "),
		Data:      w,
	}
}

func (w waveResult) failed() int {
	failed := 0
	for _, started := range w.Started {
		if started.Error != "" {
			failed++
		}
	}
	return failed
}

func (w waveResult) verb() string {
	if w.DryRun {
		return "would start"
	}
	return "started"
}
