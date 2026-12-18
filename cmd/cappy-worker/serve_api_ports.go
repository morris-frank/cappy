package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/selfupdate"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	rundomain "github.com/morris-frank/cappy/internal/runlog/domain"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	dictateapp "github.com/morris-frank/cappy/internal/transform/dictate/app"
	"github.com/morris-frank/cappy/internal/transform/speak/adapter/mp3"
	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
	transcribeapp "github.com/morris-frank/cappy/internal/transform/transcribe/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/gitworktree"
	"github.com/morris-frank/cappy/internal/workspace/adapter/gogit"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
	"github.com/morris-frank/cappy/internal/workspace/adapter/worktreestatus"
	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// workerPorts binds the API to the adapters the board and chat already act
// through: each port below is a board key's own adapter, called rather than
// copied, so a rule the board keeps the API keeps. What the API adds is only
// the lookup a client cannot do — a repository by its slug, a session by its
// id — on the worker's own disk.
func workerPorts(starter *reviewStarter, events *surfaceapi.Broker, chat *chatState, burns *burnSources) surfaceapi.Ports {
	w := apiWorker{
		starter: starter, events: events, chat: chat, burns: burns, tokens: claudeTokenStore(os.Getenv),
		usage: &adapter.ClaudeUsage{Cache: usageCache()},
	}
	w.quota = &keptQuota{read: func(ctx context.Context) []subscriptionQuota { return subscriptionQuotaRows(ctx) }, now: time.Now}
	w.kept = keepBoard(events)
	w.board = &boardShare{readBoard: w.readBoard}
	return surfaceapi.Ports{
		Reads: w, Library: w, Questions: w, Sessions: w, Workspace: w, Loop: w, Dictation: w, Speech: w, Releases: w, Tokens: w, Quotas: w, Events: events,
		// A delivery marks the board's own reading stale, so its refetch is
		// announced on events as every background refresh is.
		GitHub: surfaceapi.NewGitHubWebhook(os.Getenv(envGitHubWebhookSecret), w.kept.prs, slog.Default()),
	}
}

// apiWorker is every port at once: one value, because every port reads the
// same data root and launches under the same lifetime.
type apiWorker struct {
	starter *reviewStarter
	events  *surfaceapi.Broker
	// chat is whether this worker polls chat; nil is a worker that did not say.
	chat *chatState
	// board shares one read among the requests arriving while it runs; nil
	// reads the board for each.
	board *boardShare
	// burns are the burn's readers, kept across board reads; nil reads afresh.
	burns *burnSources
	// quota is the rotation as last read, kept across board reads; nil reads afresh.
	quota *keptQuota
	// kept is what board reads keep across each other; the zero value keeps
	// nothing and attaches no GitHub reading.
	kept boardKept
	// tokens keeps each person's Claude token; nil is a worker keeping none.
	tokens agentrun.ClaudeTokenStore
	// usage keeps the readings a desk pushes, in the cache claudeUsage reads;
	// nil keeps none.
	usage *adapter.ClaudeUsage
}

// unavailable is err as a dependency this worker could not reach, a 503 in
// err's own words.
func unavailable(err error) error {
	return fmt.Errorf("%w: %w", surfaceapi.ErrUnavailable, err)
}

// apiDirs is agentRunDirs as a port that cannot act without them answers:
// a data root this worker cannot find is unavailable.
func apiDirs() (agentRunPaths, error) {
	dirs, err := agentRunDirs()
	if err != nil {
		return agentRunPaths{}, unavailable(err)
	}
	return dirs, nil
}

// apiError says which kind of no err is, so the caller is told the rule's
// words and a failure is told none.
func apiError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, agentrun.ErrUnknownSavedTask), errors.Is(err, agentrun.ErrUnknownQuestion),
		errors.Is(err, agentrun.ErrNotScheduled):
		return fmt.Errorf("%w: %w", surfaceapi.ErrNotFound, err)
	case errors.Is(err, agentrun.ErrTaskExecuted), errors.Is(err, agentrun.ErrQuestionSessionRunning),
		errors.Is(err, agentrun.ErrQuestionWorkDirGone), errors.Is(err, agentrundomain.ErrQuestionAnswered),
		errors.Is(err, agentrundomain.ErrQuestionDismissed), errors.Is(err, agentrundomain.ErrAlreadyScheduled),
		errors.Is(err, agentrundomain.ErrNotASchedule), errors.Is(err, workspacedomain.ErrNotRemovable),
		errors.Is(err, tui.ErrSessionRunning), errors.Is(err, agentrundomain.ErrNotAClaudeToken),
		errors.Is(err, agentrundomain.ErrNotAnOwner):
		return fmt.Errorf("%w: %w", surfaceapi.ErrRefused, err)
	}
	return err
}

func said(line string, err error) (surfaceapi.Answer, error) {
	if err != nil {
		return surfaceapi.Answer{}, apiError(err)
	}
	return surfaceapi.Answer{Summary: line}, nil
}

// Reads.

// runView is one recorded run as the API answers it; Elapsed arrives
// pre-formatted, rounded as the terminal rounds it, and ID is the run log's
// own identity for the run, so a reader names the run the log holds.
type runView struct {
	ID        string    `json:"id"`
	StartedAt time.Time `json:"startedAt"`
	Elapsed   string    `json:"elapsed"`
	Status    string    `json:"status"`
	OK        bool      `json:"ok"`
	Summary   string    `json:"summary"`
	Failure   string    `json:"failure,omitempty"`
}

