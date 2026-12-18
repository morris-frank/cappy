package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// The chain's adapters: the backgrounded supervisor's pid file and log, the
// steps it hands off to, origin, the files the agents write, and caffeinate.

// WaveFiles is the one backgrounded supervisor's pid file and log, under the
// loop's log directory. The pid file is a pid and a newline. Both keep
// the barrier wave's names, running/wave.pid and wave.log, so a supervisor
// started before the rename is still found and nothing reads a second path.
type WaveFiles struct{ Dir string }

func (w WaveFiles) pidFile() string { return filepath.Join(w.Dir, "running", "wave.pid") }

// WaveLog is the supervisor's own log, which it and every lane it detaches
// write their output to.
func (w WaveFiles) WaveLog() string { return filepath.Join(w.Dir, "wave.log") }

// Live reports whether the recorded supervisor is running. A record whose
// process is gone is removed and reported by when it was written, which is
// when that supervisor started.
func (w WaveFiles) Live(ctx context.Context) (bool, time.Time, error) {
	if err := ctx.Err(); err != nil {
		return false, time.Time{}, err
	}
	info, err := os.Stat(w.pidFile())
	if errors.Is(err, fs.ErrNotExist) {
		return false, time.Time{}, nil
	}
	if err != nil {
		return false, time.Time{}, fmt.Errorf("workloop: supervisor record: %w", err)
	}
	data, err := os.ReadFile(w.pidFile())
	if err != nil {
		return false, time.Time{}, fmt.Errorf("workloop: supervisor record: %w", err)
	}
	if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && alive(pid) {
		return true, time.Time{}, nil
	}
	if err := os.Remove(w.pidFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, time.Time{}, fmt.Errorf("workloop: supervisor record: %w", err)
	}
	return false, info.ModTime(), nil
}

// alive is the null signal: it asks the kernel whether pid exists and sends
// nothing. EPERM is a process that exists and is somebody else's.
func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Claim records the detached supervisor's pid.
func (w WaveFiles) Claim(_ context.Context, pid int) error {
	if err := os.MkdirAll(filepath.Dir(w.pidFile()), 0o755); err != nil {
		return fmt.Errorf("workloop: supervisor record: %w", err)
	}
	if err := atomicfile.Replace(w.pidFile(), []byte(strconv.Itoa(pid)+"\n"), 0o644); err != nil {
		return fmt.Errorf("workloop: supervisor record: %w", err)
	}
	return nil
}

// Release removes the record; an absent one is already released.
func (w WaveFiles) Release(context.Context) error {
	if err := os.Remove(w.pidFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("workloop: supervisor record: %w", err)
	}
	return nil
}

// Log appends one line to the supervisor's log and closes the file, so the line is
// on disk before anything that might be killed is started.
func (w WaveFiles) Log(_ context.Context, line string) error {
	if err := os.MkdirAll(w.Dir, 0o755); err != nil {
		return fmt.Errorf("workloop: supervisor log: %w", err)
	}
	f, err := os.OpenFile(w.WaveLog(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("workloop: supervisor log: %w", err)
	}
	_, werr := fmt.Fprintf(f, "[%s] %s\n", time.Now().Format("2006-01-02T15:04:05"), line)
	if err := errors.Join(werr, f.Close()); err != nil {
		return fmt.Errorf("workloop: supervisor log: %w", err)
	}
	return nil
}

// LoopSteps performs the chain's hand-offs.
//
// **A chained step runs Binary, the installed cappy-worker the schedule runs**,
// and not back into this process. A step after the orchestrator or the
// integrator is exactly the step that follows a merge, and the integrate step
// has by then moved Binary onto the merge's build through `cappy-worker upgrade`:
// chaining in-process would run the next plan on the binary from before the
// merge — the two days of `cappy-worker: unknown command "pass"` a rebuild once
// existed to end. The one exception is the supervisor, which is this binary's
// own: nothing merges between deciding to start it and starting it, and Wave
// is the argv that starts it.
//
// Neither is a shell-out exception: a process that is the operation has
// nothing in-process that could stand in for it.
type LoopSteps struct {
	Project string
	LogDir  string
	// Binary is the installed cappy-worker, $HOME/bin/cappy-worker.
	Binary string
	// Wave is the argv of the detached supervisor, the binary first.
	Wave []string
	// RefillArgs is `cappy-worker loop`'s arguments for the supervisor's refill.
	RefillArgs []string
	// Stdout and Stderr are what a step run in the foreground writes to: the
	// output of the step that chained it.
	Stdout, Stderr io.Writer
}

func (s LoopSteps) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, s.Binary, args...) //nolint:gosec // the installed cappy-worker, with the loop's own arguments
	cmd.Dir = s.Project
	return cmd
}

