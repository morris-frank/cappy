package app

import (
	"context"
	"fmt"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// TaskSaver writes one task into agentrun's library under the id its title
// slugs to, answering the id it was stored under. The composition root binds
// agentrun's SaveTask; nothing here imports that context.
type TaskSaver interface {
	SaveTask(ctx context.Context, title, prompt string) (id string, err error)
}

// FixMain turns a real failure on main's head into one library task, which
// the orchestrator plans first. It saves and says, and nothing more: no
// pacing, no lane and no merge waits on what it read.
type FixMain struct {
	Runs  MainRuns
	Tasks SavedTasks
	Saver TaskSaver
}

// FixMainID is the one task id a red head of main is saved under.
func FixMainID(sha string) string {
	if len(sha) > 7 {
		sha = sha[:7]
	}
	return "fix-main-" + sha
}

// Ensure reads sha's health and, on a real failure, saves fix-main-<sha7>
// unless the library already holds it. It answers the one line the plan step
// says: a head that is infra-red, not run or unknown saves nothing, and an
// unread one is said as unread, never as green.
func (f FixMain) Ensure(ctx context.Context, sha string) string {
	if f.Runs == nil || f.Tasks == nil || f.Saver == nil {
		return fmt.Sprintf("main's head %s: no run reader or library is bound; its health is unread, not green", sha)
	}
	h, err := ReadHeadHealth(ctx, f.Runs, sha)
	switch {
	case err != nil:
		return fmt.Sprintf("main's head %s: its runs are unread (%v); its health is unknown, not green", sha, err)
	case h.NotRun:
		return fmt.Sprintf("main's head %s: no workflow that checks main ran; no fix-main task", sha)
	case h.Health != domain.MainReal:
		return fmt.Sprintf("main's head %s is %s; no fix-main task", sha, h)
	}
	id := FixMainID(sha)
	// Unread is not absent: a task saved over an unread library may be a
	// second one, so nothing is saved until the library answers.
	tasks, err := f.Tasks.SavedTasks(ctx)
	if err != nil {
		return fmt.Sprintf("main's head %s is red, and the library is unread (%v); %s not saved", sha, err, id)
	}
	for _, t := range tasks {
		if t.ID == id {
			return fmt.Sprintf("main's head %s is red; %s is already saved", sha, id)
		}
	}
	failure, _ := domain.RealFailureOf(h.Runs)
	saved, err := f.Saver.SaveTask(ctx, id, fixMainPrompt(sha, failure))
	if err != nil {
		return fmt.Sprintf("main's head %s is red; %s could not be saved: %v", sha, id, err)
	}
	return fmt.Sprintf("main's head %s is red; saved %s", sha, saved)
}

func fixMainPrompt(sha string, f domain.RealFailure) string {
	return fmt.Sprintf("Fix main forward: its head %s fails CI.\n\n"+
		"Failing run: %s\nFailing job: %s\nFailing step: %s\n\n"+
		"Reproduce the failure from that run's log, fix it on a branch cut from origin/main, "+
		"and merge the fix once `mise run check` is green.\n", sha, f.URL, f.Job, f.Step)
}
