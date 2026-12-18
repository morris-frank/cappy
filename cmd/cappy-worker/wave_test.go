package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	workloop "github.com/morris-frank/cappy/internal/workloop/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	githubsource "github.com/morris-frank/cappy/internal/workspace/adapter/github"
)

// A wave pass asks about every item, and each answer is the same repository's
// page: it is read once, and a refused read once too, an error to every asker.
func TestOneWavePassReadsARepositorysPullRequestsOnce(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"read", http.StatusOK, `{"data":{"r0":{"pullRequests":{"nodes":[{"url":"https://github.com/morris-frank/cappy/pull/1","state":"MERGED","headRefName":"wave/a"}]}}}}`},
		{"refused", http.StatusBadGateway, ``},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asked atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				asked.Add(1)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			dir := gitRepo(t, t.TempDir(), "main")
			if out, err := exec.CommandContext(t.Context(), "git", "-C", dir, "remote", "add", "origin", "https://github.com/morris-frank/cappy.git").CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			repo := workloopdomain.Repository{Name: "morris-frank/cappy", Checkout: dir}
			prs := newOpenPullRequests(githubsource.New("token", githubsource.WithEndpoint(srv.URL)))
			failed := tc.status != http.StatusOK

			for _, branch := range []string{"wave/a", "wave/b", "wave/c"} {
				url, err := prs.Merged(context.Background(), repo, branch)
				if (err != nil) != failed {
					t.Fatalf("Merged(%s) = %q, %v", branch, url, err)
				}
				if !failed && (url != "") != (branch == "wave/a") {
					t.Errorf("Merged(%s) = %q", branch, url)
				}
				if _, err := prs.Open(context.Background(), workloopdomain.Tree{Repo: repo}, branch); (err != nil) != failed {
					t.Fatalf("Open(%s): %v", branch, err)
				}
			}
			if got := asked.Load(); got != 1 {
				t.Errorf("GitHub was asked %d times in one pass, want 1", got)
			}
		})
	}
}

// waveProject is a checkout discovered under a workspace root, and a plan at
// that root whose lanes A and B are scoped to it, which is the whole of what a
// wave needs to be run against. The plan is written there alone, so a wave
// that read LAUNCH from the checkout would start nothing.
func waveProject(t *testing.T, plan string) string {
	t.Helper()
	root := loopWorkspace(t, "")
	dir := gitRepo(t, filepath.Join(root, "morris-frank", "cappy"), "main")
	writeLoopFile(t, root, workloopdomain.PlanFile,
		"## Lane A — one [morris-frank/cappy] (`internal/**`)\n## Lane B — two [morris-frank/cappy] (`cmd/**`)\n")
	writeLoopFile(t, root, workloopdomain.LaunchFile, plan)
	return dir
}

// gitRepo is a repository at dir with one commit on branch.
func gitRepo(t *testing.T, dir, branch string) string {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q", "-b", branch, dir},
		{"-C", dir, "config", "user.email", "test@example.com"},
		{"-C", dir, "config", "user.name", "test"},
		{"-C", dir, "commit", "-q", "--allow-empty", "-m", "first"},
	} {
		if out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}

func writeLoopFile(t *testing.T, root, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// loopWorkspace is a workspace root holding the loop's denylist, which every
// wave and pass reads before launching.
func loopWorkspace(t *testing.T, deny string) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("CAPPY_WORKSPACE_ROOT", root)
	if err := os.WriteFile(filepath.Join(root, workloopdomain.DenyFile), []byte(deny), 0o600); err != nil {
		t.Fatalf("write denylist: %v", err)
	}
	return root
}