// Run runs a step and waits for it.
func (s LoopSteps) Run(ctx context.Context, step domain.Step) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := s.command(ctx, StepArgs(string(step), s.Project, domain.TriggerChain)...)
	cmd.Stdout, cmd.Stderr = s.Stdout, s.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("workloop: %s: %w", step, err)
	}
	return nil
}

// Detach starts a step in a session of its own, stdin closed and its output
// appended to its log, and returns without waiting. Its own session so a
// terminal closing under a pass somebody started by hand does not hang it up;
// the launchd jobs' AbandonProcessGroup is what keeps a scheduled one alive.
// The supervisor and the no-work integrator are the two steps detached
// this way, so neither holds the launchd job whose ExitTimeOut it would
// otherwise hold — the property AbandonProcessGroup keeps.
func (s LoopSteps) Detach(ctx context.Context, step domain.Step) (int, error) {
	// The step outlives this process, so this process ending is not a reason
	// to kill it.
	ctx = context.WithoutCancel(ctx)
	var cmd *exec.Cmd
	log := "watch.log"
	switch step {
	case domain.StepSupervise:
		if len(s.Wave) == 0 {
			return 0, errors.New("workloop: no supervisor to detach")
		}
		cmd = exec.CommandContext(ctx, s.Wave[0], s.Wave[1:]...) //nolint:gosec // this binary's own argv
		cmd.Dir = s.Project
		log = "wave.log"
	default:
		cmd = s.command(ctx, StepArgs(string(step), s.Project, domain.TriggerChain)...)
	}
	if err := os.MkdirAll(s.LogDir, 0o755); err != nil {
		return 0, fmt.Errorf("workloop: %s: %w", step, err)
	}
	out, err := os.OpenFile(filepath.Join(s.LogDir, log), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, fmt.Errorf("workloop: %s: %w", step, err)
	}
	defer func() { _ = out.Close() }()
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("workloop: %s: %w", step, err)
	}
	pid := cmd.Process.Pid
	// Released rather than waited for: the child outlives this process, and
	// is reparented when it exits.
	_ = cmd.Process.Release()
	return pid, nil
}

// Origin is the checkout's remote: fetched through git, and its open pull
// requests counted through GitHub's GraphQL API.
//
// `git fetch` shells out rather than using go-git's, because the remote here
// is ssh and go-git reads neither ~/.ssh/config nor a credential helper — the
// gap AGENTS.md already records for cloning — so a fetch it made would fail
// where the agents' own fetches succeed. The count is one read-only POST on
// httpx, never retried, authenticated by the token the composition root
// resolves, asked each time because a supervisor outlives an hour's GitHub
// App token; no token is a count nobody read, never zero.
type Origin struct {
	project     string
	owner, name string
	token       func() string
	endpoint    string
	api         string
	httpClient  *http.Client
	// fetched is every checkout Fetch fetches; the project's alone when nil.
	fetched Fetched
}

// OriginOption configures an Origin.
type OriginOption func(*Origin)

// WithHTTPClient replaces the client the count is asked with.
func WithHTTPClient(client *http.Client) OriginOption {
	return func(o *Origin) { o.httpClient = client }
}

// Fetched is the checkouts a plan is built on, read when Fetch runs so a step
// that fetches nothing reads nothing.
type Fetched interface {
	Members(ctx context.Context) ([]domain.Repository, error)
}

// FetchingEach makes Fetch fetch these checkouts rather than the project:
// the workspace's launchable members, when the loop is installed at a root
// that is no checkout of its own.
func FetchingEach(repos Fetched) OriginOption {
	return func(o *Origin) { o.fetched = repos }
}

