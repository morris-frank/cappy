package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/entra"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

// The workstation's caller is the operator only because loopback is the whole
// of who can reach the socket, so a wider bind without IAP is refused rather
// than believed.
func TestTheWorkerAPIBelievesTheOperatorOnlyOnLoopback(t *testing.T) {
	bind, err := apiBinding(env(map[string]string{envAPIOperator: "operator@example.com"}))
	if err != nil || bind.address != "127.0.0.1:"+defaultAPIPort || bind.hosted {
		t.Fatalf("binding = %+v, %v; want loopback on the default port", bind, err)
	}
	if _, err := apiBinding(env(map[string]string{envAPIOperator: "operator@example.com", envAPIAddr: "0.0.0.0"})); err == nil {
		t.Error("a wildcard bind believed every caller to be the operator")
	}
	if _, err := apiBinding(env(map[string]string{envAPIOperator: "operator@example.com", envAPIAddr: "::1"})); err != nil {
		t.Errorf("IPv6 loopback refused: %v", err)
	}
}

func TestAWorkerAPINobodyConfiguredIsOffAndNotAFailure(t *testing.T) {
	if _, err := apiBinding(env(nil)); !errors.Is(err, errAPIOff) {
		t.Errorf("err = %v, want errAPIOff", err)
	}
}

