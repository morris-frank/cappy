package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v6"
	gitconfig "github.com/go-git/go-git/v6/config"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	workloopadapter "github.com/morris-frank/cappy/internal/workloop/adapter"
	workloop "github.com/morris-frank/cappy/internal/workloop/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
)

// What every scheduled job and every chained step runs is resolved against the
// real tree, flags and all: TASKS#80 was three scheduled passes dying on
// `unknown command "pass"`, and a flag renamed here and not there would be the
// same failure one word later.
func TestEveryStepTheLoopRunsIsAnInvocationTheTreeAccepts(t *testing.T) {
	// drift and compact are the host timers' (Acme/terraform stacks/core/worker).
	steps := []string{string(workloopdomain.StepPlan), string(workloopdomain.StepWork), string(workloopdomain.StepIntegrate), "drift", "compact"}
	for _, step := range steps {
		args := workloopadapter.StepArgs(step, t.TempDir(), workloopdomain.TriggerChain)
		if len(args) == 0 {
			t.Errorf("step %q has no arguments", step)
			continue
		}
		root := newRootCmd()
		cmd, rest, err := root.Find(args)
		if err != nil || cmd == root {
			t.Errorf("step %q runs `cappy-worker %s`, which the tree does not answer: %v", step, strings.Join(args, " "), err)
			continue
		}
		if err := cmd.ParseFlags(rest); err != nil {
			t.Errorf("step %q passes flags `%s` refuses: %v", step, cmd.CommandPath(), err)
		}
	}
}

// slackServer is chat.postMessage answering ok, keeping each body it was
// sent and the token it was sent with.
func slackServer(t *testing.T) (*httptest.Server, *[]map[string]string, *[]string) {
	t.Helper()
	var bodies []map[string]string
	var auths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		auths = append(auths, r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(server.Close)
	return server, &bodies, &auths
}

// NOTIFY is posted once to the wave's Slack channel, with the Slack app's bot
// token; with no token or no channel it is said and not sent.
func TestTheIntegratorsNotifyIsPostedToTheWaveChannel(t *testing.T) {
	server, bodies, auths := slackServer(t)
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv(envSlackBotToken, "xoxb-bot")
	t.Setenv(envSlackWaveChannel, "")

	var out bytes.Buffer
	if err := (chainNotifier{out: &out, server: server.URL}).Notify(t.Context(), "Lane J - done"); err != nil {
		t.Fatal(err)
	}
	if len(*bodies) != 0 || !strings.Contains(out.String(), "not sent") {
		t.Errorf("with no channel: sent %v, said %q", *bodies, out.String())
	}

	t.Setenv(envSlackWaveChannel, "C0WAVE")
	if err := (chainNotifier{out: &out, server: server.URL}).Notify(t.Context(), "Lane J - done"); err != nil {
		t.Fatal(err)
	}
	if len(*bodies) != 1 || (*bodies)[0]["channel"] != "C0WAVE" || (*bodies)[0]["thread_ts"] != "" ||
		!strings.Contains((*bodies)[0]["text"], "🌊 *Wave*") || (*auths)[0] != "Bearer xoxb-bot" {
		t.Errorf("sent %v with %v; want the rendered wave once to C0WAVE with the bot token", *bodies, *auths)
	}
}

// NOTIFY goes through the Notifier port as a wave Notice, reaching Slack with
// the lane that asks something first, ahead of the merged one written above it.
func TestTheNotifyReachesSlackAsAWaveWithQuestionsFirst(t *testing.T) {
	server, bodies, _ := slackServer(t)
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv(envSlackBotToken, "xoxb-bot")
	t.Setenv(envSlackWaveChannel, "C0WAVE")

	var out bytes.Buffer
	notify := "Lane A - done\nLane B - blocked; this or that?\n"
	if err := (chainNotifier{out: &out, server: server.URL}).Notify(t.Context(), notify); err != nil {
		t.Fatal(err)
	}
	if len(*bodies) != 1 {
		t.Fatalf("Slack was sent %d messages, want 1", len(*bodies))
	}
	text := (*bodies)[0]["text"]
	asked, merged := strings.Index(text, "this or that?"), strings.Index(text, "Lane A")
	if asked < 0 || merged < 0 || asked > merged {
		t.Errorf("Slack was sent %q; want the question ahead of the merged lane", text)
	}
}

func TestOnlyTheOrchestratorAndTheIntegratorChain(t *testing.T) {
	dataRoot(t, "")
	var stdout, stderr bytes.Buffer
	for _, args := range [][]string{
		{"tasks", "pass", "contract-drift", "--chain", "--project", t.TempDir()},
		{"tasks", "wave", "--detached", "--project", t.TempDir()},
		{"tasks", "wave", "--chain", "--dry-run", "--project", t.TempDir()},
	} {
		if code := execute(args, &stdout, &stderr); code != exitInvalidInvocation {
			t.Errorf("%v = %d, want %d; stderr = %s", args, code, exitInvalidInvocation, stderr.String())
		}
	}
}

// A work step with no plan launches nothing, counts nothing and claims no
// wave: a pass that never planned is not an empty pass.
func TestExecute_Wave_AChainedWorkStepWithNoPlanDoesNothing(t *testing.T) {
	dataRoot(t, "")
	// PLAN is read at the workspace root, so the operator's own would plan.
	t.Setenv("CAPPY_WORKSPACE_ROOT", t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "start", "batch", "--chain", "--project", t.TempDir()}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "work: nothing to launch") {
		t.Errorf("stdout = %q", stdout.String())
	}
	for _, name := range []string{"empty-waves", "waves", filepath.Join("running", "wave.pid")} {
		if _, err := os.Stat(filepath.Join(loopLogDir(), name)); err == nil {
			t.Errorf("%s was written by a pass that planned nothing", name)
		}
	}
}

