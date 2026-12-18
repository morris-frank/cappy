package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/gogit"
	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
)

// The agent-run capabilities' wiring: what `cappy-worker watch` binds the API's
// ports to, and what `quota`, `board` and `upgrade` read when they need the
// same queue or the same run log.
//
// Everything below binds an application API to an adapter and holds no rule of
// its own: which project a request belongs to is agentrun's, what a rewrite
// says is agentrun's, and whether a host can take a task is agentrun's.

// agentRunPaths are the two directories every agent-run capability needs. They
// are resolved together because `doctor` reports both and because a data root
// that resolved somewhere unexpected is the failure that makes every other
// answer wrong.
type agentRunPaths struct {
	dataDir  string
	queueDir string
}

func agentRunDirs() (agentRunPaths, error) {
	root, err := datadir.Root()
	if err != nil {
		return agentRunPaths{}, err
	}
	queue, err := datadir.Path("queue")
	if err != nil {
		return agentRunPaths{}, err
	}
	return agentRunPaths{dataDir: root, queueDir: queue}, nil
}

// projectConfigs maps config.toml's projects onto the narrow shape
// ResolveProjectAndHarness takes. agentrun/app never imports platform/config —
// the mapping belongs at a call site, which is here.
func projectConfigs(cfg config.Config) []agentrun.ProjectConfig {
	projects := make([]agentrun.ProjectConfig, 0, len(cfg.Projects))
	for _, p := range cfg.Projects {
		projects = append(projects, agentrun.ProjectConfig{
			Name:             p.EffectiveName(),
			Folders:          p.Folders(),
			PrimaryBranch:    p.PrimaryBranch,
			EnabledHarnesses: p.EnabledHarnesses,
		})
	}
	return projects
}

// dispatchScope is what a request is scoped over: the workspace walk's
// launchable members, minus LOOP-DENY — the set the work loop plans over —
// with config.toml's projects at most overriding one. It is read per request,
// because a daemon outlives every repository somebody clones or denies. A
// denylist that could not be read refuses, as it does for a wave: an empty
// list would scope a request anywhere.
//
// This is the scope since 2026-09-24. A host without a LOOP-DENY dispatches
// nothing until it has one, and "no projects configured" is no longer a
// warning, because nothing is configured. HTTP's `projects` answers the same
// scope.
func dispatchScope(ctx context.Context, cfg config.Config) ([]agentrun.ProjectConfig, error) {
	root, err := loopRoot()
	if err != nil {
		return nil, err
	}
	deny, err := loopDeny(root).Denylist(ctx)
	if err != nil {
		return nil, err
	}
	found, err := workspaceapp.Members(root)
	if err != nil {
		return nil, err
	}
	members := make([]agentrun.ScopeMember, 0, len(found))
	for _, m := range found {
		if deny.Refusal(m.Name) == nil {
			members = append(members, agentrun.ScopeMember{Name: m.Name, Path: m.Path})
		}
	}
	return agentrun.ScopeProjects(members, projectConfigs(cfg)), nil
}

// taskLibrary is the same library the chat composer's 💾 writes to, so a task
// saved from a terminal is one chat's /tasks offers and vice versa.
func taskLibrary(dataDir string) adapter.Library {
	return adapter.Library{Dir: dataDir + "/tasks"}
}

// questionStore is where every launch's closing question is recorded, beside
// the task library, and where chat's answer to one is marked. An ending with
// no marker is judged through internal/llm's own pass; a declined judgment —
// no key, a refusal, UNSURE, a decision under MinDecisionConfidence — is said
// on this process's log, which is the daemon's, never in chat, since it may
// carry a provider's words.
func questionStore(dataDir string) agentrun.JudgedQuestions {
	return agentrun.JudgedQuestions{
		QuestionStore: adapter.Questions{Dir: dataDir + "/questions"},
		Judge:         questionJudge{},
		OnDeclined: func(reason string) {
			slog.Info("closing question judgment declined", "reason", reason)
		},
	}
}

// questionJudge binds agentrun's port to internal/llm's QuestionJudge. No key
// is a declined judgment rather than no judge, for knowledgeJudge's reason.
type questionJudge struct{}

func (questionJudge) JudgeQuestion(ctx context.Context, said string) (agentrun.Question, string) {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return agentrun.Question{}, err.Error()
	}
	judged := llmapp.NewQuestionJudge(newDecider(apiKey), newCompleter(apiKey)).Judge(ctx, said)
	return agentrun.Question{Text: judged.Text, Options: judged.Options}, judged.Declined
}

