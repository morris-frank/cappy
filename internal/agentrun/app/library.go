package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// TaskLibrary is the port for tasks written down but not run: it holds work a
// human will choose later, and saving to it launches nothing, so "saved" never
// reads as "will run".
type TaskLibrary interface {
	Save(task domain.SavedTask) error
	List() ([]domain.SavedTask, error)
	Get(id string) (domain.SavedTask, bool, error)
	Delete(id string) error
}

// TaskProjector projects a saved task downstream, to somewhere people who do
// not run cappy can see it. It is one-way by construction: there is no method
// that reads, so nothing downstream can become the answer to what cappy holds.
// The library is the record; a projection is a copy of it.
//
// agentrun does not know what the tracker is — the composition root binds one
// (internal/linear today) and adapts SavedTask to that context's own value,
// because a context never imports another's domain types.
type TaskProjector interface {
	ProjectTask(ctx context.Context, task domain.SavedTask) (ref string, err error)
}

// TaskProjection is what the projection did, or why it did not. It travels
// beside the task rather than in an error, because a task that was saved was
// saved: see SaveTask.
type TaskProjection struct {
	Ref  string // what the task reached, when it reached something
	Note string // why it did not, when it did not

	// Attempted separates "nothing is configured" from "the tracker refused".
	// They are one field's worth of difference and two different things to
	// tell an operator: the first is the ordinary case on a machine that
	// projects nowhere, and the second is a projection somebody is expecting
	// that did not happen.
	Attempted bool
}

// TaskOrigin is domain.TaskOrigin, named here so a surface that may import
// this package and not the domain can say where its task came from.
type TaskOrigin = domain.TaskOrigin

const (
	OriginTerminal   = domain.OriginTerminal
	OriginMicrophone = domain.OriginMicrophone
	OriginBoard      = domain.OriginBoard
	OriginTelegram   = domain.OriginTelegram
	OriginChatReply  = domain.OriginChatReply
	OriginAPI        = domain.OriginAPI
	OriginLoop       = domain.OriginLoop
	OriginSlack      = domain.OriginSlack
)

// SaveTask derives a saved task's title and id from prompt, stores it with
// the origin its caller names, and projects it. One place, so the CLI, the TUI, and the Telegram composer
// cannot disagree about what a saved task's id is — or about whether saving
// one is visible anywhere else.
//
// A save never replaces a task the library holds: words whose title slugs
// alike take the first free id, <slug>-2, <slug>-3 and on, and the task
// returned carries the id it was stored under, for every surface to report.
//
// The projection NEVER fails a save. A nil projector (which is what an absent
// credential resolves to) and a tracker that refused are both a note on the
// result and nothing more: the task is on disk either way, and a task somebody
// wrote down must not stop being written down for want of a token.
func SaveTask(ctx context.Context, lib TaskLibrary, projector TaskProjector, title, prompt string, origin TaskOrigin, now time.Time, opts ...SaveOption) (domain.SavedTask, TaskProjection, error) {
	task, err := domain.NewSavedTask(title, prompt, origin, now)
	if err != nil {
		return domain.SavedTask{}, TaskProjection{}, err
	}
	for _, opt := range opts {
		opt(&task)
	}
	if task.ID, err = freeTaskID(lib, task.ID); err != nil {
		return domain.SavedTask{}, TaskProjection{}, err
	}
	if err := lib.Save(task); err != nil {
		return domain.SavedTask{}, TaskProjection{}, err
	}
	return task, projectTask(ctx, projector, task), nil
}

// SaveOption is what a save may say beyond its words and origin.
type SaveOption func(*domain.SavedTask)

// Shared releases the task to the team when shared is true, so it names no
// owner: the one place Task.Shared is set. A task is its member's unless its
// submitter asked otherwise, on whichever surface offers the ask.
func Shared(shared bool) SaveOption {
	return func(t *domain.SavedTask) { t.Shared = shared }
}

// Idle asks that the task start only while the loop's demand is low: the one
// place Task.Idle is set.
func Idle(idle bool) SaveOption {
	return func(t *domain.SavedTask) { t.Idle = idle }
}

// Review holds the task's pull requests for a person to merge: the one place
// Task.Review is set.
func Review(review bool) SaveOption {
	return func(t *domain.SavedTask) { t.Review = review }
}