// The denylist is read at the workspace root Root resolves, and a lane whose
// set names a repository it denies starts nothing; a list that is not there is
// exit 4, never an empty list.
func TestExecute_Wave_TheDenylistAtTheWorkspaceRootRefusesALaneNamingARepositoryItDenies(t *testing.T) {
	dataRoot(t, "")
	root := loopWorkspace(t, "acme/terraform\n")
	gitRepo(t, filepath.Join(root, "acme", "terraform"), "main")
	writeLoopFile(t, root, workloopdomain.PlanFile, "## Lane A — infra [acme/terraform]\n")
	writeLoopFile(t, root, workloopdomain.LaunchFile, "feat/one\tA\tdo it\n")

	var stdout, stderr bytes.Buffer
	code := execute([]string{"loop", "start", "batch", "--from", "HEAD", "--dry-run"}, &stdout, &stderr)
	if code != exitOK || !strings.Contains(stdout.String(), workloopdomain.DenyFile) || strings.Contains(stdout.String(), "would start ") {
		t.Errorf("a denied lane: execute() = %d, stdout = %q; want the lane skipped naming %s", code, stdout.String(), workloopdomain.DenyFile)
	}

	if err := os.Remove(filepath.Join(root, workloopdomain.DenyFile)); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := execute([]string{"loop", "start", "batch", "--from", "HEAD", "--dry-run"}, &stdout, &stderr); code != exitDependencyUnavailable {
		t.Errorf("no denylist: execute() = %d, want %d; stderr = %s", code, exitDependencyUnavailable, stderr.String())
	}
}

// A lane over two repositories is one launch: a worktree in each, cut in the
// workspace fence off that repository's own default branch, the agent started
// in the fence holding both, and the launch's one run carrying both refs.
func TestExecute_Wave_ALaneOverTwoRepositoriesCutsATreeInEachAndRecordsBoth(t *testing.T) {
	store := dataRoot(t, "")
	root := loopWorkspace(t, "")
	for name, branch := range map[string]string{"mario": "main", "platform": "trunk"} {
		origin := gitRepo(t, filepath.Join(t.TempDir(), name), branch)
		if out, err := exec.CommandContext(t.Context(), "git", "clone", "-q", origin,
			filepath.Join(root, "acme", name)).CombinedOutput(); err != nil {
			t.Fatalf("git clone: %v: %s", err, out)
		}
	}
	writeLoopFile(t, root, workloopdomain.PlanFile, "## Lane X — both [acme/mario, acme/platform] (`**`)\n")
	writeLoopFile(t, root, workloopdomain.LaunchFile, "feat/both\tX\tdo both\n")
	starter := &fakeStarter{}
	withFakeAgent(t, starter)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "start", "batch"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	lane := filepath.Join(root, "fences", "feat-both")
	if starter.workDir != lane {
		t.Errorf("ran in %q, want the fence %q holding both trees", starter.workDir, lane)
	}
	for _, repo := range []string{"mario", "platform"} {
		tree := filepath.Join(lane, "acme", repo)
		out, err := exec.CommandContext(t.Context(), "git", "-C", tree, "branch", "--show-current").Output()
		if err != nil || strings.TrimSpace(string(out)) != "feat/both" {
			t.Errorf("%s: branch = %q, %v; want the lane's branch", tree, out, err)
		}
	}
	env := clitest.ReadOnlyRun(t, store)
	if len(env.GitRefs) != 2 {
		t.Fatalf("gitRefs = %+v, want one per repository in the lane's set", env.GitRefs)
	}
}