// repoView is one repository of the plain report, never the dashboard: Dirty
// and DirtyKnown stay two fields, so unmeasured never reads as clean, and an
// unreadable one is a flag whose reason is logged rather than answered.
type repoView struct {
	Slug       string `json:"slug"`
	Branch     string `json:"branch,omitempty"`
	Dirty      int    `json:"dirty"`
	DirtyKnown bool   `json:"dirtyKnown"`
	Upstream   string `json:"upstream,omitempty"`
	Unreadable bool   `json:"unreadable,omitempty"`
}

// taskView is a library entry's identifying half; the prompt is not listed.
type taskView struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Runs narrows the run log as `cappy-worker account runs` does, through
// selectRuns; the store is opened per call, since a daemon outlives a
// CAPPY_GCS_BUCKET or data-root change made under it.
func (apiWorker) Runs(ctx context.Context) (surfaceapi.Answer, error) {
	store, err := dataStore()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	recorded, err := runstore.New(store).ListRuns(ctx)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	selected := selectRuns(recorded, runsOptions{limit: 20})
	runs := make([]runView, 0, len(selected))
	for _, run := range selected {
		view := runView{
			ID:        string(run.ID),
			StartedAt: run.StartedAt,
			Elapsed:   elapsed(run),
			Status:    string(run.Status),
			OK:        run.Status == rundomain.RunStatusCompleted,
			Summary:   run.Invocation.Summary,
		}
		if run.Error != nil {
			view.Failure = run.Error.Code
		}
		runs = append(runs, view)
	}
	return surfaceapi.Answer{Summary: fmt.Sprintf("%d run(s)", len(runs)), Data: map[string]any{"runs": runs}}, nil
}

// Status collects the board from the two local sources only: a request that
// reaches GitHub or the transcripts is a request that hangs.
func (apiWorker) Status(ctx context.Context) (surfaceapi.Answer, error) {
	board, err := workspaceapp.NewCollector(gogit.NewReader(), worktreestatus.New()).Collect(ctx, workspaceapp.Root())
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	repos := make([]repoView, 0, len(board.Repos))
	for _, repo := range board.Repos {
		if repo.Err != nil {
			slog.WarnContext(ctx, "serve: a repository could not be read for the api",
				"repository", repo.Slug(), "err", repo.Err)
			repos = append(repos, repoView{Slug: repo.Slug(), Unreadable: true})
			continue
		}
		view := repoView{Slug: repo.Slug()}
		if branch := repo.Checkout(); branch != nil {
			view.Branch = branch.Name
			view.Upstream = upstreamLabel(*branch)
			if wt := branch.Worktree; wt != nil {
				view.Dirty, view.DirtyKnown = wt.Dirty, wt.DirtyKnown
			}
		}
		repos = append(repos, view)
	}
	return surfaceapi.Answer{Summary: fmt.Sprintf("%d repositories", len(repos)), Data: map[string]any{"repos": repos}}, nil
}

// AgentSessions is the board's sessions without the board, for a desk's
// session poll, so it never waits on the board's share.
func (apiWorker) AgentSessions(ctx context.Context) (surfaceapi.Answer, error) {
	sessions, err := workspaceSessions(ctx)
	if err != nil {
		return surfaceapi.Answer{}, unavailable(err)
	}
	return surfaceapi.Answer{Summary: fmt.Sprintf("%d session(s)", len(sessions)), Data: map[string]any{surfaceapi.AgentSessionsKey: sessions}}, nil
}

func (apiWorker) Tasks(ctx context.Context) (surfaceapi.Answer, error) {
	dirs, err := agentRunDirs()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	library, err := taskLibrary(dirs.dataDir).List()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	// Only tasks nothing has run: no done mark, and no claim in the queue.
	claimed, err := queueVerdicts{dirs: dirs}.Verdicts(ctx)
	if err != nil {
		return surfaceapi.Answer{}, unavailable(err)
	}
	tasks := make([]taskView, 0, len(library))
	for _, task := range library {
		if _, ran := claimed[task.ID]; ran || !task.Done.IsZero() || task.PullRequest != "" {
			continue
		}
		tasks = append(tasks, taskView{ID: task.ID, Title: task.Title})
	}
	return surfaceapi.Answer{Summary: fmt.Sprintf("%d task(s)", len(tasks)), Data: map[string]any{"tasks": tasks}}, nil
}

// Mine is agentrun's MineTasks over the worker's library, the queue's
// verdicts read as the tasks tab reads them.
func (apiWorker) Mine(ctx context.Context, caller string) (surfaceapi.Answer, error) {
	dirs, err := agentRunDirs()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	mine, err := agentrun.MineTasks(ctx, taskLibrary(dirs.dataDir), queueVerdicts{dirs: dirs}, caller)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	return surfaceapi.Answer{Summary: fmt.Sprintf("%d task(s) of yours", len(mine)), Data: map[string]any{"tasks": mine}}, nil
}

// queueVerdicts is agentrun.TaskVerdicts: each claimed task's state, as
// boardTaskStates reconciles it.
type queueVerdicts struct{ dirs agentRunPaths }

func (q queueVerdicts) Verdicts(ctx context.Context) (map[string]agentrun.TaskVerdict, error) {
	queue, err := launchQueue(q.dirs)
	if err != nil {
		return nil, err
	}
	claims, err := boardTaskStates{queue: queue}.claims(ctx)
	if err != nil {
		return nil, err
	}
	verdicts := make(map[string]agentrun.TaskVerdict, len(claims))
	for id, state := range claims {
		verdicts[id] = agentrun.VerdictRunning
		if state == tui.TaskDone {
			verdicts[id] = agentrun.VerdictDone
		}
	}
	return verdicts, nil
}