func unavailableStore(dataDir string) adapter.Unavailable {
	return adapter.Unavailable{Dir: dataDir + "/unavailable"}
}

// agentService binds the agent context's use cases to the real process starter,
// the real git reader, and the run log.
//
// Runs is not optional: agentrun.Service refuses to launch without one, because
// a launch nothing recorded leaves a claimed task on disk that the queue can
// only read as still running, forever. This function is where that refusal
// stops being possible — every launch cappy makes goes through here, so there
// is one binding and not one per surface.
//
// A package-level var for the reason newDictateBackend is one: it is the seam
// a test replaces to keep a launch from starting a real agent, and there is no
// other way into a `main` package.
var agentService = func() (agentrun.Service, error) {
	recorder, err := newRecorder()
	if err != nil {
		return agentrun.Service{}, err
	}
	dirs, err := agentRunDirs()
	if err != nil {
		return agentrun.Service{}, err
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return agentrun.Service{}, err
	}
	pins := rotationPins(cfg)
	owners := ownerTokens(os.Getenv)
	credentials := agentrun.CredentialsFromEnv(context.Background(), os.Getenv, adapter.ClaudeProfile{}, pins)
	if credentials == nil && owners != nil {
		// Somewhere to hold the owners' slots, read at each attributed launch.
		credentials = agentrun.NewCredentials()
	}
	return agentrun.Service{
		Starter: adapter.ExecStarter{},
		Runner:  adapter.ExecRunner{},
		Runs:    agentRunRecorder{recorder: recorder},
		GitRefs: adapter.GitRefReader{},
		// The subscriptions the operator logged in to, in the order they want
		// them spent. Unset is not a degraded mode: it is one agent under the
		// ambient login, which is every launch cappy made before a rotation
		// existed. Reading the environment is this file's job and not
		// agentrun's — hence the getenv parameter rather than a call inside.
		Credentials: credentials,
		// Each person's stored Claude token, spent on their own runs alone.
		Owners: owners,
		// Whose this machine's profiles are, so their own lanes spend them.
		Operator: os.Getenv(envAPIOperator),
		// And what each of those accounts has left, measured live before a
		// launch spends one, taken in config.toml's [rotation] order over it.
		Usage: claudeUsage(context.Background()),
		Codex: codexQuotas,
		Pins:  pins,
		// A launch composed from a saved task is projected into Linear; nil
		// where no credential is configured, which projects nothing.
		Tracker: newTaskTracker(taskLibrary(dirs.dataDir)),
		// Every concluded launch that ended on a question records it.
		Questions: questionStore(dirs.dataDir),
		// A refused credential, marked for every other cappy-worker process.
		Unavailable: unavailableStore(dirs.dataDir),
		AsOwner:     asOwner(dirs.dataDir),
	}, nil
}

// envAgentContainers is set to 1 by the deployment's Terraform core/worker in
// cappy-worker's own container, beside the one agent container every saved task
// launches in, which `docker exec` reaches through the mounted Docker socket.
const envAgentContainers = "CAPPY_AGENT_CONTAINERS"

// imageWorker is where the worker image puts cappy-worker, in every container.
const imageWorker = "/usr/local/bin/cappy-worker"

// asOwner is the hosted worker's: where envAgentContainers is 1, a saved
// task's launch runs in its owner's home in the agent container, which mounts
// the homes at dataDir/homes as cappy-worker's own path. A workstation sets none, and
// gets nil, which changes nothing. An attributed task's
// slice is fetched from serve's corpus route with the VM's identity, its ID
// token minted for CAPPY_VAULT_AUDIENCE, the same route's audience, and staged
// under dataDir; unset, every such launch says its slice was not fetched.
func asOwner(dataDir string) *agentrun.AsOwner {
	if os.Getenv(envAgentContainers) != "1" {
		return nil
	}
	owner := &agentrun.AsOwner{
		Worker:      imageWorker,
		Homes:       filepath.Join(dataDir, "homes"),
		GitHubToken: githubToken,
		Origins:     httpsOrigins{},
		Members:     memberCheckouts{},
	}
	if corpusOrigin != "" {
		owner.Slices = adapter.NewSliceClient(corpusOrigin, os.Getenv("CAPPY_VAULT_AUDIENCE"), filepath.Join(dataDir, "slices"))
	}
	return owner
}

// corpusOrigin is `cappy-corpus serve` behind IAP, whose /slice the worker reads.
// Empty in source, stamped by platform's worker image build (CAPPY_CORPUS_ORIGIN); unstamped, every
// attributed launch says its slice was not fetched.
var corpusOrigin string