// Every agent a wave starts goes through agentrun's Service.Launch, which is
// the whole point of the verb: `.claude/work-loop.sh` shelled `claude -p`
// itself and the run log held none of it. One launch, one run — and the argv
// carries the model and the allowlist, which the claude binding could not
// express at all until this change.
func TestExecute_Wave_LaunchesThroughAgentrunAndWritesOneRunPerLaunch(t *testing.T) {
	store := dataRoot(t, "")
	waveProject(t, "feat/one\tA\tdo the first thing\n")
	starter := &fakeStarter{}
	withFakeAgent(t, starter)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "start", "batch", "--from", "HEAD"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}

	if len(starter.argv) == 0 {
		t.Fatal("nothing was launched")
	}
	// `-p` rather than an interactive session, the model the loop asks for by
	// name, and the allowlist it was written for. An agent launched without
	// `-p` waits for a keypress nobody is there to make.
	for _, want := range []string{"-p", "--model", "opus", "--allowedTools=" + workloopdomain.ImplementingTools} {
		if !slices.Contains(starter.argv, want) {
			t.Errorf("argv = %q, want it to carry %q", starter.argv, want)
		}
	}
	if prompt := starter.prompt; !strings.Contains(prompt, "do the first thing") {
		t.Errorf("the agent was handed %q, want the plan's request", prompt)
	}
	// And it runs in the worktree cut for it inside the fence, never the
	// shared checkout.
	tree := filepath.Join(os.Getenv("CAPPY_WORKSPACE_ROOT"), "fences", "feat-one", "morris-frank", "cappy")
	if starter.workDir != tree {
		t.Errorf("ran in %q, want the worktree %q", starter.workDir, tree)
	}
	if _, err := os.Stat(tree); err != nil {
		t.Errorf("no worktree at %s: %v", tree, err)
	}

	env := clitest.ReadOnlyRun(t, store)
	if env.Tool != agentrun.ToolAgentLaunch {
		t.Errorf("Tool = %q, want %q", env.Tool, agentrun.ToolAgentLaunch)
	}
}

// A lane has a reader now — the tasks tab's questions — so it is told how to ask, and
// the question it ends on is one open agentrun question rather than words in
// a transcript nobody reads.
func TestExecute_Wave_ALaneIsToldHowToAskAndItsQuestionLandsOpen(t *testing.T) {
	store := dataRoot(t, "")
	waveProject(t, "feat/one\tA\tdo the first thing\n")
	starter := &fakeStarter{said: "Half of it is done.\n\nQUESTION: Should the cache live in the bucket?\n1. yes\n2. no\nEND QUESTION\n"}
	withFakeAgent(t, starter)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "start", "batch", "--from", "HEAD"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}

	if len(starter.argv) == 0 {
		t.Fatal("nothing was launched")
	}
	if prompt := starter.prompt; !strings.Contains(prompt, agentrun.AskInstruction) {
		t.Errorf("the agent was handed %q, want it told how to ask", prompt)
	}
	// The run still joins the plan's request, not the instruction after it.
	if env := clitest.ReadOnlyRun(t, store); strings.Contains(env.Invocation.Summary, "QUESTION:") {
		t.Errorf("summary = %q, want the request alone", env.Invocation.Summary)
	}

	open, err := newBoardQuestions(store, nil, nil).OpenQuestions(t.Context())
	if err != nil {
		t.Fatalf("OpenQuestions: %v", err)
	}
	if len(open) != 1 {
		t.Fatalf("open questions = %+v, want exactly one", open)
	}
	if open[0].Text != "Should the cache live in the bucket?" || len(open[0].Options) != 2 {
		t.Errorf("question = %+v, want the lane's own, with its two options", open[0])
	}
	tree := filepath.Join(os.Getenv("CAPPY_WORKSPACE_ROOT"), "fences", "feat-one", "morris-frank", "cappy")
	if got := agentrun.ScopeOf(os.Getenv("CAPPY_WORKSPACE_ROOT"), tree); open[0].Scope != got {
		t.Errorf("scope = %q, want the lane's worktree %q", open[0].Scope, got)
	}
}