// freeTaskID is id if the library holds no task under it, else the first
// id-N (N from 2) it does not hold, id cut back so the result stays within
// domain.SavedTaskIDMaxLen.
func freeTaskID(lib TaskLibrary, id string) (string, error) {
	for n := 1; ; n++ {
		candidate := id
		if n > 1 {
			suffix := fmt.Sprintf("-%d", n)
			base := []rune(id)
			for len(string(base))+len(suffix) > domain.SavedTaskIDMaxLen {
				base = base[:len(base)-1]
			}
			candidate = strings.TrimRight(string(base), "-") + suffix
		}
		_, held, err := lib.Get(candidate)
		if err != nil {
			return "", err
		}
		if !held {
			return candidate, nil
		}
	}
}

// ErrUnknownSavedTask refuses a done mark or a schedule for a slug the
// library does not hold.
var ErrUnknownSavedTask = errors.New("agentrun: no saved task has that id")

// MarkTaskDone records the saved task id as done by pullRequest, beside
// SaveTask because it is the other write to the library and the one place a
// task's done state is written. A task already done by the same pull request is
// a no-op: nothing is written and nothing projected.
//
// A done task moves its issue to completed through the tracker's finish path,
// and that projection NEVER fails the mark, for SaveTask's reason: a nil
// finisher (an absent credential) is silence, and a refusal is a note.
// The library writes the mark through atomicfile as a save does, and the
// tracker finds the task's Linear issue by its marker and moves it to the
// team's first completed state.
func MarkTaskDone(ctx context.Context, lib TaskLibrary, finisher TaskFinisher, id, pullRequest string, now time.Time) (domain.SavedTask, TaskProjection, error) {
	task, err := savedTask(lib, id)
	if err != nil {
		return domain.SavedTask{}, TaskProjection{}, err
	}
	done, changed, err := task.MarkDone(pullRequest, now)
	if err != nil || !changed {
		return done, TaskProjection{}, err
	}
	if err := lib.Save(done); err != nil {
		return domain.SavedTask{}, TaskProjection{}, err
	}
	if finisher == nil {
		return done, TaskProjection{}, nil
	}
	ref, err := finisher.ProjectFinished(ctx, domain.Task{ID: done.ID, Prompt: done.Prompt, Status: domain.StatusDone})
	return done, attempted(ref, err, "done"), nil
}

// TaskRuns answers whether any agent launch ran the saved task: a claim the
// queue holds under its id, or a run the run log recorded over its prompt's
// bytes. Byte-identical words launched some other way count too, which errs
// towards keeping the task.
type TaskRuns interface {
	Ran(ctx context.Context, task domain.SavedTask) (bool, error)
}

// ErrTaskExecuted refuses deleting a saved task something has acted on.
var ErrTaskExecuted = errors.New("agentrun: the task has been acted on")

// DeletableTask is the saved task id if deleting it would lose nothing but its
// words: not done, not scheduled, no schedule of it ever fired, and no launch
// ever ran it. Anything else is ErrTaskExecuted naming which, and a question
// that could not be answered is its error, since unknown is not unexecuted.
func DeletableTask(ctx context.Context, lib TaskLibrary, schedules ScheduleStore, marks ScheduleMarks, runs TaskRuns, id string) (domain.SavedTask, error) {
	task, err := savedTask(lib, id)
	if err != nil {
		return domain.SavedTask{}, err
	}
	if task.IsDone() {
		return task, fmt.Errorf("%w: %s is done", ErrTaskExecuted, id)
	}
	if _, found, err := schedules.Get(id); err != nil || found {
		return task, refusal(err, "%w: %s is scheduled; unschedule it first", id)
	}
	if _, found, err := marks.Last(id); err != nil || found {
		return task, refusal(err, "%w: %s has been fired by a schedule", id)
	}
	if ran, err := runs.Ran(ctx, task); err != nil || ran {
		return task, refusal(err, "%w: %s has been launched", id)
	}
	return task, nil
}

