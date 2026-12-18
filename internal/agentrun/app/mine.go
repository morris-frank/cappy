package app

import (
	"cmp"
	"context"
	"strings"
	"time"
)

// OwnTask is one of a caller's own saved tasks as backlog-mine answers it:
// the queue's verdict on it, and the pull request its done mark names.
type OwnTask struct {
	ID          string      `json:"id"`
	Title       string      `json:"title"`
	Created     time.Time   `json:"created"`
	Status      TaskVerdict `json:"status"`
	PullRequest string      `json:"pull_request,omitempty"`
}

// TaskVerdicts is the queue's verdict by saved task id, as the composition
// root reconciles started/ against the run log; an id it leaves out is saved.
type TaskVerdicts interface {
	Verdicts(ctx context.Context) (map[string]TaskVerdict, error)
}

// MineTasks is the library's tasks caller owns by Owner(), in the library's
// order: never a shared task nor another member's, and none for a caller
// nobody named, since a shared task's owner is empty too. A done mark
// outranks the queue, as SelectDigest's does, and a queue that could not be
// read leaves every other task unknown rather than saved.
func MineTasks(ctx context.Context, lib TaskLibrary, verdicts TaskVerdicts, caller string) ([]OwnTask, error) {
	caller = strings.TrimSpace(caller)
	if caller == "" {
		return []OwnTask{}, nil
	}
	saved, err := lib.List()
	if err != nil {
		return nil, err
	}
	mine := []OwnTask{}
	for _, task := range saved {
		if strings.EqualFold(task.Owner(), caller) {
			mine = append(mine, OwnTask{ID: task.ID, Title: task.Title, Created: task.Created, PullRequest: task.PullRequest})
		}
	}
	if len(mine) == 0 {
		return mine, nil
	}
	known, unread := verdicts.Verdicts(ctx)
	for i := range mine {
		switch {
		case mine[i].PullRequest != "":
			mine[i].Status = VerdictDone
		case unread == nil:
			mine[i].Status = cmp.Or(known[mine[i].ID], VerdictSaved)
		}
	}
	return mine, nil
}

// MarshalText is the verdict's word, so a client reads a status and not a
// number.
func (v TaskVerdict) MarshalText() ([]byte, error) {
	words := map[TaskVerdict]string{VerdictSaved: "saved", VerdictRunning: "running", VerdictDone: "done"}
	return []byte(cmp.Or(words[v], "unknown")), nil
}