func (w apiWorker) Questions(ctx context.Context) (surfaceapi.Answer, error) {
	questions, err := w.questions("")
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	open, err := questions.OpenQuestions(ctx)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	return surfaceapi.Answer{Summary: fmt.Sprintf("%d open question(s)", len(open)), Data: map[string]any{"questions": open}}, nil
}

// Library.

func (apiWorker) Save(ctx context.Context, caller, words string, as surfaceapi.SaveAs) (surfaceapi.Answer, error) {
	dirs, err := apiDirs()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	draft := tui.TaskDraft{Prompt: strings.TrimSpace(words)}
	if !as.Raw {
		draft = boardTaskDrafter{}.DraftTask(ctx, words)
	}
	saved, projection, err := agentrun.SaveTask(ctx, taskLibrary(dirs.dataDir), newTaskProjector(), draft.Title, draft.Prompt,
		agentrun.OriginAPI.By(caller), time.Now(), saveOptions(as)...)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	answer := surfaceapi.Answer{Summary: "saved " + saved.ID + projectedAs(projection), Data: map[string]any{"task": saved.ID}}
	if note := projectionNote(projection); note != "" {
		answer.Data["note"] = note
	}
	if draft.Note != "" {
		answer.Data["draft"] = "declined (" + draft.Note + "); saved the words as typed"
	}
	return answer, nil
}

// saveOptions is what an API save asked for beyond its words, as `cappy-worker
// backlog add`'s --shared, --idle and --review ask it; --raw is the draft's.
func saveOptions(as surfaceapi.SaveAs) []agentrun.SaveOption {
	return []agentrun.SaveOption{agentrun.Shared(as.Shared), agentrun.Idle(as.Idle), agentrun.Review(as.Review)}
}

// rawDrafts is a batch saved as typed: each non-blank line its own words,
// asking no model, as `cappy-worker backlog add --raw` saves one.
func rawDrafts(lines []string) []llmapp.TaskDraft {
	var drafts []llmapp.TaskDraft
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			drafts = append(drafts, llmapp.TaskDraft{Raw: line, Prompt: line})
		}
	}
	return drafts
}

// SaveBatch is the tasks tab's scratch pad: every line drafted in one pass,
// then saved one by one as Save saves one, a line that fails said in its own
// words beside the lines that were saved.
func (apiWorker) SaveBatch(ctx context.Context, caller string, lines []string, as surfaceapi.SaveAs) (surfaceapi.Answer, error) {
	dirs, err := apiDirs()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	library, projector := taskLibrary(dirs.dataDir), newTaskProjector()
	var outcomes []surfaceapi.BatchLine
	saved := 0
	drafts := rawDrafts(lines)
	if !as.Raw {
		drafts = boardTaskDrafter{}.DraftTasks(ctx, lines)
	}
	for _, draft := range drafts {
		line := surfaceapi.BatchLine{Line: draft.Raw}
		task, projection, err := agentrun.SaveTask(ctx, library, projector, draft.Title, draft.SavedPrompt(),
			agentrun.OriginAPI.By(caller), time.Now(), saveOptions(as)...)
		switch {
		case err != nil:
			line.Error = err.Error()
		default:
			saved++
			line.Task, line.Title = task.ID, task.Title
			line.Note = strings.TrimSpace(strings.Join([]string{projectionNote(projection), declinedNote(draft.Declined)}, " "))
		}
		outcomes = append(outcomes, line)
	}
	return surfaceapi.Answer{
		Summary: fmt.Sprintf("saved %d of %d task(s)", saved, len(outcomes)),
		Data:    map[string]any{surfaceapi.BatchLines: outcomes},
		Partial: saved < len(outcomes),
	}, nil
}

// declinedNote is a draft nobody made, said as Save says it.
func declinedNote(declined string) string {
	if declined == "" {
		return ""
	}
	return "declined (" + declined + "); saved the words as typed"
}

func (apiWorker) Delete(ctx context.Context, _ string, task string) (surfaceapi.Answer, error) {
	deleter, err := apiTaskDeleter()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	return said(deleter.DeleteTask(ctx, task))
}

func apiTaskDeleter() (boardTaskDeleter, error) {
	dirs, err := apiDirs()
	if err != nil {
		return boardTaskDeleter{}, err
	}
	queue, err := launchQueue(dirs)
	if err != nil {
		queue = adapter.Queue{Dir: dirs.queueDir}
	}
	runs := boardTaskRuns{queue: queue}
	if objects, err := dataStore(); err == nil {
		runs.finder = runlogapp.NewFinder(runstore.New(objects))
	}
	return boardTaskDeleter{library: taskLibrary(dirs.dataDir), schedules: taskSchedules(dirs.dataDir), runs: runs}, nil
}

// Launch is the task as a schedule fires it: a dispatch of its prompt,
// scoped over the set the loop plans over, a tie refused rather than guessed.
func (w apiWorker) Launch(ctx context.Context, caller string, id string) (surfaceapi.Answer, error) {
	dirs, err := apiDirs()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	task, found, err := taskLibrary(dirs.dataDir).Get(id)
	switch {
	case err != nil:
		return surfaceapi.Answer{}, err
	case !found:
		return surfaceapi.Answer{}, fmt.Errorf("%w: no saved task has the id %q", surfaceapi.ErrNotFound, id)
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return surfaceapi.Answer{}, unavailable(err)
	}
	scope, err := dispatchScope(ctx, cfg)
	if err != nil {
		return surfaceapi.Answer{}, unavailable(err)
	}
	outcome, err := w.starter.agents.Dispatch(w.starter.ctx, agentrun.DispatchRequest{
		Request: task.Prompt, Inference: projectInference(cfg), Projects: scope,
		WorkspaceRoot: workspaceapp.Root(), SavedTask: task.ID, Member: caller, Owner: task.Owner(),
		Stdout: io.Discard, Stderr: io.Discard,
		OnDone: w.ended(task.Title),
	})
	switch {
	case errors.As(err, new(agentrun.OwnerWaiting)):
		return surfaceapi.Answer{}, unavailable(err)
	case err != nil:
		return surfaceapi.Answer{}, err
	case outcome.Refused:
		return surfaceapi.Answer{}, fmt.Errorf("%w: %s", surfaceapi.ErrRefused, outcome.Refusal)
	}
	w.notice(agentrun.Notice{Status: agentrun.NoticeSubmitted, Title: task.Title, Scope: agentrun.ScopeOf(workspaceapp.Root(), outcome.WorkDir), Body: outcome.SliceNotFetched})
	return surfaceapi.Answer{Summary: outcome.Agent + " is on it", Data: map[string]any{"task": task.ID, "scope": agentrun.ScopeOf(workspaceapp.Root(), outcome.WorkDir)}}, nil
}