// httpsOrigins is a checkout's GitHub origin as the HTTPS URL a token clones.
type httpsOrigins struct{}

func (httpsOrigins) Origin(dir string) string {
	remote := gogit.Origin(dir)
	if remote == nil {
		return ""
	}
	return "https://github.com/" + remote.Owner + "/" + remote.Name + ".git"
}

// memberCheckouts is the board's walk of a root, the repositories a launch
// there is handed; a root that cannot be walked hands none.
type memberCheckouts struct{}

func (memberCheckouts) Members(root string) []string {
	members, err := workspaceapp.Members(root)
	if err != nil {
		return nil
	}
	dirs := make([]string, len(members))
	for i, m := range members {
		dirs[i] = m.Path
	}
	return dirs
}

// claudeUsage measures the profiles CAPPY_CLAUDE_CONFIG_DIRS names, each with
// its own login, and never refreshes the one Claude Code has active here:
// CLAUDE_CONFIG_DIR's, else the default profile's at $HOME/.claude, where a
// bare `claude` keeps it.
func claudeUsage(ctx context.Context) *adapter.ClaudeUsage {
	active := os.Getenv("CLAUDE_CONFIG_DIR")
	if home, err := os.UserHomeDir(); active == "" && err == nil {
		active = filepath.Join(home, ".claude")
	}
	return &adapter.ClaudeUsage{
		Profiles:  agentrun.Profiles(ctx, os.Getenv, adapter.ClaudeProfile{}),
		Owners:    ownerTokens(os.Getenv),
		ActiveDir: active,
		Keychain:  adapter.PlatformKeychain(),
		Cache:     usageCache(),
	}
}

// usageCache is where the last reading of each account is kept, under the data
// root; none when the root cannot be named, which asks every time.
func usageCache() string {
	dir, err := datadir.Path("usage")
	if err != nil {
		return ""
	}
	return dir
}

// launchQueue binds the on-disk queue, and binds the run log with it.
//
// The run log is not optional here: a claim is a file in started/ and nothing
// about that file changes when the agent exits, so the queue cannot tell work in
// flight from work finished without asking what launches have been recorded.
// Queue.Recover refuses to answer without one rather than answering
// optimistically, which is what made every task ever claimed read as running
// forever.
func launchQueue(dirs agentRunPaths) (adapter.Queue, error) {
	objects, err := dataStore()
	if err != nil {
		return adapter.Queue{}, err
	}
	return adapter.Queue{
		Dir:      dirs.queueDir,
		Outcomes: runlogapp.NewFinder(runstore.New(objects)),
	}, nil
}

// agentRunRecorder implements agentrun.RunRecorder over runlog's Recorder: it
// is the composition root's translation between what a launch reports and what
// a run record is, and the reason neither context imports the other.
//
// The claimed task file is recorded as the launch's INPUT, located where the
// queue actually holds it and hashed by the prompt the agent was handed. That
// pairing is load-bearing rather than decorative: agentrun's queue asks the run
// log "has this file, with these bytes, been consumed by an agent launch" to
// tell a claim in flight from one whose agent has finished, and it asks by
// exactly this tool name, location and hash. A record that named the task any
// other way would leave every claimed task reading as running forever, which is
// the defect one-run-per-launch exists to end.
type agentRunRecorder struct{ recorder *runlogapp.Recorder }

// taskFileMediaType is what a queue entry is: Submit writes the prompt verbatim
// into "YYYY-MM-DD <id>.md", so the bytes are the human's own Markdown request.
const taskFileMediaType = "text/markdown"

func (r agentRunRecorder) RecordAgentRun(ctx context.Context, run agentrun.AgentRun) error {
	record := runlogapp.Record{
		Tool:              agentrun.ToolAgentLaunch,
		InvocationSummary: agentRunSummary(run),
		StartedAt:         run.StartedAt,
		FinishedAt:        run.FinishedAt,
		Inputs:            agentRunInputs(run),
		GitRefs:           agentRunGitRefs(run.GitRefs),
		Trigger:           runlogdomain.Trigger(run.Trigger),
		Session:           run.Session,
		Launch:            agentRunLaunch(run),
		Member:            run.Member,
	}
	if run.Err != nil {
		// One code for every way a launch ends badly, on purpose: an agent that
		// exited non-zero and an agent that never started are the same fact to
		// a reader of the log — this launch produced no result — and the
		// message carries which it was.
		_, err := r.recorder.RecordFailed(ctx, record, runlogdomain.RunError{
			Code: "agent_launch_failed", Message: run.Err.Error(),
		})
		return err
	}
	_, err := r.recorder.RecordCompleted(ctx, record)
	return err
}

