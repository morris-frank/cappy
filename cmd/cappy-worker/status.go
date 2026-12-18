package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/filestamp"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/steptrace"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// upstreamLabel is a branch against its upstream, in words.
func upstreamLabel(branch domain.Branch) string {
	switch {
	case branch.Upstream == nil:
		return "no upstream"
	case branch.Upstream.Gone:
		return "upstream gone"
	default:
		return fmt.Sprintf("ahead %d, behind %d", branch.Upstream.Ahead, branch.Upstream.Behind)
	}
}

// boardTaskDrafter is the tasks tab's model: llm's TaskDrafter over the
// OpenRouter key, resolved per draft as correctDictation resolves it. No key
// is a declined draft of the words, never a form that cannot save.
type boardTaskDrafter struct{}

func (boardTaskDrafter) DraftTask(ctx context.Context, words string) tui.TaskDraft {
	var draft llmapp.TaskDraft
	if apiKey, err := secrets.Resolve(openrouterCredentialNames...); err != nil {
		draft = llmapp.DeclinedDraft(words, err.Error())
	} else {
		draft = llmapp.NewTaskDrafter(newCompleter(apiKey)).Draft(ctx, words)
	}
	return tui.TaskDraft{Title: draft.Title, Prompt: draft.SavedPrompt(), Note: draft.Declined}
}

// DraftTasks is DraftTask over a set of lines, drafted in one pass.
func (boardTaskDrafter) DraftTasks(ctx context.Context, lines []string) []llmapp.TaskDraft {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return llmapp.NewTaskDrafter(declining{err}).DraftTasks(ctx, lines)
	}
	return llmapp.NewTaskDrafter(newCompleter(apiKey)).DraftTasks(ctx, lines)
}

// declining is a completer that cannot be reached, so a drafter over it
// declines each line with why.
type declining struct{ err error }

func (d declining) Complete(context.Context, string, string) (string, error) { return "", d.err }

// boardTaskStates is the tasks tab: the task library, each task's state
// decided by the queue's own reconciliation of started/ against the run log.
//
// A saved task and a claim are joined by id — the library's slug and the id a
// queue file carries after its date — because that is the one identity the
// two share. Nothing in cappy queues a library task under its own id today:
// chat launches one under its message's id, so on this machine every task is
// saved until something does.
//
// A task the library records done — `cappy-worker backlog finish`'s mark — is done
// with its pull request whatever the queue said, and even where the queue
// could not answer: the mark is a recorded fact and needs no run log.
type boardTaskStates struct {
	library agentrun.TaskLibrary
	queue   adapter.Queue // Outcomes is the run log; nil when it would not open
}

func (s boardTaskStates) TaskStates(ctx context.Context) (tui.TaskList, error) {
	saved, err := s.library.List()
	if err != nil {
		return tui.TaskList{}, fmt.Errorf("status: read the task library: %w", err)
	}
	claims, stateErr := s.claims(ctx)

	list := tui.TaskList{Tasks: make([]tui.LibraryTask, 0, len(saved)), StateErr: stateErr}
	for _, task := range saved {
		state := tui.TaskStateUnknown
		switch {
		case task.IsDone():
			state = tui.TaskDone
		case stateErr == nil:
			state = tui.TaskSaved
			if claimed, ok := claims[task.ID]; ok {
				state = claimed
			}
		}
		list.Tasks = append(list.Tasks, tui.LibraryTask{ID: task.ID, Title: task.Title, Created: task.Created, State: state, PullRequest: task.PullRequest, Origin: string(task.Origin), Prompt: task.Prompt})
	}
	return list, nil
}

// keptTaskStates is the tasks tab's states as last read, kept across a
// worker's board reads: reading them lists the whole library and asks the run
// log about every claim, and a board read is a desk's every few seconds. They
// are read again only when what they read moved — the library, the queue or
// the run log — by a stamp of their files taken before the read, so a read
// that starts after a save, a claim or a run recorded sees it, never a timer.
// States the run log could not answer are not kept: it may answer next time.
type keptTaskStates struct {
	mu    sync.Mutex
	stamp string // "" when nothing is held
	list  tui.TaskList
}