func (apiWorker) Schedule(ctx context.Context, _ string, task, when string) (surfaceapi.Answer, error) {
	schedules, err := apiSchedules()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	return said(schedules.ScheduleTask(ctx, task, when))
}

func (apiWorker) Unschedule(ctx context.Context, _ string, task string) (surfaceapi.Answer, error) {
	schedules, err := apiSchedules()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	return said(schedules.UnscheduleTask(ctx, task))
}

// apiSchedules is the tasks tab's schedules over the worker's data root.
func apiSchedules() (boardTaskSchedules, error) {
	dirs, err := apiDirs()
	if err != nil {
		return boardTaskSchedules{}, err
	}
	return boardTaskSchedules{library: taskLibrary(dirs.dataDir), store: taskSchedules(dirs.dataDir), now: time.Now}, nil
}

// Questions.

// questions is the board's, its answers launched for caller.
func (w apiWorker) questions(caller string) (boardQuestions, error) {
	dirs, err := apiDirs()
	if err != nil {
		return boardQuestions{}, err
	}
	return newBoardQuestions(dirs.dataDir, func(ctx context.Context, req agentrun.SessionRequest) error {
		req.Member = caller
		return w.starter.Answer(ctx, req)
	}, func(ctx context.Context, title, prompt string) (string, error) {
		saved, _, err := agentrun.SaveTask(ctx, taskLibrary(dirs.dataDir), newTaskProjector(), title, prompt,
			agentrun.OriginAPI.By(caller), time.Now())
		if err != nil {
			return "", err
		}
		started, err := w.Launch(ctx, caller, saved.ID)
		if err != nil {
			return "", fmt.Errorf("saved %s but did not start it: %w", saved.ID, err)
		}
		return "saved " + saved.ID + " and " + started.Summary, nil
	}), nil
}

func (w apiWorker) Answer(ctx context.Context, caller string, question, answer string) (surfaceapi.Answer, error) {
	questions, err := w.questions(caller)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	return said(questions.AnswerQuestion(ctx, question, answer))
}

func (w apiWorker) Dismiss(ctx context.Context, _ string, question string) (surfaceapi.Answer, error) {
	questions, err := w.questions("")
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	return said(questions.DismissQuestion(ctx, question))
}

// Sessions.