// agentRunLaunch is the launch's facts as the run's own fields, which every
// reader takes; the summary spells the same facts for a person and nobody
// parses it back.
func agentRunLaunch(run agentrun.AgentRun) *runlogdomain.Launch {
	return &runlogdomain.Launch{
		Agent: run.Agent, About: run.About, Credential: run.Credential,
		Quota: run.Quota, Skipped: run.Skipped, TaskID: run.Task.ID, Owner: run.Owner,
	}
}

// agentRunSummary names the launch the way an operator would say it, as
// launchLine spells it, with whom the rotation skipped.
func agentRunSummary(run agentrun.AgentRun) string {
	return launchLine(*agentRunLaunch(run), true)
}

// launchLine is a launch the way an operator would say it: the agent, what
// the caller said it was for, the subscription that paid and what it had
// left, whom the rotation passed over where skipped asks for it, and the task
// when there is one. The subscription is written `claude@business` and
// omitted when nothing was rotating, so an unconfigured cappy's log reads as
// it did; it and the quota are in the line a person reads because a rotation
// that moved is only watchable if the log says what it moved on.
func launchLine(l runlogdomain.Launch, skipped bool) string {
	agent := l.Agent
	if l.About != "" {
		agent += " " + l.About
	}
	if l.Credential != "" {
		agent += "@" + l.Credential
	}
	if l.Quota != "" {
		agent += " [" + l.Quota + "]"
	}
	if skipped && l.Skipped != "" {
		agent += " (skipped " + l.Skipped + ")"
	}
	if l.TaskID == "" {
		return fmt.Sprintf("%s %s", agentrun.ToolAgentLaunch, agent)
	}
	return fmt.Sprintf("%s %s %s", agentrun.ToolAgentLaunch, agent, l.TaskID)
}

// agentRunInputs describes the claimed task file, or nothing when the launch
// had no task. A half-described input is refused by runlog's own validation, so
// a launch that knows the file but not its hash reports neither.
func agentRunInputs(run agentrun.AgentRun) []runlogapp.Artifact {
	if run.Task.File == "" || run.PromptHash == "" {
		return nil
	}
	return []runlogapp.Artifact{{
		Ref: artifact.Ref{Kind: "task", Location: run.Task.File, ContentHash: run.PromptHash, MediaType: taskFileMediaType},
	}}
}

// agentRunGitRefs maps agentrun's own ref values onto the run log's. The two
// types are structurally identical and still separate, so this is the one
// place they meet; what would retire it is one GitRef in the shared kernel
// under internal/platform/kernel, never one context importing the other's.
func agentRunGitRefs(refs []agentrun.GitRef) []runlogdomain.GitRef {
	if len(refs) == 0 {
		return nil
	}
	out := make([]runlogdomain.GitRef, 0, len(refs))
	for _, ref := range refs {
		out = append(out, runlogdomain.GitRef{
			RepoPath: ref.RepoPath, Branch: ref.Branch, Commit: ref.Commit,
		})
	}
	return out
}

// completionAgent binds the agent that answers a completion, or nil when none
// is configured.
//
// [selector]'s command names it rather than a second configuration key: the
// same local LLM CLI serves prompt rewriting and project inference, and an
// unset [selector] means "no completion agent is available" — which
// RewritePrompt answers by sending the request as written, and which project
// inference answers by falling back to its deterministic path match. The
// command's first element is the agent's name; its remaining elements are the
// agent's own fixed argv, held by agentrun's registry rather than restated
// here.
func completionAgent(cfg config.Config) agentrun.PromptRewriter {
	if len(cfg.Selector.Command) == 0 {
		return nil
	}
	return agentrun.Completer{
		Service: agentrun.Service{Runner: adapter.ExecRunner{}, Credentials: agentrun.CredentialsFromEnv(context.Background(), os.Getenv, adapter.ClaudeProfile{}, rotationPins(cfg))},
		Agent:   cfg.Selector.Command[0],
		Model:   cfg.Selector.Model,
	}
}

// projectInference is the advisory selector agentrun already owns — the same
// one the daemon resolves a chat request with, so a terminal and a chat cannot
// come to different answers about which project a request is about. A nil
// selector is valid and means deterministic-only.
func projectInference(cfg config.Config) agentrun.ProjectInference {
	completer := completionAgent(cfg)
	if completer == nil {
		return agentrun.ProjectInference{}
	}
	return agentrun.ProjectInference{
		Selector: adapter.LLMSelector{Completer: completer},
	}
}
