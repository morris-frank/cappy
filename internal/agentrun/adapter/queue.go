// Queue is the on-disk task queue: one GLOBAL directory shared across every
// configured project, never one queue per project.
//
// A file in started/ is a claim. Nothing in cappy makes one any more — the
// picker that renamed queued files there is retired (see app.RunningStore) —
// but a data root can still hold claims from before, and Recover is what reads
// and drains them.
package adapter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
)

// Queue is the on-disk global task queue rooted at Dir.
//
// Outcomes is what makes started/ a state rather than an archive. A claim is a
// rename into started/, and nothing renames it back out when the agent exits —
// the outcome is in the run log, so reconciling the directory against it is the
// only way to tell work in flight from work that finished. Without it a claimed
// task reads as running for as long as the file exists, which is what
// ListRunning did for every task ever claimed.
type Queue struct {
	Dir      string // e.g. DataDir()/queue
	Outcomes app.LaunchOutcomes
}

func (q Queue) startedDir() string { return filepath.Join(q.Dir, "started") }

// Init ensures the queue directory and its started/ subdirectory exist.
func (q Queue) Init() error {
	if err := os.MkdirAll(q.Dir, 0o755); err != nil {
		return fmt.Errorf("agentrun: create queue dir: %w", err)
	}
	if err := os.MkdirAll(q.startedDir(), 0o755); err != nil {
		return fmt.Errorf("agentrun: create started dir: %w", err)
	}
	return nil
}

// ListRunning implements app.RunningStore: every started/ task not yet
// recorded done, oldest first. Reuses Recover's exact listing so the TUI's
// running-work view and crash recovery never disagree about what "in
// flight" means — and it is the filter on Recover's status that makes the
// two agree, since Recover reports what it drained as well as what is left.
func (q Queue) ListRunning(ctx context.Context) ([]app.RunningTask, error) {
	tasks, err := q.Recover(ctx)
	if err != nil {
		return nil, err
	}
	running := make([]app.RunningTask, 0, len(tasks))
	for _, t := range tasks {
		if t.Status != domain.StatusStarted {
			continue
		}
		running = append(running, app.RunningTask{ID: t.ID, Date: t.Date})
	}
	return running, nil
}

// Recover reconciles started/ against the run log and reports what it found:
// a task whose launch has no recorded outcome is still StatusStarted, and one
// whose launch did record an outcome is StatusDone and its claim file is
// removed as it is reported.
//
// That removal is the drain, and it belongs here rather than at the end of a
// launch. A launch that ended is not a launch that is still around to tidy up
// after itself: the process may have died between writing its run and
// unlinking the file, and if the unlink were the only mechanism that claim
// would sit in started/ for good — which is exactly how a queue directory
// accumulates months of finished work. Reporting the drained task once, rather
// than dropping it silently, is what lets a caller say what it cleared.
//
// A task file that cannot be read is reported as started rather than skipped or
// drained: unreadable is not finished, and a claim cappy cannot describe is
// still a claim.
//
// The run log is the only thing that says a claim is over: a claim is a file
// renamed into queue/started/ and nothing about the file changes when the
// agent finishes, so a queue reading only the directory would report every
// task ever claimed as running, forever. Recover therefore refuses to answer
// without one.
func (q Queue) Recover(ctx context.Context) ([]domain.Task, error) {
	if q.Outcomes == nil {
		return nil, errors.New("agentrun: queue has no run log; a claimed task cannot be told from a finished one")
	}
	entries, err := os.ReadDir(q.startedDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("agentrun: list started: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names) // oldest first, the date prefix sorts lexically

	var tasks []domain.Task
	for _, name := range names {
		task, err := domain.ParseTaskFilename(name)
		if err != nil {
			continue // not a well-formed task file; leave it for a human
		}
		path := filepath.Join(q.startedDir(), name)
		done, err := q.finished(ctx, path)
		if err != nil {
			return nil, err
		}
		if !done {
			task.Status = domain.StatusStarted
			tasks = append(tasks, task)
			continue
		}
		task.Status = domain.StatusDone
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("agentrun: drain finished task %q: %w", task.ID, err)
		}
		tasks = append(tasks, task)
	}
	return tasks, nil
}

// finished asks the run log whether the claim at path already has an agent
// launch recorded against it. The hash is of the file's own bytes, which are
// the prompt the claim was written with and the prompt the launch was handed, so the two ends
// meet on content rather than on a name either side could have rewritten.
//
// A file that cannot be hashed is not finished. That is deliberately not an
// error: a claim cappy cannot read is still a claim, and the caller's business
// is what is in flight, not why one entry is unreadable.
func (q Queue) finished(ctx context.Context, path string) (bool, error) {
	hash, err := contenthash.File(path)
	if err != nil {
		return false, nil
	}
	done, err := q.Outcomes.ConsumedBy(ctx, app.ToolAgentLaunch, path, hash)
	if err != nil {
		return false, fmt.Errorf("agentrun: read outcomes for %q: %w", path, err)
	}
	return done, nil
}