// NewOrigin is the checkout at project, whose origin is owner/name on GitHub —
// both empty where origin names no GitHub repository.
func NewOrigin(project, owner, name string, token func() string, opts ...OriginOption) Origin {
	o := Origin{
		project: project, owner: owner, name: name, token: token,
		endpoint: "https://api.github.com/graphql", api: "https://api.github.com", httpClient: httpx.New(),
	}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// String names the checkout and never the token, so an Origin logged whole
// leaks nothing.
func (o Origin) String() string { return "workloop.Origin{" + o.project + "}" }

// Fetch fetches and prunes every checkout it plans, each failure naming its
// repository in git's own words. Every one is tried, so one unreachable
// member does not leave the rest stale.
func (o Origin) Fetch(ctx context.Context) error {
	repos := []domain.Repository{{Name: filepath.Base(o.project), Checkout: o.project}}
	if o.fetched != nil {
		var err error
		if repos, err = o.fetched.Members(ctx); err != nil {
			return err
		}
	}
	var errs []error
	token := o.token()
	for _, repo := range repos {
		cmd := exec.CommandContext(ctx, "git", "-C", repo.Checkout, "fetch", "--prune", "--quiet")
		// A host with no credential helper (the worker VM) fetches with the
		// token, read back from the environment, as an agent's launch pushes.
		if token != "" {
			cmd.Env = append(os.Environ(), "GH_TOKEN="+token,
				"GIT_CONFIG_COUNT=1",
				"GIT_CONFIG_KEY_0=credential.https://github.com.helper",
				`GIT_CONFIG_VALUE_0=!f() { test "$1" = get && printf 'username=x-access-token\npassword=%s\n' "$GH_TOKEN"; }; f`,
			)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			errs = append(errs, fmt.Errorf("git fetch in %s: %w: %s", repo.Name, err, strings.TrimSpace(stderr.String())))
			continue
		}
		// Nothing else pulls the worker's checkouts. A diverged, detached or
		// conflicting one is refused by git, stays put and shows on the board
		// as behind: not a fetch failure.
		_ = exec.CommandContext(ctx, "git", "-C", repo.Checkout, "merge", "--ff-only", "--quiet").Run()
	}
	return errors.Join(errs...)
}

const openPullRequestsQuery = `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) { pullRequests(states: OPEN) { totalCount } }
}`

// OpenPullRequests counts the open pull requests on origin.
func (o Origin) OpenPullRequests(ctx context.Context) (int, error) {
	token := o.token()
	if token == "" {
		return 0, errors.New("github: no token")
	}
	if o.owner == "" || o.name == "" {
		return 0, errors.New("github: origin names no GitHub repository")
	}
	body, err := json.Marshal(map[string]any{
		"query":     openPullRequestsQuery,
		"variables": map[string]string{"owner": o.owner, "name": o.name},
	})
	if err != nil {
		return 0, fmt.Errorf("github: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("github: %w", err)
	}
	req.Header.Set("Authorization", "bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.httpClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("github: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		// The status alone: a vendor body may echo the credential back.
		return 0, fmt.Errorf("github: status %d", resp.StatusCode)
	}
	var out struct {
		Data struct {
			Repository *struct {
				PullRequests struct {
					TotalCount int `json:"totalCount"`
				} `json:"pullRequests"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return 0, fmt.Errorf("github: parse response: %w", err)
	}
	if out.Data.Repository == nil {
		return 0, fmt.Errorf("github: %s/%s was not resolved", o.owner, o.name)
	}
	return out.Data.Repository.PullRequests.TotalCount, nil
}

// LoopFiles is the plan the orchestrator leaves and the integrator's two
// files, at the workspace root domain.LoopFile names.
type LoopFiles struct {
	Root string
	// Plan is the orchestrator's machine-readable tail.
	Plan string
}

// Planned reports whether the plan file is there.
func (c LoopFiles) Planned(context.Context) (bool, error) {
	_, err := os.Stat(c.Plan)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// ClearDecision removes WAVE and NOTIFY.
func (c LoopFiles) ClearDecision(context.Context) error {
	for _, name := range []string{domain.WaveFile, domain.NotifyFile} {
		if err := os.Remove(domain.LoopFile(c.Root, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("workloop: %w", err)
		}
	}
	return nil
}

// Decision is WAVE's first line and NOTIFY's whole text, each trimmed and
// empty when the file is absent.
func (c LoopFiles) Decision(context.Context) (string, string, error) {
	read := func(name string) (string, error) {
		data, err := os.ReadFile(domain.LoopFile(c.Root, name))
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return string(data), err
	}
	wave, err := read(domain.WaveFile)
	if err != nil {
		return "", "", fmt.Errorf("workloop: %w", err)
	}
	wave, _, _ = strings.Cut(wave, "\n")
	notify, err := read(domain.NotifyFile)
	if err != nil {
		return strings.TrimSpace(wave), "", fmt.Errorf("workloop: %w", err)
	}
	return strings.TrimSpace(wave), strings.TrimSpace(notify), nil
}

// PlanSnapshots copies the workspace root's PLAN to Dir/plans/<UTC time>,
// one file per orchestrator pass and nothing pruned.
type PlanSnapshots struct {
	Root string
	Dir  string
}

// Snapshot copies PLAN as it is now; an absent PLAN is an error, said.
func (p PlanSnapshots) Snapshot(_ context.Context, at time.Time) error {
	data, err := os.ReadFile(domain.LoopFile(p.Root, domain.PlanFile))
	if err != nil {
		return fmt.Errorf("workloop: %w", err)
	}
	dir := filepath.Join(p.Dir, "plans")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("workloop: %w", err)
	}
	return atomicfile.WriteNew(filepath.Join(dir, at.UTC().Format("20060102T150405Z")), data, 0o644)
}

// Caffeinate holds off idle sleep with `caffeinate -i -w <this process>`, so
// the assertion ends with the process even if nothing calls release. -i is
// idle sleep only: a closed lid still sleeps, and that is the operator's
// call. A machine with no caffeinate — anything but macOS — holds nothing.
//
// It shells out because a power assertion is IOKit's, and taking one
// in-process means cgo against IOKit.framework in a package that has none;
// `-w` also ties the assertion's life to this process's pid, which an
// in-process assertion leaked by a crash would not be.
type Caffeinate struct{}

// Hold starts caffeinate and returns what stops it.
func (Caffeinate) Hold(ctx context.Context) func() {
	path, err := exec.LookPath("caffeinate")
	if err != nil {
		return func() {}
	}
	cmd := exec.CommandContext(ctx, path, "-i", "-w", strconv.Itoa(os.Getpid())) //nolint:gosec // a fixed argv
	if err := cmd.Start(); err != nil {
		return func() {}
	}
	return func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
}

// StepArgs is cappy-worker's arguments for one of the loop's steps, the whole of
// what a job or a chained step runs: the audit, the compaction and the
// chain's three links.
//
// **A job names the installed binary and no script, and upgrade is why it
// can.** The integrate step runs `cappy-worker upgrade` after a merge that
// touched cappy-worker (app's Chain.upgrade), so every later step already runs the
// new build, with no checkout build and no Go toolchain at run time.
//
// trigger is what started the step, which a pass records on its run; the work
// step runs no pass and so carries none.
func StepArgs(step, project string, trigger domain.Trigger) []string {
	by := []string{"--trigger", string(trigger)}
	switch step {
	case "drift":
		return append([]string{"loop", "step", "contract-drift", "--project", project, "--scope", "incremental"}, by...)
	case "compact":
		return append([]string{"loop", "step", domain.PassCompactor, "--project", project}, by...)
	case string(domain.StepPlan):
		return append([]string{"loop", "step", domain.PassOrchestrator, "--project", project, "--chain"}, by...)
	case string(domain.StepWork):
		return []string{"loop", "start", "batch", "--project", project, "--chain"}
	case string(domain.StepIntegrate):
		return append([]string{"loop", "step", domain.PassIntegrator, "--project", project, "--chain"}, by...)
	}
	return nil
}