// Resume reopens a session the worker's disk holds, under the subscription
// its directory names, with message as its next turn. A session still
// running is refused: nothing this launch started is reading its input.
func (w apiWorker) Resume(ctx context.Context, caller string, id, message string) (surfaceapi.Answer, error) {
	sessions, err := workspaceSessions(ctx)
	if err != nil {
		return surfaceapi.Answer{}, unavailable(err)
	}
	var session *workspacedomain.AgentSession
	for i := range sessions {
		if sessions[i].SessionID == id {
			session = &sessions[i]
			break
		}
	}
	switch {
	case session == nil:
		return surfaceapi.Answer{}, fmt.Errorf("%w: no session in the workspace has the id %q", surfaceapi.ErrNotFound, id)
	case session.Live == workspacedomain.LivenessRunning:
		return surfaceapi.Answer{}, fmt.Errorf("%w: the session is still running, and nothing reads a message into it", surfaceapi.ErrRefused)
	}
	dir := session.Dir
	if dir == "" {
		dir = session.Path
	}
	agent := session.Agent()
	credential := ""
	if session.ConfigDir != "" {
		credential, _ = w.starter.agents.Credentials.Holding(agent, "CLAUDE_CONFIG_DIR="+session.ConfigDir)
	}
	scope := agentrun.ScopeOf(workspaceapp.Root(), dir)
	err = w.starter.Answer(ctx, agentrun.SessionRequest{
		Agent: agent, Prompt: message, WorkDir: dir, About: "resume",
		ResumeSession: id, ResumeCredential: credential, MayAsk: true, Member: caller,
		Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	w.notice(agentrun.Notice{Status: agentrun.NoticeSubmitted, Title: "resume", Scope: scope})
	return surfaceapi.Answer{Summary: "resuming the session in " + scope, Data: map[string]any{"session": id, "scope": scope}}, nil
}

// Review starts the board's v on a pull request the board lists.
func (w apiWorker) Review(ctx context.Context, caller string, repository string, number int) (surfaceapi.Answer, error) {
	repo, err := w.boardRepository(ctx, repository)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	for _, pr := range repoPullRequests(repo) {
		if pr.Number == number {
			if err := w.starter.Review(repo.Path, pr, caller); err != nil {
				return surfaceapi.Answer{}, err
			}
			return surfaceapi.Answer{Summary: fmt.Sprintf("reviewing %s#%d", repository, number)}, nil
		}
	}
	return surfaceapi.Answer{}, fmt.Errorf("%w: %s has no open pull request #%d on the board", surfaceapi.ErrNotFound, repository, number)
}

func repoPullRequests(repo workspacedomain.Repo) []workspacedomain.PullRequest {
	prs := append([]workspacedomain.PullRequest(nil), repo.PullRequests...)
	for _, branch := range repo.Branches {
		if branch.PR != nil {
			prs = append(prs, *branch.PR)
		}
	}
	return prs
}

// Overview is the cockpit's o: its first turn headless, under the worker's
// lifetime, and its session named in the notice it starts with and the one
// it ends with, for the client to resume where its terminal is once the turn
// is over — never while it runs, which would be two agents in one session.
func (w apiWorker) Overview(ctx context.Context, caller string) (surfaceapi.Answer, error) {
	var mu sync.Mutex
	var session agentrun.Resume
	err := w.starter.Answer(ctx, agentrun.SessionRequest{
		Agent: agentrun.DefaultReviewAgent, Prompt: overviewPrompt, WorkDir: workspaceapp.Root(),
		About: "overview", Tools: overviewTools, Member: caller, Stdout: io.Discard, Stderr: io.Discard,
		OnResume: func(r agentrun.Resume) {
			mu.Lock()
			session = r
			mu.Unlock()
			w.notice(agentrun.Notice{Status: agentrun.NoticeRunning, Title: "overview", Scope: ".", Resume: r})
		},
		OnDone: func(err error) {
			status := agentrun.NoticeConcluded
			if err != nil {
				status = agentrun.NoticeFailed
			}
			mu.Lock()
			r := session
			mu.Unlock()
			w.notice(agentrun.Notice{Status: status, Title: "overview", Scope: ".", Resume: r})
		},
	})
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	return surfaceapi.Answer{Summary: "an overview is running; its session is named on the events stream"}, nil
}

// Research is a dispatch with the verb as the verdict (launchScope), started
// under the worker's lifetime as Launch starts a saved task: it answers once the agent is running, naming
// the session its launch minted, and the run's end is a notice. Nobody
// steers it from here, so it may not ask. A knowledge_repository unset or
// denied is the worker's configuration, so unavailable; a refused resolution
// is a refusal.
func (w apiWorker) Research(ctx context.Context, caller, question string) (surfaceapi.Answer, error) {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return surfaceapi.Answer{}, unavailable(err)
	}
	scope, judge, err := launchScope(ctx, cfg, true)
	if err != nil {
		return surfaceapi.Answer{}, unavailable(err)
	}
	var mu sync.Mutex
	var session string
	outcome, err := w.starter.agents.Dispatch(w.starter.ctx, agentrun.DispatchRequest{
		Request: question, Inference: projectInference(cfg), Projects: scope,
		Knowledge: judge, KnowledgeProject: cfg.Dispatch.KnowledgeRepository,
		WorkspaceRoot: workspaceapp.Root(), Member: caller, Stdout: io.Discard, Stderr: io.Discard,
		OnResume: func(r agentrun.Resume) {
			mu.Lock()
			defer mu.Unlock()
			if session == "" {
				session = r.Session
			}
		},
		OnDone: w.ended("research"),
	})
	switch {
	case errors.As(err, new(agentrun.OwnerWaiting)):
		return surfaceapi.Answer{}, unavailable(err)
	case err != nil:
		return surfaceapi.Answer{}, err
	case outcome.Refused:
		return surfaceapi.Answer{}, fmt.Errorf("%w: %s", surfaceapi.ErrRefused, outcome.Refusal)
	}
	mu.Lock()
	id := session
	mu.Unlock()
	where := agentrun.ScopeOf(workspaceapp.Root(), outcome.WorkDir)
	summary := outcome.Agent + " is researching in " + where
	if id != "" {
		summary += ", session " + id
	}
	return surfaceapi.Answer{Summary: summary, Data: map[string]any{surfaceapi.ResearchSession: id, surfaceapi.ResearchScope: where}}, nil
}

// Workspace.

// boardRepository is the board's row for a slug, collected as the board
// collects it, with the pull requests it draws where the GitHub source is on.
func (w apiWorker) boardRepository(ctx context.Context, slug string) (workspacedomain.Repo, error) {
	board, err := newBoardSource(w.kept).Collect(ctx)
	if err != nil {
		return workspacedomain.Repo{}, unavailable(err)
	}
	for _, repo := range board.Repos {
		if repo.Slug() == slug {
			if repo.Err != nil {
				return workspacedomain.Repo{}, fmt.Errorf("%w: %s could not be read", surfaceapi.ErrUnavailable, slug)
			}
			return repo, nil
		}
	}
	return workspacedomain.Repo{}, fmt.Errorf("%w: no repository in the workspace is %q", surfaceapi.ErrNotFound, slug)
}

func branchOf(repo workspacedomain.Repo, name string) (workspacedomain.Branch, error) {
	for _, branch := range repo.Branches {
		if branch.Name == name {
			return branch, nil
		}
	}
	return workspacedomain.Branch{}, fmt.Errorf("%w: %s has no branch %q", surfaceapi.ErrNotFound, repo.Slug(), name)
}

// RemoveWorktree is x: RemovableWorktree first, at the band the board would
// draw the row in, then `git worktree remove` without --force.
func (w apiWorker) RemoveWorktree(ctx context.Context, _ string, repository, name string) (surfaceapi.Answer, error) {
	repo, err := w.boardRepository(ctx, repository)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	branch, err := branchOf(repo, name)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	if err := workspacedomain.RemovableWorktree(repo, branch, branch.Band(time.Now(), workspacedomain.DefaultPolicy())); err != nil {
		return surfaceapi.Answer{}, apiError(err)
	}
	if err := gitworktree.New().Remove(ctx, repo.Path, branch.Worktree.Path); err != nil {
		return surfaceapi.Answer{}, err
	}
	return surfaceapi.Answer{Summary: "removed the worktree of " + repository + "'s " + name}, nil
}

// DeleteBranch is p: only where DeletableBranch agrees, and only once no
// worktree holds the branch, which is x's to remove first.
func (w apiWorker) DeleteBranch(ctx context.Context, _ string, repository, name string) (surfaceapi.Answer, error) {
	repo, err := w.boardRepository(ctx, repository)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	branch, err := branchOf(repo, name)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	if branch.Worktree != nil {
		return surfaceapi.Answer{}, fmt.Errorf("%w: %s is checked out at %s; remove the worktree first",
			surfaceapi.ErrRefused, name, filepath.Base(branch.Worktree.Path))
	}
	if err := workspacedomain.DeletableBranch(branch); err != nil {
		return surfaceapi.Answer{}, apiError(err)
	}
	if err := gitworktree.New().DeleteBranch(ctx, repo.Path, name); err != nil {
		return surfaceapi.Answer{}, err
	}
	return surfaceapi.Answer{Summary: "deleted " + repository + "'s " + name}, nil
}

// Loop.

// Pacing is the header's button, one press per change. Lifting is refused
// where nothing written holds the loop: a quota-floor hold is measured, and
// there is nothing to lift. A hold's words are the integrator's grammar, and
// its answer says what it holds for and why, and when a boost outranks it.
func (apiWorker) Pacing(ctx context.Context, _ string, change surfaceapi.PacingChange, hold string) (surfaceapi.Answer, error) {
	var (
		state tui.LoopPacing
		err   error
	)
	switch change {
	case surfaceapi.PacingBoost:
		state, err = launchPacing{}.StartBoost(ctx)
	case surfaceapi.PacingUnboost:
		state, err = launchPacing{}.StopBoost(ctx)
	case surfaceapi.PacingHold:
		now := time.Now()
		after, err := pacingState().Update(ctx, func(p workloopdomain.Pacing) workloopdomain.Pacing {
			held, why := workloopdomain.HoldWords(strings.Fields(hold))
			return p.OperatorHold(now, held, why)
		})
		if err != nil {
			return surfaceapi.Answer{}, err
		}
		summary := fmt.Sprintf("held the loop for %dm", minutesUp(after.HoldUntil.Sub(now)))
		if after.HoldReason != "" {
			summary += ": " + after.HoldReason
		}
		if after.Boosted(now) {
			summary += "; the live boost outranks it until it ends"
		}
		return surfaceapi.Answer{Summary: summary, Data: map[string]any{"pacing": loopPacingOf(after, now)}}, nil
	case surfaceapi.PacingLift:
		held := false
		_, err = pacingState().Update(ctx, func(p workloopdomain.Pacing) workloopdomain.Pacing {
			held = !p.HoldUntil.IsZero()
			return p.Lift()
		})
		if err == nil && !held {
			return surfaceapi.Answer{}, fmt.Errorf("%w: nothing written holds the loop; a quota-floor hold is measured, so there is nothing to lift", surfaceapi.ErrRefused)
		}
		return said("lifted the hold", err)
	}
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	return surfaceapi.Answer{Summary: string(change), Data: map[string]any{"pacing": state}}, nil
}

// Dictation.

// Dictate is a desk's recording on the worker: kept under the data root as
// a recording handed to `recording-clean` would be, transcribed and
// corrected against this operator's vocabulary, then sent where it was
// asked. Each records the run its terminal verb would, under that verb's tool; a
// dispatch records none of its own, its launch's being the one.
func (w apiWorker) Dictate(ctx context.Context, caller string, want surfaceapi.Want, rec surfaceapi.Recording) (surfaceapi.Dictated, error) {
	dirs, err := apiDirs()
	if err != nil {
		return surfaceapi.Dictated{}, err
	}
	path, err := keepRecording(dirs.dataDir, rec)
	if err != nil {
		return surfaceapi.Dictated{}, err
	}
	tool := map[surfaceapi.Want]string{
		surfaceapi.WantRoute: "mario dictate-route", surfaceapi.WantDispatch: "mario dictate-dispatch",
		surfaceapi.WantText: "mario dictate",
	}[want]
	if want == surfaceapi.WantTranscript {
		return transcribeRecording(ctx, caller, path)
	}
	startedAt := time.Now().UTC()
	correction, err := dictateWords(ctx, path, progress.Nop{})
	if err != nil {
		return surfaceapi.Dictated{}, recordDictation(ctx, caller, tool, path, startedAt, recordingRefusal(err))
	}
	words := correction.Words()
	done := surfaceapi.Dictated{Destination: want, Text: words}
	if correction.Declined != "" {
		done.Note = "correction declined (" + correction.Declined + "); the raw words"
	}
	if words == "" {
		return done, recordDictation(ctx, caller, tool, path, startedAt, nil)
	}
	block := correction.Provenance()
	done.Provenance = &block
	if want == surfaceapi.WantRoute {
		routing := routeDictation(ctx, words)
		done.Destination = surfaceapi.WantTask
		if routing.Target == llmapp.TargetDispatch {
			done.Destination = surfaceapi.WantDispatch
		}
		if routing.Declined != "" {
			done.Note = strings.TrimSpace(done.Note + " routing declined (" + routing.Declined + "); writing it down")
		}
	}
	switch done.Destination {
	case surfaceapi.WantText:
		return done, recordDictation(ctx, caller, tool, path, startedAt, nil)
	case surfaceapi.WantDispatch:
		var out strings.Builder
		if err := dispatchWords(ctx, caller, words, &out, io.Discard); err != nil {
			return done, apiDispatchError(err)
		}
		done.Applied, done.Detail = true, strings.TrimSpace(out.String())
		return done, nil
	}
	saved, projection, err := agentrun.SaveTask(ctx, taskLibrary(dirs.dataDir), newTaskProjector(), "", words, agentrun.OriginAPI.By(caller), time.Now())
	if err := recordDictation(ctx, caller, tool, path, startedAt, err); err != nil {
		return done, err
	}
	done.Applied, done.Detail = true, "saved "+saved.ID+projectedAs(projection)
	if note := projectionNote(projection); note != "" {
		done.Note = strings.TrimSpace(done.Note + " " + note)
	}
	return done, nil
}

// transcribeRecording is `recording-transcribe` over a kept recording, raw
// and corrected against nothing, answered as a typed transcript note.
func transcribeRecording(ctx context.Context, caller, path string) (surfaceapi.Dictated, error) {
	f, err := os.Open(path) //nolint:gosec // a path keepRecording just wrote under the data root
	if err != nil {
		return surfaceapi.Dictated{}, err
	}
	defer func() { _ = f.Close() }()
	transcript, err := transcribeRecorded(ctx, caller, "api recording-transcribe", f, filepath.Base(path))
	if err != nil {
		return surfaceapi.Dictated{}, recordingRefusal(err)
	}
	return surfaceapi.Dictated{Destination: surfaceapi.WantTranscript, Text: transcribeapp.RenderNote(transcript)}, nil
}

// releaseRepository is where `cappy upgrade`'s releases are published, as
// owner/name: CAPPY_RELEASE_REPOSITORY, so moving the repository is the
// worker's configuration and not a release of its own.
func releaseRepository() string {
	if repo := os.Getenv("CAPPY_RELEASE_REPOSITORY"); repo != "" {
		return repo
	}
	return "morris-frank/cappy"
}

// releaseAPI is GitHub's REST API; a variable so a test can stand in for it.
var releaseAPI = "https://api.github.com"

// ReleaseFile reads a file of the latest release with this worker's GitHub
// token: the repository is private, and the desk asking holds no credential.
// Each file served is logged with its caller and release, which is how
// "every desk has fetched vN" is read before a step that needs it.
func (apiWorker) ReleaseFile(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	token := githubToken()
	if token == "" {
		return nil, 0, fmt.Errorf("%w: this worker has no GitHub token (%s) to read a release with",
			surfaceapi.ErrUnavailable, strings.Join(githubCredentialNames, ", "))
	}
	release := selfupdate.GitHubRelease{
		Repository: releaseRepository(), Token: token, API: releaseAPI,
		Client: httpx.New(httpx.WithResponseHeaderTimeout(time.Minute)),
	}
	body, size, version, err := release.Open(ctx, name)
	switch {
	case errors.Is(err, selfupdate.ErrNoReleaseFile):
		return nil, 0, fmt.Errorf("%w: %w", surfaceapi.ErrNotFound, err)
	case err != nil:
		return nil, 0, unavailable(err)
	}
	caller, _ := surfaceapi.CallerFrom(ctx)
	slog.InfoContext(ctx, "release: a file served", "caller", caller, "asset", name, "version", version)
	return body, size, nil
}

// Speak and Explain are serve_api_speech.go's bindings, answering the audio a
// desk plays.
func (apiWorker) Speak(ctx context.Context, caller string, text string) (surfaceapi.Audio, error) {
	audio, name, err := apiSpeech{}.Speak(ctx, caller, text)
	return spokenAudio(audio, name, speechRefusal(err))
}

func (apiWorker) Explain(ctx context.Context, caller string, text string) (surfaceapi.Audio, error) {
	audio, name, script, err := apiExplanation{}.Explain(ctx, caller, text)
	spoken, err := spokenAudio(audio, name, speechRefusal(err))
	spoken.Script = script
	return spoken, err
}

// spokenAudio is the API's answer for speech named as a file, its format the
// name's extension, and a WAV answered as MP3: a desk keeps it, and a WAV is
// three times the bytes to carry and keep (speak/adapter/mp3's doc). An
// error, or any other format, passes through unchanged.
func spokenAudio(raw []byte, name string, err error) (surfaceapi.Audio, error) {
	audio := surfaceapi.Audio{Bytes: raw, Format: strings.TrimPrefix(filepath.Ext(name), ".")}
	if err != nil || audio.Format != "wav" {
		return audio, err
	}
	encoded, err := mp3.FromWAV(audio.Bytes)
	if err != nil {
		return surfaceapi.Audio{}, err
	}
	audio.Bytes, audio.Format = encoded, "mp3"
	return audio, nil
}

// speechRefusal keeps the speech model's refusal of the text a refusal, so
// the caller is told its words rather than that the operation failed.
func speechRefusal(err error) error {
	if errors.Is(err, speakapp.ErrRejected) {
		return fmt.Errorf("%w: %w", surfaceapi.ErrRefused, err)
	}
	return err
}

// recordingRefusal keeps a provider's refusal of the recording a refusal, as
// speechRefusal does for speech, so the caller is told the provider's words
// rather than that the operation failed, and a tool this worker lacks to
// prepare it, ffmpeg, unavailable in words naming it; any other failure stays
// redacted.
func recordingRefusal(err error) error {
	if errors.Is(err, transcribeapp.ErrRefused) || errors.Is(err, dictateapp.ErrRefused) {
		return fmt.Errorf("%w: %w", surfaceapi.ErrRefused, err)
	}
	if errors.Is(err, transcribeapp.ErrUnavailable) {
		return unavailable(err)
	}
	return err
}

// recordDictation writes the one run a dictation that launched nothing owes,
// and answers failure itself where there was one, so the caller is told it.
func recordDictation(ctx context.Context, caller, tool, path string, startedAt time.Time, failure error) error {
	recorder, err := newRecorder()
	if err != nil {
		return errors.Join(failure, err)
	}
	rec := runlogapp.Record{
		Tool: tool, InvocationSummary: "cappy-worker watch: api " + strings.TrimPrefix(tool, "mario "),
		StartedAt: startedAt, FinishedAt: time.Now().UTC(), Inputs: describeInput(ctx, path), Member: caller,
	}
	if failure != nil {
		_, err = recorder.RecordFailed(ctx, rec, rundomain.RunError{Code: "api_dictation_failed", Message: failure.Error()})
		return errors.Join(failure, err)
	}
	_, err = recorder.RecordCompleted(ctx, rec)
	return err
}

// apiDispatchError keeps dispatch's refusal a refusal: it exits 1 with the
// scoping's own words, which the caller acts on.
func apiDispatchError(err error) error {
	var exit *cli.ExitError
	if errors.As(err, &exit) && exit.Code() == exitCapabilityFailure {
		return fmt.Errorf("%w: %w", surfaceapi.ErrRefused, err)
	}
	return err
}

// keepRecording writes an upload under the data root, create-only, where a
// run's input reference can name it.
func keepRecording(dataDir string, rec surfaceapi.Recording) (string, error) {
	dir := filepath.Join(dataDir, "recordings")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, time.Now().UTC().Format("20060102T150405.000000000Z")+recordingExtension(rec.ContentType))
	staged, err := atomicfile.Stage(path, rec.Body, 0o600)
	if err != nil {
		return "", err
	}
	return path, atomicfile.Publish(staged)
}

