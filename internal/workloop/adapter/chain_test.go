package adapter_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/adapter"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

func TestAWaveRecordIsLiveWhileItsProcessIsAndAStaleOneIsReportedKilled(t *testing.T) {
	ctx := context.Background()
	waves := adapter.WaveFiles{Dir: t.TempDir()}
	if live, killed, err := waves.Live(ctx); err != nil || live || !killed.IsZero() {
		t.Fatalf("no record: live %v, killed %v, err %v", live, killed, err)
	}
	if err := waves.Claim(ctx, os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if live, _, _ := waves.Live(ctx); !live {
		t.Fatal("a record naming this process must be live")
	}
	// A pid and a newline, readable by hand.
	data, _ := os.ReadFile(filepath.Join(waves.Dir, "running", "wave.pid"))
	if string(data) != strconv.Itoa(os.Getpid())+"\n" {
		t.Errorf("pid file = %q", data)
	}

	if err := waves.Claim(ctx, 1<<30); err != nil {
		t.Fatal(err)
	}
	live, killed, err := waves.Live(ctx)
	if err != nil || live || killed.IsZero() {
		t.Fatalf("stale record: live %v, killed %v, err %v", live, killed, err)
	}
	if live, killed, _ := waves.Live(ctx); live || !killed.IsZero() {
		t.Error("a killed supervisor is reported once and its record removed")
	}
}

func TestAWaveLogLineIsAppendedAndTimestamped(t *testing.T) {
	waves := adapter.WaveFiles{Dir: t.TempDir()}
	for _, line := range []string{"wave starting", "wave ended"} {
		if err := waves.Log(context.Background(), line); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(waves.WaveLog())
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "[") || !strings.HasSuffix(lines[1], "] wave ended") {
		t.Errorf("wave.log = %q", data)
	}
}

func TestTheDecisionIsWavesFirstLineAndNotifysText(t *testing.T) {
	ctx := context.Background()
	project := t.TempDir()
	files := adapter.LoopFiles{Root: project, Plan: domain.LoopFile(project, domain.LaunchFile)}
	if planned, _ := files.Planned(ctx); planned {
		t.Error("no LAUNCH is no plan")
	}
	write(t, domain.LoopFile(project, domain.LaunchFile), "")
	if planned, _ := files.Planned(ctx); !planned {
		t.Error("an empty LAUNCH is still a plan the wave reads")
	}
	write(t, filepath.Join(project, domain.WaveFile), "hold 30 busy\nand the reasoning below\n")
	write(t, filepath.Join(project, domain.NotifyFile), "\ntwo merged\n")
	wave, notify, err := files.Decision(ctx)
	if err != nil || wave != "hold 30 busy" || notify != "two merged" {
		t.Errorf("decision = %q, %q, %v", wave, notify, err)
	}
	if err := files.ClearDecision(ctx); err != nil {
		t.Fatal(err)
	}
	if wave, notify, _ := files.Decision(ctx); wave != "" || notify != "" {
		t.Errorf("cleared decision = %q, %q", wave, notify)
	}
}

func TestADetachedSupervisorWritesIntoWaveLogAndOutlivesTheCall(t *testing.T) {
	logs := t.TempDir()
	steps := adapter.LoopSteps{
		Project: t.TempDir(), LogDir: logs,
		Wave: []string{"/bin/sh", "-c", "sleep 0.2; echo from the wave"},
	}
	pid, err := steps.Detach(context.Background(), domain.StepSupervise)
	if err != nil || pid <= 0 {
		t.Fatalf("pid %d, err %v", pid, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, _ := os.ReadFile(filepath.Join(logs, "wave.log")); strings.Contains(string(data), "from the wave") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the detached supervisor's output never reached wave.log")
}

func TestAChainedStepRunsTheInstalledBinaryWithItsStepsArguments(t *testing.T) {
	project := t.TempDir()
	binary := filepath.Join(t.TempDir(), "cappy-worker")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho \"$*\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	steps := adapter.LoopSteps{Project: project, Binary: binary, Stdout: &out, Stderr: &out}
	if err := steps.Run(context.Background(), domain.StepPlan); err != nil {
		t.Fatal(err)
	}
	if want := "loop step work-orchestrator --project " + project + " --chain --trigger chain\n"; out.String() != want {
		t.Errorf("out = %q, want %q", out.String(), want)
	}
}

// What an upgrade is decided from: origin/main, as fetched, and the paths
// that moved between two of its tips — never HEAD, which is whatever branch
// the checkout was last left on.
func TestTheBuildReadsOriginMainAndWhatMovedBetweenTwoTips(t *testing.T) {
	repo := initRepo(t)
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	build := adapter.Build{Project: repo}
	if _, err := build.Tip(t.Context()); err == nil {
		t.Error("a checkout with no origin/main has a tip")
	}
	before := git("rev-parse", "HEAD")
	write(t, filepath.Join(repo, "go.mod"), "module x\n")
	git("add", "go.mod")
	git("commit", "-q", "-m", "second")
	after := git("rev-parse", "HEAD")
	git("update-ref", "refs/remotes/origin/main", after)
	git("checkout", "-q", "-b", "elsewhere", before)

	if tip, err := build.Tip(t.Context()); err != nil || tip != after {
		t.Errorf("tip = %q, %v; want origin/main's %q", tip, err, after)
	}
	if changed, err := build.Changed(t.Context(), before, after); err != nil || !slices.Equal(changed, []string{"go.mod"}) {
		t.Errorf("changed = %q, %v; want go.mod", changed, err)
	}
}

// The supervisor's passes say it started them, on the binary the chain runs.
func TestASupervisedPassRecordsTheSupervisorAsItsTrigger(t *testing.T) {
	project := t.TempDir()
	binary := filepath.Join(t.TempDir(), "cappy-worker")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho \"$*\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	steps := adapter.LoopSteps{Project: project, Binary: binary, Stdout: &out, Stderr: &out}
	if err := steps.Pass(context.Background(), domain.PassOrchestrator); err != nil {
		t.Fatal(err)
	}
	if want := "loop step work-orchestrator --project " + project + " --trigger supervisor\n"; out.String() != want {
		t.Errorf("out = %q, want %q", out.String(), want)
	}
}

func TestPlanSnapshotsCopyPlanUnderItsUTCTime(t *testing.T) {
	root, logs := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, domain.PlanFile), []byte("lanes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 15, 14, 3, 9, 0, time.FixedZone("CEST", 2*3600))
	if err := (adapter.PlanSnapshots{Root: root, Dir: logs}).Snapshot(context.Background(), at); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(logs, "plans", "20261015T120309Z"))
	if err != nil || string(got) != "lanes\n" {
		t.Errorf("snapshot = %q, %v", got, err)
	}
}

// The worker VM has no credential helper of its own, so a fetch hands git the
// origin's token: what git's own credential lookup answers for github.com.
func TestAFetchAnswersGitHubsCredentialWithTheToken(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	bin, out := t.TempDir(), filepath.Join(t.TempDir(), "credential")
	script := "#!/bin/sh\n[ \"$3\" = fetch ] || exit 0\nprintf 'protocol=https\\nhost=github.com\\n\\n' | " + realGit + " credential fill >" + out + "\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	if err := adapter.NewOrigin(t.TempDir(), "Acme", "mario", func() string { return "s3cret" }).Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(got), "username=x-access-token\npassword=s3cret\n") {
		t.Errorf("credential lookup did not answer the token as x-access-token's password (%v)", err)
	}
}

// A fetch moves a clean checkout that is only behind its upstream forward, so
// the worker's checkouts do not fall behind origin with nobody to pull them;
// a diverged one stays put and is no fetch failure.
func TestAFetchFastForwardsACheckoutThatIsOnlyBehind(t *testing.T) {
	origin := initRepo(t)
	behind, diverged := cloneOf(t, origin, "main"), cloneOf(t, origin, "main")
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(origin, "commit", "-q", "--allow-empty", "-m", "second")
	git(diverged, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "local")
	local := git(diverged, "rev-parse", "HEAD")
	for _, dir := range []string{behind, diverged} {
		if err := adapter.NewOrigin(dir, "", "", func() string { return "" }).Fetch(t.Context()); err != nil {
			t.Fatalf("Fetch(%s) = %v", dir, err)
		}
	}
	if got, want := git(behind, "rev-parse", "HEAD"), git(origin, "rev-parse", "HEAD"); got != want {
		t.Errorf("behind checkout at %s, want origin's %s", got, want)
	}
	if got := git(diverged, "rev-parse", "HEAD"); got != local {
		t.Errorf("diverged checkout moved to %s", got)
	}
}