// A pass the chain runs in-process records the trigger its step was started by.
func TestAChainedPassRecordsItsStepsTrigger(t *testing.T) {
	store := dataRoot(t, "")
	workspace := loopWorkspace(t, "")
	withFakeAgent(t, &fakeStarter{})
	var out bytes.Buffer
	passes := chainPasses{project: t.TempDir(), root: workspace, trigger: workloopdomain.TriggerChain, stdout: &out, stderr: &out}
	if err := passes.RunPass(t.Context(), workloopdomain.PassOrchestrator); err != nil {
		t.Fatalf("RunPass() error = %v; out = %s", err, out.String())
	}
	if env := clitest.ReadOnlyRun(t, store); env.Trigger == nil || *env.Trigger != "chain" {
		t.Errorf("Trigger = %v, want chain", env.Trigger)
	}
}

// A schedule installed without --project runs in the workspace root, which is
// no checkout: its plan step fetches the launchable members, and a member
// that cannot be fetched is named in git's own words.
func TestARootInstalledPlanFetchesTheLaunchableMembers(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, workloopdomain.DenyFile), []byte("denied\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	remotes := map[string]string{"a": filepath.Join(root, "missing.git"), "denied": filepath.Join(root, "missing.git")}
	for name, url := range remotes {
		initRepo(t, filepath.Join(root, name))
		repo, err := git.PlainOpen(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := repo.CreateRemote(&gitconfig.RemoteConfig{Name: "origin", URLs: []string{url}}); err != nil {
			t.Fatal(err)
		}
	}
	origin := chainOrigin(root, root)
	err := origin.Fetch(context.Background())
	if err == nil || !strings.Contains(err.Error(), "git fetch in a:") || !strings.Contains(err.Error(), "missing.git") || strings.Contains(err.Error(), "denied") {
		t.Errorf("Fetch() = %v; want a's failure in git's words, and nothing of the denied member", err)
	}

	if _, err := git.PlainInit(filepath.Join(root, "missing.git"), true); err != nil {
		t.Fatal(err)
	}
	if err := origin.Fetch(context.Background()); err != nil {
		t.Errorf("Fetch() = %v; want a root-installed plan to fetch its members", err)
	}
}

// The chain's inputs default as the verbs rely on, and the argv the detached
// wave and every refill run is spelled exactly: a flag dropped here is a
// supervisor that launches the wrong plan, or none.
func TestTheComposedChainRunsTheWaveAndRefillsWithItsInputs(t *testing.T) {
	dataRoot(t, "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	workspace := t.TempDir()
	t.Setenv("CAPPY_WORKSPACE_ROOT", workspace)
	project := t.TempDir()

	for _, tc := range []struct {
		from string
		tail []string
	}{
		{from: "", tail: nil},
		{from: "dev", tail: []string{"--from", "dev"}},
	} {
		in, err := resolveChainInputs(chainOptions{project: project, from: tc.from})
		if err != nil {
			t.Fatalf("resolveChainInputs() error = %v", err)
		}
		root, _ := filepath.Abs(workspace)
		plan := workloopdomain.LoopFile(root, workloopdomain.LaunchFile)
		if in.project != project || in.root != root || in.plan != plan || in.trigger != workloopdomain.TriggerManual {
			t.Errorf("inputs = %+v; want project %s, root %s, plan %s, manual", in, project, root, plan)
		}
		installed := filepath.Join(home, "bin", "cappy-worker")
		chain := composeChain(in, io.Discard, io.Discard)
		steps, ok := chain.Steps.(workloopadapter.LoopSteps)
		if !ok {
			t.Fatalf("Steps = %T", chain.Steps)
		}
		wave := append([]string{in.self, "loop", "start", "batch", "--project", project, "--plan", plan, "--chain", "--detached"}, tc.tail...)
		refill := append([]string{"start", "batch", "--project", project, "--plan", plan, "--refill"}, tc.tail...)
		if strings.Join(steps.Wave, " ") != strings.Join(wave, " ") {
			t.Errorf("Wave = %q, want %q", steps.Wave, wave)
		}
		if strings.Join(steps.RefillArgs, " ") != strings.Join(refill, " ") {
			t.Errorf("RefillArgs = %q, want %q", steps.RefillArgs, refill)
		}
		if steps.Binary != installed || steps.Project != project {
			t.Errorf("Binary, Project = %s, %s; want %s, %s", steps.Binary, steps.Project, installed, project)
		}
		if fresh, ok := chain.Roll.Fresh.(workloopadapter.LoopSteps); !ok || strings.Join(fresh.Wave, " ") != strings.Join(wave, " ") {
			t.Errorf("Roll.Fresh = %#v; want the chain's own steps", chain.Roll.Fresh)
		}
	}
}

// An input that cannot be resolved and an origin that cannot be reached are
// each a dependency unavailable; any other failure keeps its own code.
func TestAChainThatCannotStartIsADependencyUnavailable(t *testing.T) {
	dataRoot(t, "")
	t.Setenv("CAPPY_WORKSPACE_ROOT", t.TempDir())
	t.Setenv("HOME", "")
	var out bytes.Buffer
	err := runChain(t.Context(), workloopdomain.StepWork, chainOptions{project: t.TempDir()}, &out, &out)
	if code := cli.ExitCode(t.Context(), err); code != exitDependencyUnavailable {
		t.Errorf("no home: exit %d (%v), want %d", code, err, exitDependencyUnavailable)
	}
	if code := cli.ExitCode(t.Context(), chainExit(fmt.Errorf("fetch: %w", workloop.ErrUnreachable))); code != exitDependencyUnavailable {
		t.Errorf("unreachable: exit %d, want %d", code, exitDependencyUnavailable)
	}
	other := errors.New("boom")
	if got := chainExit(other); !errors.Is(got, other) {
		t.Errorf("chainExit(other) = %v, want it unchanged", got)
	}
}