func recordingExtension(contentType string) string {
	switch {
	case strings.Contains(contentType, "wav"):
		return ".wav"
	case strings.Contains(contentType, "ogg"), strings.Contains(contentType, "opus"):
		return ".ogg"
	case strings.Contains(contentType, "mpeg"), strings.Contains(contentType, "mp3"):
		return ".mp3"
	case strings.Contains(contentType, "mp4"), strings.Contains(contentType, "m4a"):
		return ".m4a"
	case strings.Contains(contentType, "webm"):
		return ".webm"
	}
	return ".audio"
}

// Events a launch the API started owes: its start was said by its answer,
// its end is said here.
func (w apiWorker) notice(n agentrun.Notice) { publishNotice(w.events, n) }

func (w apiWorker) ended(title string) func(error) {
	return func(err error) {
		status := agentrun.NoticeConcluded
		if err != nil {
			status = agentrun.NoticeFailed
		}
		w.notice(agentrun.Notice{Status: status, Title: title})
	}
}

// Claude tokens: agentrun's use cases for the caller alone.

// errNoTokenStore is a worker with no Secret Manager to keep a token in.
var errNoTokenStore = fmt.Errorf("%w: this worker keeps no Claude token: %s names no Secret Manager project",
	surfaceapi.ErrUnavailable, envSecretsProject)