// With no roster written, the operator the environment names holds every row
// on both surfaces; a written roster is the whole of it, and adds nobody from
// the environment.
func TestTheWorkerRosterIsTheFileOrElseTheEnvironmentsOperator(t *testing.T) {
	getenv := env(map[string]string{envAPIOperator: "operator@example.com"})
	roster, err := workerRoster(config.Config{}, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if !roster.Entitled("operator@example.com", "workspace-summarize") {
		t.Error("with no roster written, the environment's operator was refused a row")
	}

	written := config.Config{Roster: []config.Member{{Name: "Teammate", Email: "teammate@example.com", Entitlements: []string{"speech"}}}}
	roster, err = workerRoster(written, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if roster.Entitled("operator@example.com", "speech-say") {
		t.Error("the environment added somebody to a written roster")
	}
	if !roster.Entitled("teammate@example.com", "speech-say") || roster.Entitled("teammate@example.com", "backlog-start") {
		t.Error("the written roster was not what decided")
	}
	if roster.Entitled("hire@example.com", "backlog-add") {
		t.Error("with no [employees], an address the roster does not name was entitled")
	}
	written.Employees.Domain = "example.com"
	if roster, _ = workerRoster(written, getenv); !roster.Entitled("hire@example.com", "backlog-add") {
		t.Error("[employees] did not reach the worker's roster")
	}

	if _, err := workerRoster(config.Config{Roster: []config.Member{{Email: "a@example.com", Entitlements: []string{"admin"}}}}, getenv); err == nil {
		t.Error("a roster naming no entitlement cappy defines was accepted")
	}
}

// Hosted, the listener is behind IAP and takes every interface, as
// `cappy-corpus serve` does; half a configuration is refused.
func TestAHostedWorkerAPIVerifiesIAPOnEveryInterface(t *testing.T) {
	bind, err := apiBinding(env(map[string]string{envIAPAudience: "/projects/1/global/backendServices/2", envIAPWorkforcePool: "pool"}))
	if err != nil || !bind.hosted || bind.address != ":"+defaultAPIPort {
		t.Fatalf("binding = %+v, %v", bind, err)
	}
	if _, err := apiBinding(env(map[string]string{envIAPWorkforcePool: "pool"})); err == nil {
		t.Error("a pool with no audience was accepted")
	}
}

// An Entra tenant is believed beside IAP alone, and half of one not at all.
func TestAHostedWorkerAlsoBelievesAnEntraBearerAndNoOtherDoes(t *testing.T) {
	hosted := map[string]string{envIAPAudience: "/projects/1/global/backendServices/2", envIAPWorkforcePool: "pool", envEntraTenant: "t", envEntraAudience: "a"}
	bind, err := apiBinding(env(hosted))
	if _, either := bind.identifier.(entra.Either); err != nil || !either {
		t.Fatalf("binding = %+v, %v; want IAP or Entra", bind, err)
	}
	delete(hosted, envEntraAudience)
	if _, err := apiBinding(env(hosted)); err == nil {
		t.Error("a tenant with no audience was accepted")
	}
	if _, err := apiBinding(env(map[string]string{envAPIOperator: "operator@example.com", envEntraTenant: "t", envEntraAudience: "a"})); err == nil {
		t.Error("a workstation believed an Entra bearer")
	}
}

// Over a real socket, a hosted worker answers a request carrying no IAP
// assertion with 401 before any port is reached, and a webhook delivery
// carrying no signature alike.
func TestAHostedWorkerRefusesARequestIAPDidNotSign(t *testing.T) {
	t.Setenv(envGitHubWebhookSecret, "a-webhook-secret")
	bind, err := apiBinding(env(map[string]string{
		envIAPAudience: "/projects/1/global/backendServices/2", envIAPWorkforcePool: "pool", envAPIAddr: "127.0.0.1", envAPIPort: "0",
	}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	ready := make(chan string, 1)
	served := make(chan error, 1)
	events := surfaceapi.NewBroker(4)
	go func() {
		served <- serveAPI(ctx, bind, surfaceapi.Roster{}, workerPorts(&reviewStarter{ctx: ctx}, events, nil, nil), ready)
	}()
	addr := <-ready

	for _, route := range []string{"GET /v1/tasks", "GET /v1/events", "POST " + surfaceapi.GitHubWebhookPath} {
		method, path, _ := strings.Cut(route, " ")
		req, _ := http.NewRequestWithContext(ctx, method, "http://"+addr+path, strings.NewReader(`{"repository":{"full_name":"morris-frank/cappy"}}`))
		req.Header.Set("X-GitHub-Event", "pull_request")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401", route, resp.StatusCode)
		}
		// Every request is timed, a refused one too.
		if timing := resp.Header.Get("Server-Timing"); !strings.Contains(timing, "total;dur=") {
			t.Errorf("%s Server-Timing = %q, want its total", route, timing)
		}
	}
	cancel()
	if err := <-served; err != nil {
		t.Errorf("serveAPI = %v", err)
	}
}

// A rule's refusal reaches the caller as a refusal, in its own words.
func TestTheBoardsRulesAreRefusalsOnTheAPI(t *testing.T) {
	for _, rule := range []error{workspacedomain.ErrNotRemovable, agentrun.ErrTaskExecuted, agentrun.ErrQuestionSessionRunning} {
		if err := apiError(fmt.Errorf("x: %w", rule)); !errors.Is(err, surfaceapi.ErrRefused) {
			t.Errorf("%v is not a refusal", rule)
		}
	}
	if err := apiError(agentrun.ErrUnknownSavedTask); !errors.Is(err, surfaceapi.ErrNotFound) {
		t.Error("an unknown task is not a 404")
	}
}

// The board a desk draws is the worker's reading of its own disk, in one
// answer: a library that resolves is read, and what will not resolve is named
// with its reason rather than left out as though it were empty.
func TestTheWorkerAnswersTheDesksBoardFromItsOwnDisk(t *testing.T) {
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	// The burn reads every subscription the environment names; a real one is
	// minutes of transcripts under -race.
	t.Setenv("CAPPY_CLAUDE_CONFIG_DIRS", "")
	t.Setenv("CAPPY_CODEX_HOME", "")
	t.Setenv("CAPPY_CODEX_HOMES", "")
	t.Setenv("CAPPY_WORKSPACE_ROOT", t.TempDir())
	t.Setenv(envStatusSources, "none")
	t.Setenv("HOME", t.TempDir())

	chat := &chatState{}
	chat.set(false, "vm pid 7 holds the slack lock")
	answer, err := apiWorker{chat: chat}.Board(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	snapshot, ok := answer.Data[surfaceapi.BoardSnapshot].(tui.Snapshot)
	if !ok {
		t.Fatalf("data = %#v, want a snapshot", answer.Data)
	}
	// A worker running without chat says so, for the desk's badge.
	if c := snapshot.Chat; !c.Known || c.Polling || c.Why != "vm pid 7 holds the slack lock" {
		t.Errorf("chat = %+v, want it off in the worker's words", c)
	}
	// An absent PLAN is an empty plan, not a failure.
	for _, field := range []string{"Board", "Tasks", "Questions", "Plan"} {
		if why, failed := snapshot.Failed[field]; failed {
			t.Errorf("%s failed: %s", field, why)
		}
	}
}

// A notice names what a client resumes its session by — directory, tool and
// profile — and nothing else of the environment the resume carries.
func TestANoticeNamesWhatItsSessionIsResumedBy(t *testing.T) {
	events := surfaceapi.NewBroker(4)
	_, _, live, stop := events.Subscribe(0)
	defer stop()
	publishNotice(events, agentrun.Notice{Status: agentrun.NoticeConcluded, Title: "overview", Resume: agentrun.Resume{
		Session: "0vr", Dir: "/w", Argv: []string{"claude", "-r", "0vr"},
		Env: []string{"CLAUDE_CONFIG_DIR=/p/max", "CAPPY_SECRET=x"},
	}})
	var got map[string]any
	if err := json.Unmarshal((<-live).Data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"session": "0vr", "dir": "/w", "tool": "claude", "config_dir": "/p/max"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	if strings.Contains(fmt.Sprint(got), "CAPPY_SECRET") {
		t.Errorf("the notice carries the environment: %v", got)
	}
}

// A task saved through the API is its caller's, and nobody's only when the
// request asked for it to be shared; it starts only while demand is low only
// when the request asked for idle, and leaves its pull requests for a person
// only when it asked for review: one save and one batch each way.
func TestAnAPISaveIsTheCallersUnlessSharedAndIdleOrReviewOnlyWhenAsked(t *testing.T) {
	store := clitest.IsolatedStore(t)
	withoutOpenRouterKey(t)
	ctx := t.Context()
	w := apiWorker{}

	for _, as := range []surfaceapi.SaveAs{{}, {Shared: true}, {Idle: true}, {Review: true}} {
		said := fmt.Sprintf("shared %v idle %v review %v", as.Shared, as.Idle, as.Review)
		if _, err := w.Save(ctx, "a@example.com", "save "+said, as); err != nil {
			t.Fatal(err)
		}
		if _, err := w.SaveBatch(ctx, "a@example.com", []string{"batch " + said}, as); err != nil {
			t.Fatal(err)
		}
	}
	tasks := savedTasks(t, store)
	if len(tasks) != 8 {
		t.Fatalf("library holds %d tasks, want 8", len(tasks))
	}
	for _, task := range tasks {
		owner := "a@example.com"
		if strings.Contains(task.Prompt, "shared true") {
			owner = ""
		}
		if task.Owner() != owner || task.Idle != strings.Contains(task.Prompt, "idle true") || task.Review != strings.Contains(task.Prompt, "review true") {
			t.Errorf("%q is owned by %q, idle %v, review %v; want %q, idle and review as said", task.Prompt, task.Owner(), task.Idle, task.Review, owner)
		}
	}
}

// A raw API save asks no model: the words are saved as typed, with no note of
// a declined draft, where an unraw one without a key says its draft declined.
func TestARawAPISaveAsksNoModel(t *testing.T) {
	store := clitest.IsolatedStore(t)
	withoutOpenRouterKey(t)
	ctx := t.Context()
	w := apiWorker{}

	drafted, err := w.Save(ctx, "a@example.com", "drafted words", surfaceapi.SaveAs{})
	if err != nil {
		t.Fatal(err)
	}
	if drafted.Data["draft"] == nil {
		t.Fatalf("a save without a key = %v, want its declined draft said", drafted.Data)
	}
	one, err := w.Save(ctx, "a@example.com", "  typed words  ", surfaceapi.SaveAs{Raw: true})
	if err != nil {
		t.Fatal(err)
	}
	if one.Data["draft"] != nil {
		t.Errorf("a raw save = %v, want no draft asked for", one.Data)
	}
	batch, err := w.SaveBatch(ctx, "a@example.com", []string{"first line", " ", "second line"}, surfaceapi.SaveAs{Raw: true})
	if err != nil {
		t.Fatal(err)
	}
	lines, _ := batch.Data[surfaceapi.BatchLines].([]surfaceapi.BatchLine)
	if len(lines) != 2 {
		t.Fatalf("a raw batch = %+v, want its two non-blank lines", lines)
	}
	for _, line := range lines {
		if line.Error != "" || line.Note != "" {
			t.Errorf("raw line %+v, want saved with no note", line)
		}
	}
	prompts := map[string]bool{}
	for _, task := range savedTasks(t, store) {
		prompts[task.Prompt] = true
	}
	for _, want := range []string{"typed words", "first line", "second line"} {
		if !prompts[want] {
			t.Errorf("library holds %v, want %q as typed", prompts, want)
		}
	}
}

// A port that cannot find its data root answers 503 in the cause's own words,
// and one that can is handed the root agentRunDirs resolves.
func TestAPortWithNoDataRootIsUnavailable(t *testing.T) {
	cause := errors.New("no home directory")
	if err := unavailable(cause); !errors.Is(err, surfaceapi.ErrUnavailable) || !errors.Is(err, cause) {
		t.Errorf("unavailable(%v) = %v; want ErrUnavailable wrapping the cause", cause, err)
	}

	t.Setenv(datadir.EnvRoot, "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "")
	if _, err := apiDirs(); !errors.Is(err, surfaceapi.ErrUnavailable) {
		t.Errorf("apiDirs() with no root = %v; want ErrUnavailable", err)
	}

	root := t.TempDir()
	t.Setenv(datadir.EnvRoot, root)
	if dirs, err := apiDirs(); err != nil || dirs.dataDir != root {
		t.Errorf("apiDirs() = %+v, %v; want the data root %s", dirs, err, root)
	}
}

// The API's research is the same launch, started under the worker's lifetime
// and answered once running, with where it runs; unset, it is unavailable.
func TestAPIResearch_StartsInTheKnowledgeRepositoryOrIsUnavailable(t *testing.T) {
	dataRoot(t, "[dispatch]\nknowledge_repository = \"acme/notes\"\n")
	root := loopWorkspace(t, "")
	notes := gitRepo(t, filepath.Join(root, "acme", "notes"), "main")
	starter := &fakeStarter{}
	withFakeAgent(t, starter)
	reviews, err := newReviewStarter(t.Context())
	if err != nil {
		t.Fatalf("newReviewStarter: %v", err)
	}
	w := apiWorker{starter: reviews, events: surfaceapi.NewBroker(8)}

	answer, err := w.Research(t.Context(), "operator@example.com", "soil carbon markets")
	if err != nil {
		t.Fatalf("Research: %v", err)
	}
	if starter.workDir != notes || starter.prompt != "soil carbon markets" {
		t.Errorf("ran %q in %q, want the question in %q", starter.prompt, starter.workDir, notes)
	}
	if answer.Data[surfaceapi.ResearchScope] != "acme/notes" {
		t.Errorf("answer = %+v, want its scope acme/notes", answer)
	}

	dataRoot(t, "")
	if _, err := w.Research(t.Context(), "operator@example.com", "soil carbon markets"); !errors.Is(err, surfaceapi.ErrUnavailable) {
		t.Errorf("unset knowledge_repository: %v, want unavailable", err)
	}

	// Denied, it refuses rather than fall back to work: nobody asked for work.
	dataRoot(t, "[dispatch]\nknowledge_repository = \"acme/notes\"\n")
	gitRepo(t, filepath.Join(loopWorkspace(t, "acme/notes\n"), "acme", "notes"), "main")
	starter.prompt = ""
	if _, err := w.Research(t.Context(), "operator@example.com", "soil carbon markets"); !errors.Is(err, surfaceapi.ErrUnavailable) {
		t.Errorf("denied knowledge_repository: %v, want unavailable", err)
	}
	if starter.prompt != "" {
		t.Errorf("started %q with the knowledge repository denied", starter.prompt)
	}
}