// The dry run is what the loop's pacing step reads, and a step that cut
// worktrees to answer "how wide would a wave be" would leave a checkout per
// question asked.
func TestExecute_Wave_ADryRunAnswersTheCapAndCutsAndLaunchesNothing(t *testing.T) {
	store := dataRoot(t, "")
	project := waveProject(t, "feat/one\tA\tdo it\nfeat/two\tB\tdo the other\n")
	starter := &fakeStarter{}
	withFakeAgent(t, starter)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "start", "batch", "--project", project, "--from", "HEAD", "--dry-run", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}

	var envelope struct {
		Operation string `json:"operation"`
		Data      struct {
			Agents       int  `json:"agents"`
			DryRun       bool `json:"dryRun"`
			StartedCount int  `json:"startedCount"`
			Started      []struct {
				Branch string `json:"branch"`
			} `json:"started"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("unmarshal %s: %v", stdout.String(), err)
	}
	if envelope.Operation != "loop-start-batch" || !envelope.Data.DryRun {
		t.Fatalf("envelope = %+v, want the wave operation reported as a dry run", envelope)
	}
	// No subscription readings on a test machine, so the cap is the
	// workstation default and the second item fits under it.
	if envelope.Data.Agents != 2 || len(envelope.Data.Started) != 2 || envelope.Data.StartedCount != 2 {
		t.Fatalf("agents = %d with %d started", envelope.Data.Agents, len(envelope.Data.Started))
	}

	if len(starter.argv) != 0 {
		t.Errorf("a dry run launched %q", starter.argv)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("CAPPY_WORKSPACE_ROOT"), "fences")); !os.IsNotExist(err) {
		t.Errorf("a dry run cut a worktree: %v", err)
	}
	if runs := clitest.ReadRuns(t, store); len(runs) != 0 {
		t.Errorf("a dry run wrote %d run records", len(runs))
	}
}

// A loop that has never planned has no LAUNCH, and a pass that decided nothing
// should start writes an empty one. Neither is a failure, and neither may
// launch anything.
func TestExecute_Wave_NoPlanIsAQuietPassAndNotAFailure(t *testing.T) {
	dataRoot(t, "")
	project := waveProject(t, "")
	starter := &fakeStarter{}
	withFakeAgent(t, starter)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "start", "batch", "--project", project, "--from", "HEAD"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	if len(starter.argv) != 0 {
		t.Errorf("an empty plan launched %q", starter.argv)
	}
}

// The boost is the operator saying "spend harder", and it must not be able to
// say "spend an account that has nothing left" — so it bounds the readings
// rather than replacing them.
func TestExecute_Wave_TheInvocationsCapIsACeilingAndNotANumber(t *testing.T) {
	dataRoot(t, "")
	project := waveProject(t, "feat/one\tA\tdo it\nfeat/two\tB\tdo the other\n")
	withFakeAgent(t, &fakeStarter{})

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "start", "batch", "--project", project, "--from", "HEAD", "--dry-run", "--json", "--cap", "1"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	var envelope struct {
		Data struct {
			Agents int    `json:"agents"`
			Reason string `json:"reason"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if envelope.Data.Agents != 1 {
		t.Fatalf("agents = %d, want the invocation's ceiling", envelope.Data.Agents)
	}
	if !strings.Contains(envelope.Data.Reason, "bounded to 1") {
		t.Errorf("reason = %q, want the ceiling named — an operator has to be able to tell a busy machine from a bound they set", envelope.Data.Reason)
	}

	// And a ceiling above the readings changes nothing: a wave cannot be made
	// wider than the accounts paying for it.
	stdout.Reset()
	if code := execute([]string{"loop", "start", "batch", "--project", project, "--from", "HEAD", "--dry-run", "--json", "--cap", "8"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d", code, exitOK)
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if envelope.Data.Agents != 2 {
		t.Fatalf("agents = %d, want the readings' answer rather than the ceiling", envelope.Data.Agents)
	}
}

// The help says where the plan is when nobody passes --plan, and nothing ever
// exercised that: `.claude/work-loop.sh` used to pass it explicitly, so the
// flag documented `<project>/.claude/LAUNCH` while the command read `LAUNCH`
// at the checkout root for as long as the verb has existed. The test reads the
// documented path out of the usage string rather than repeating it, so a
// default that is written down and a default that is resolved cannot part
// company — the same shape every path flag the loop grows will have.
func TestExecute_Wave_TheDocumentedPlanDefaultIsTheOneItResolves(t *testing.T) {
	usage := newWaveCmd().Flags().Lookup("plan").Usage
	_, documented, ok := strings.Cut(usage, "(default: $CAPPY_WORKSPACE_ROOT/")
	if !ok {
		t.Fatalf("the --plan usage %q no longer names its default relative to the workspace root", usage)
	}
	documented = strings.TrimSuffix(documented, ")")

	dataRoot(t, "")
	project := waveProject(t, "")
	// Only the documented path holds a plan; the plan waveProject wrote is
	// emptied, so reading anywhere else is a wave that starts nothing.
	plan := filepath.Join(os.Getenv("CAPPY_WORKSPACE_ROOT"), documented)
	if err := os.MkdirAll(filepath.Dir(plan), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(plan, []byte("feat/one\tA\tdo it\n"), 0o600); err != nil {
		t.Fatalf("write plan: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "start", "batch", "--project", project, "--from", "HEAD", "--dry-run", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	var envelope struct {
		Data struct {
			StartedCount int `json:"startedCount"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("unmarshal %s: %v", stdout.String(), err)
	}
	if envelope.Data.StartedCount != 1 {
		t.Errorf("a bare invocation read no plan at %s, which is where --help says it is", plan)
	}
}

// fakeLaneReadings answers the two readings a stalled lane is resumed on.
type fakeLaneReadings struct {
	pr        string
	occupancy workloopdomain.Occupancy
}

func (f fakeLaneReadings) Open(context.Context, workloopdomain.Tree, string) (string, error) {
	return f.pr, nil
}

func (fakeLaneReadings) Merged(context.Context, workloopdomain.Repository, string) (string, error) {
	return "", nil
}

func (f fakeLaneReadings) Occupancy(context.Context, string) (workloopdomain.Occupancy, error) {
	return f.occupancy, nil
}

func withLaneReadings(t *testing.T, readings fakeLaneReadings) {
	t.Helper()
	original := waveReadings
	waveReadings = func() (workloop.PullRequests, workloop.Sessions) { return readings, readings }
	t.Cleanup(func() { waveReadings = original })
}

// A lane an earlier wave cut and nobody finished is resumed in the tree it
// left — the uncommitted work still there, the agent told it is its own — and
// the launch writes its one run with the tree's ref. The same lane with a pull
// request open is skipped and said, and launches nothing.
func TestExecute_Wave_AStalledLaneIsResumedInItsFencedTreeAndOneWithAnOpenPullRequestIsNot(t *testing.T) {
	store := dataRoot(t, "")
	checkout := waveProject(t, "feat/one\tA\tdo the first thing\n")
	tree := filepath.Join(os.Getenv("CAPPY_WORKSPACE_ROOT"), "fences", "feat-one", "morris-frank", "cappy")
	if out, err := exec.CommandContext(t.Context(), "git", "-C", checkout,
		"worktree", "add", "-q", "-b", "feat/one", tree, "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v: %s", err, out)
	}
	work := filepath.Join(tree, "half-done.go")
	if err := os.WriteFile(work, []byte("package half\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	withLaneReadings(t, fakeLaneReadings{pr: "https://github.com/morris-frank/cappy/pull/9", occupancy: workloopdomain.Vacant})
	starter := &fakeStarter{}
	withFakeAgent(t, starter)
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "start", "batch", "--from", "HEAD"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("open pull request: execute() = %d; stderr = %s", code, stderr.String())
	}
	if len(starter.argv) != 0 || !strings.Contains(stdout.String(), "open pull request") {
		t.Fatalf("open pull request: launched %q, stdout = %q; want a skip saying why", starter.argv, stdout.String())
	}

	withLaneReadings(t, fakeLaneReadings{occupancy: workloopdomain.Vacant})
	stdout.Reset()
	if code := execute([]string{"loop", "start", "batch", "--from", "HEAD"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("stalled: execute() = %d; stderr = %s", code, stderr.String())
	}
	if starter.workDir != tree {
		t.Errorf("ran in %q, want the fenced tree %q it left", starter.workDir, tree)
	}
	if len(starter.argv) == 0 || !strings.Contains(starter.prompt, "yours to keep") {
		t.Errorf("argv = %q, want the prompt to hand the agent its own work", starter.argv)
	}
	if _, err := os.Stat(work); err != nil {
		t.Errorf("the uncommitted work is gone: %v", err)
	}
	env := clitest.ReadOnlyRun(t, store)
	if len(env.GitRefs) != 1 {
		t.Errorf("gitRefs = %+v, want one per repository in the lane's set", env.GitRefs)
	}
}

// The floor reads the 5-hour window and nothing else: a weekly window nearer
// its limit is Spent's business, and a reading with no session window is no
// reading of the floor at all.
func TestTheFloorReadsTheMostSpentSessionWindowOnly(t *testing.T) {
	q := agentrundomain.Quota{Windows: []agentrundomain.QuotaWindow{
		{Kind: agentrundomain.QuotaSession, Utilization: 0.4},
		{Kind: agentrundomain.QuotaSession, Utilization: 0.9},
		{Kind: agentrundomain.QuotaWeekly, Utilization: 0.95},
	}}
	if known, left := sessionLeft(q); !known || left < 0.099 || left > 0.101 {
		t.Fatalf("sessionLeft = %v, %v; want the most-spent session window's 10%%", known, left)
	}
	weekly := agentrundomain.Quota{Windows: []agentrundomain.QuotaWindow{{Kind: agentrundomain.QuotaWeekly}}}
	if known, _ := sessionLeft(weekly); known {
		t.Fatal("a reading with no session window read the floor")
	}
}

// A wave's envelope is partial where an agent ended badly or an item waits,
// and its summary names each, failures before waits.
func TestAWavesResultIsPartialWhereAnAgentFailedOrAnItemWaits(t *testing.T) {
	for _, tc := range []struct {
		name    string
		wave    waveResult
		status  string
		summary string
	}{
		{"clean", waveResult{Agents: 2, Started: []waveLaunch{{}}}, "ok", "started 1 of 2 agent(s)"},
		{"dry run", waveResult{Agents: 1, DryRun: true}, "ok", "would start 0 of 1 agent(s)"},
		{
			"failed and waiting",
			waveResult{Agents: 2, Started: []waveLaunch{{Error: "exit 1"}, {}}, Skipped: []waveSkip{{}}},
			"partial", "started 2 of 2 agent(s); 1 ended badly; 1 item(s) waiting",
		},
		{"waiting", waveResult{Agents: 0, Skipped: []waveSkip{{}, {}}}, "partial", "started 0 of 0 agent(s); 2 item(s) waiting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.wave.result()
			if string(got.Status) != tc.status || got.Summary != tc.summary {
				t.Fatalf("result = %q, %q; want %q, %q", got.Status, got.Summary, tc.status, tc.summary)
			}
		})
	}
}

// The wave's modes are one at a time and two flags only qualify another, each
// refused with exit 2 in its own words before anything is read or started.
func TestWaveRefusesConflictingModesAndOrphanedFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--dry-run", "--budget"}, "are one at a time"},
		{[]string{"--pacing", "--chain"}, "are one at a time"},
		{[]string{"--reason", "deploy"}, "wave: --reason is --hold's"},
		{[]string{"--detached"}, "wave: --detached is --chain's"},
	} {
		var stdout, stderr bytes.Buffer
		args := append([]string{"loop", "start", "batch", "--project", t.TempDir()}, tc.args...)
		if code := execute(args, &stdout, &stderr); code != exitInvalidInvocation {
			t.Errorf("%v: execute() = %d, want %d; stderr = %s", tc.args, code, exitInvalidInvocation, stderr.String())
		}
		if !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("%v: stderr = %q, want it to contain %q", tc.args, stderr.String(), tc.want)
		}
		if stdout.Len() != 0 {
			t.Errorf("%v: stdout = %q, want nothing", tc.args, stdout.String())
		}
	}
}