func (w apiWorker) ShowClaudeToken(ctx context.Context, caller string) (agentrun.StoredClaudeToken, error) {
	if w.tokens == nil {
		return agentrun.StoredClaudeToken{}, errNoTokenStore
	}
	shown, err := agentrun.ShowClaudeToken(ctx, w.tokens, caller)
	return shown, apiError(err)
}

func (w apiWorker) SetClaudeToken(ctx context.Context, caller string, token secrets.Value) error {
	if w.tokens == nil {
		return errNoTokenStore
	}
	return apiError(agentrun.SetClaudeToken(ctx, w.tokens, caller, token))
}

func (w apiWorker) DeleteClaudeToken(ctx context.Context, caller string) error {
	if w.tokens == nil {
		return errNoTokenStore
	}
	return apiError(agentrun.DeleteClaudeToken(ctx, w.tokens, caller))
}

// quotaSkew is how far ahead of this clock a pushed reading may be taken: a
// desk's clock a little fast is a reading, one far ahead would stand over
// every newer measurement until the time it names.
const quotaSkew = 5 * time.Minute

// PushQuota keeps a desk's reading of one account as evidence measured there,
// its source and ReadAt its own, unless a newer reading is kept already.
func (w apiWorker) PushQuota(_ context.Context, caller, reading string) (surfaceapi.Answer, error) {
	if w.usage == nil {
		return surfaceapi.Answer{}, unavailable(errors.New("this worker keeps no quota readings"))
	}
	account, q, err := adapter.ParseQuotaReading([]byte(reading))
	if err != nil {
		return surfaceapi.Answer{}, fmt.Errorf("%w: the reading is not a quota reading: %w", surfaceapi.ErrInvalid, err)
	}
	if q.ReadAt.After(time.Now().Add(quotaSkew)) {
		return surfaceapi.Answer{}, fmt.Errorf("%w: the reading was taken at %s, ahead of this worker's clock", surfaceapi.ErrInvalid, q.ReadAt.Format(time.RFC3339))
	}
	kept, err := w.usage.Record(account, q)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	slog.Info("api: a quota reading pushed", "caller", caller, "account", account, "source", q.Source, "read_at", q.ReadAt, "kept", kept)
	summary := "kept " + account + "'s reading from the " + q.Source
	if !kept {
		summary = account + "'s kept reading is as new or newer; this one is not kept"
	}
	return surfaceapi.Answer{Summary: summary, Data: map[string]any{"account": account, "kept": kept}}, nil
}
