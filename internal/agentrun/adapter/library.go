package adapter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/gen/contract/savedtask"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
)

// Library is the on-disk store for saved-but-not-queued tasks: one JSON file
// per task under Dir, sibling to the queue rather than inside it, so nothing
// that scans the queue can ever mistake a saved task for queued work.
//
// JSON rather than the queue's "YYYY-MM-DD <id>.md" convention (recorded
// here, at the line it constrains): a queue file's whole content is the
// prompt, which is what makes a human able to drop one in by hand. A saved
// task additionally carries a title and a creation time, and its prompt must
// survive round-tripping byte for byte — encoding that as markdown would
// mean parsing a header back out of the prompt, and a prompt that happens to
// start with a heading would come back changed.
type Library struct {
	Dir string // e.g. DataDir()/tasks
}

// The on-disk shape is schemas/saved-task.schema.json, mapped by
// mapping.go, so a domain field rename cannot silently orphan
// every file already written.

func (l Library) path(id string) string { return filepath.Join(l.Dir, id+".json") }

// Save writes task, replacing any task with the same id: that is how a write
// naming a held task (a done mark, a schedule) updates it. A new task never
// reaches here under a held id, because app.SaveTask picks a free one first.
// Refusing a colliding save was rejected: a dictated or chat save has nobody
// to retry it, so the words would be lost instead of kept beside the other.
func (l Library) Save(task domain.SavedTask) error {
	if err := os.MkdirAll(l.Dir, 0o755); err != nil {
		return fmt.Errorf("agentrun: create task library dir: %w", err)
	}
	body, err := json.MarshalIndent(toSavedTask(task), "", "  ")
	if err != nil {
		return fmt.Errorf("agentrun: encode saved task %q: %w", task.ID, err)
	}
	if err := atomicfile.Replace(l.path(task.ID), append(body, '\n'), 0o644); err != nil {
		return fmt.Errorf("agentrun: write saved task %q: %w", task.ID, err)
	}
	return nil
}

// List returns every saved task, newest first — a library is browsed for
// "what did I write down recently", the opposite of the queue's oldest-first
// picking order.
func (l Library) List() ([]domain.SavedTask, error) {
	entries, err := os.ReadDir(l.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("agentrun: list task library: %w", err)
	}
	tasks := make([]domain.SavedTask, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		task, found, err := l.Get(strings.TrimSuffix(e.Name(), ".json"))
		if err != nil || !found {
			continue // an unreadable file is left for a human, never guessed at
		}
		tasks = append(tasks, task)
	}
	sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].Created.After(tasks[j].Created) })
	return tasks, nil
}

// Get loads one saved task by id.
func (l Library) Get(id string) (domain.SavedTask, bool, error) {
	if id == "" || strings.ContainsAny(id, `/\.`) {
		// Ids are savedtask.SlugID output; anything else never named a file
		// this package wrote, and must not be turned into a path.
		return domain.SavedTask{}, false, fmt.Errorf("agentrun: %q is not a saved-task id", id)
	}
	body, err := os.ReadFile(l.path(id))
	if err != nil {
		if os.IsNotExist(err) {
			return domain.SavedTask{}, false, nil
		}
		return domain.SavedTask{}, false, fmt.Errorf("agentrun: read saved task %q: %w", id, err)
	}
	var file savedtask.SavedTask
	if err := json.Unmarshal(body, &file); err != nil {
		return domain.SavedTask{}, false, fmt.Errorf("agentrun: parse saved task %q: %w", id, err)
	}
	return fromSavedTask(file), true, nil
}

// Delete removes one saved task. A task that is already gone is not an
// error: the caller asked for it to be absent, and it is.
func (l Library) Delete(id string) error {
	if _, _, err := l.Get(id); err != nil {
		return err
	}
	if err := os.Remove(l.path(id)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("agentrun: delete saved task %q: %w", id, err)
	}
	return nil
}

// Library implements app.TaskLibrary.
var _ app.TaskLibrary = Library{}