// DeleteTask forgets the saved task id, which DeletableTask must allow first;
// it answers what was forgotten. Its tracker issue, if one was projected, is
// left where it is: the projection is downstream only.
func DeleteTask(ctx context.Context, lib TaskLibrary, schedules ScheduleStore, marks ScheduleMarks, runs TaskRuns, id string) (domain.SavedTask, error) {
	task, err := DeletableTask(ctx, lib, schedules, marks, runs, id)
	if err != nil {
		return domain.SavedTask{}, err
	}
	if err := lib.Delete(id); err != nil {
		return domain.SavedTask{}, err
	}
	return task, nil
}

// refusal is err where a read failed, and ErrTaskExecuted in format's words
// where it answered.
func refusal(err error, format, id string) error {
	if err != nil {
		return err
	}
	return fmt.Errorf(format, ErrTaskExecuted, id)
}

func projectTask(ctx context.Context, projector TaskProjector, task domain.SavedTask) TaskProjection {
	if projector == nil {
		return TaskProjection{Note: "no tracker configured; saved here only"}
	}
	ref, err := projector.ProjectTask(ctx, task)
	return attempted(ref, err, "saved")
}

// attempted is a projection that was tried, said the same way whether it was a
// save or a claim that tried it.
func attempted(ref string, err error, done string) TaskProjection {
	if err != nil {
		return TaskProjection{Note: "not projected (" + err.Error() + "); " + done + " here only", Attempted: true}
	}
	return TaskProjection{Ref: ref, Attempted: true}
}

// PromptRewriter is the port that turns a terse request into a fuller task
// brief. It is optional everywhere and advisory always — see RewritePrompt.
// agentrun does not know which agent answers; the composition root binds one
// from the agent context (internal/agentrun).
type PromptRewriter interface {
	Complete(ctx context.Context, prompt, schema string) ([]byte, error)
}

// RewriteRequest is what the rewriter is told about the task. Nothing here
// is invented: the project name and folders come from resolved
// configuration, never from the request text.
type RewriteRequest struct {
	Prompt  string
	Project string
	Folders []string
}

// RewriteResult keeps both texts. Original is retained rather than
// overwritten so a rewritten submission never loses what the human actually
// asked for — a rewrite is a derived artefact, and the request is the
// measurement it derives from.
type RewriteResult struct {
	Original  string
	Prompt    string // Original when Rewritten is false
	Rewritten bool
	Note      string // why a rewrite did not happen, when it did not
}

// RewritePrompt asks the rewriter for a fuller brief and NEVER blocks a
// submission on it: a missing rewriter, a failed agent call, an empty
// answer, or a suspiciously short one all fall back to the original prompt
// with a note saying so. A submission the human made must not be lost to an
// optional enhancement.
func RewritePrompt(ctx context.Context, rewriter PromptRewriter, req RewriteRequest) RewriteResult {
	fallback := func(note string) RewriteResult {
		return RewriteResult{Original: req.Prompt, Prompt: req.Prompt, Note: note}
	}
	if rewriter == nil {
		return fallback("no rewriter configured; sent as written")
	}
	out, err := rewriter.Complete(ctx, rewritePrompt(req), "")
	if err != nil {
		return fallback("rewrite unavailable (" + err.Error() + "); sent as written")
	}
	rewritten := strings.TrimSpace(string(out))
	if len(rewritten) < len(req.Prompt) {
		// A rewrite that says less than the request is a truncation or a
		// refusal, not an improvement. Keep the request.
		return fallback("rewrite returned less than was asked; sent as written")
	}
	return RewriteResult{Original: req.Prompt, Prompt: rewritten, Rewritten: true}
}

// rewritePrompt is the instruction the rewriter runs under. It is explicit
// that nothing may be invented: the point is to state the same request more
// completely, not to decide what the request should have been.
func rewritePrompt(req RewriteRequest) string {
	var where string
	if req.Project != "" {
		where = fmt.Sprintf("\nProject: %s", req.Project)
		if len(req.Folders) > 0 {
			where += fmt.Sprintf("\nFolders: %v", req.Folders)
		}
	}
	return "Rewrite the following request as a clear, self-contained task brief for a coding agent. " +
		"State the goal, the acceptance criteria the requester implied, and any constraint they stated. " +
		"Invent no facts, no file names, and no requirements that are not already implied by the request. " +
		"Do not answer the request or plan an implementation. Reply with the rewritten brief only." +
		where + "\n\nRequest:\n" + req.Prompt
}