// states is s's states, those held where none of dirs moved. dirs is every
// directory s reads: the library's, the queue's and the run log's, and a ""
// among them — a run log in a bucket, not on this disk — keeps nothing, as a
// nil k does.
func (k *keptTaskStates) states(ctx context.Context, s boardTaskStates, dirs ...string) (tui.TaskList, error) {
	if k == nil || slices.Contains(dirs, "") {
		return s.TaskStates(ctx)
	}
	stamp := filestamp.New(time.Now())
	var stampErr error
	for _, dir := range dirs {
		stampErr = errors.Join(stampErr, stamp.Tree(dir, nil))
	}
	sum, settled := stamp.Sum()

	k.mu.Lock()
	defer k.mu.Unlock()
	if stampErr == nil && k.stamp == sum {
		steptrace.Count(ctx, "tasks.hit")
		return tui.TaskList{Tasks: slices.Clone(k.list.Tasks)}, nil
	}
	steptrace.Count(ctx, "tasks.miss")
	list, err := s.TaskStates(ctx)
	k.stamp = ""
	if err == nil && list.StateErr == nil && stampErr == nil && settled {
		k.stamp, k.list = sum, tui.TaskList{Tasks: slices.Clone(list.Tasks)}
	}
	return list, err
}

// boardTaskDeleter is the tasks tab's d, through agentrun's DeletableTask and
// DeleteTask, so what counts as a task somebody acted on is the agent
// context's rule and not the tab's.
type boardTaskDeleter struct {
	library   agentrun.TaskLibrary
	schedules adapter.Schedules
	runs      boardTaskRuns
}

func (d boardTaskDeleter) DeleteTask(ctx context.Context, task string) (string, error) {
	deleted, err := agentrun.DeleteTask(ctx, d.library, d.schedules, adapter.FireMarks(d.schedules), d.runs, task)
	if err != nil {
		return "", err
	}
	return "deleted " + deleted.ID, nil
}

// boardTaskRuns is agentrun.TaskRuns: a claim the queue holds under the task's
// id, read as the tab reads its states, or an agent launch the run log
// recorded over the prompt's bytes. A chat pick is claimed under its
// message's id, so it is the second that finds one.
type boardTaskRuns struct {
	queue  adapter.Queue
	finder *runlogapp.Finder // nil when the run log would not open
}

func (r boardTaskRuns) Ran(ctx context.Context, task agentrundomain.SavedTask) (bool, error) {
	if r.finder == nil {
		return false, errors.New("the run log would not open; whether the task ran is unknown")
	}
	claims, err := boardTaskStates{queue: r.queue}.claims(ctx)
	if err != nil {
		return false, err
	}
	if _, claimed := claims[task.ID]; claimed {
		return true, nil
	}
	runs, err := r.finder.FindConsumers(ctx, contenthash.String(task.Prompt))
	if err != nil {
		return false, err
	}
	for _, run := range runs {
		if run.Tool == agentrun.ToolAgentLaunch {
			return true, nil
		}
	}
	return false, nil
}

// claims is the queue's Recover with its drain withheld, so the screen removes
// nothing.
//
// Recover drains a claim whose launch the run log recorded — it removes the
// file as it reports it done — and this screen must write nothing. So the
// queue is handed a run log that remembers each real answer and tells the
// queue "not finished": Recover still lists, parses, hashes and asks exactly
// as it always does, and what it would have drained is kept. The rejected
// alternative is copying Recover's join here, which would be a second answer
// to "has this claim finished" free to disagree with the queue's.
// TestTheTaskLibraryScreenAgreesWithTheQueueAndDrainsNothing holds both.
func (s boardTaskStates) claims(ctx context.Context) (map[string]tui.TaskState, error) {
	if s.queue.Outcomes == nil {
		return nil, errors.New("the queue has no run log")
	}
	seen := &withheldOutcomes{inner: s.queue.Outcomes, finished: map[string]bool{}}
	queue := s.queue
	queue.Outcomes = seen
	tasks, err := queue.Recover(ctx)
	if err != nil {
		return nil, err
	}

	// A task is done when every claim of its id is — the same id can be
	// queued twice on two days. A claim the run log was never asked about is
	// one Recover could not hash, which it counts as started: unreadable is
	// not finished, so it is not counted done here either.
	claimed, done := map[string]int{}, map[string]int{}
	for _, task := range tasks {
		claimed[task.ID]++
	}
	for location, finished := range seen.finished {
		if task, err := agentrundomain.ParseTaskFilename(filepath.Base(location)); err == nil && finished {
			done[task.ID]++
		}
	}
	states := make(map[string]tui.TaskState, len(claimed))
	for id, n := range claimed {
		states[id] = tui.TaskRunning
		if done[id] == n {
			states[id] = tui.TaskDone
		}
	}
	return states, nil
}

// withheldOutcomes is the run log as boardTaskStates hands it to the queue:
// every answer is kept, and none is passed on as "finished".
type withheldOutcomes struct {
	inner    agentrun.LaunchOutcomes
	finished map[string]bool
}

func (w *withheldOutcomes) ConsumedBy(ctx context.Context, tool, location, hash string) (bool, error) {
	done, err := w.inner.ConsumedBy(ctx, tool, location, hash)
	if err != nil {
		return false, err
	}
	w.finished[location] = done
	return false, nil
}
