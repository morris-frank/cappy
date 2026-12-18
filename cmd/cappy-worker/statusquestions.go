package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// boardQuestions is the tasks tab's questions bound to agentrun: its reading is the
// question store every launch that may ask records into, its answer
// agentrun's AnswerQuestion and its dismissal DismissQuestion. launch
// starts the resumed session, and restart, where the asking session's
// directory is gone, saves the answer as a task and starts it now, outside
// the loop, answering with what started; live measures the asking session as
// the board's agent reading does, under every profile directory.
type boardQuestions struct {
	store   adapter.Questions
	root    string
	now     func() time.Time
	live    func(ctx context.Context, dir, id string) workspacedomain.Liveness
	launch  func(ctx context.Context, req agentrun.SessionRequest) error
	restart func(ctx context.Context, title, prompt string) (string, error)
}

// newBoardQuestions wires the tab over the data root's store. launch is nil
// where no agent can be launched, and an answer is then refused rather than
// marked with nothing to resume it; restart is nil where no task can be
// started, and an answer whose directory is gone is then refused.
func newBoardQuestions(dataDir string, launch func(context.Context, agentrun.SessionRequest) error,
	restart func(ctx context.Context, title, prompt string) (string, error),
) boardQuestions {
	return boardQuestions{
		store: adapter.Questions{Dir: dataDir + "/questions"}, root: workspaceapp.Root(), now: time.Now,
		live: boardLiveness, launch: launch, restart: restart,
	}
}

// OpenQuestions reads every question the store holds that nobody answered or
// dismissed.
// The store is read by listing its directory, because agentrun's port reads
// one id at a time and a listing is this surface's alone; each id is still
// read through the store's own Get, so its answer file decides open.
func (b boardQuestions) OpenQuestions(ctx context.Context) ([]tui.OpenQuestion, error) {
	entries, err := os.ReadDir(b.store.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("status: read the questions: %w", err)
	}
	var open []tui.OpenQuestion
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if e.IsDir() || !ok {
			continue
		}
		q, found, err := b.store.Get(id)
		if err != nil {
			return nil, err
		}
		if !found || q.IsAnswered() || q.IsDismissed() {
			continue
		}
		live := workspacedomain.LivenessUnknown
		if q.Session.ID != "" {
			live = b.live(ctx, q.Session.WorkDir, q.Session.ID)
		}
		open = append(open, tui.OpenQuestion{
			ID: q.ID, Scope: agentrun.ScopeOf(b.root, q.Session.WorkDir), Asked: q.Asked, Text: q.Text,
			Options: q.Options, Kind: tui.QuestionKind(q.Kind), Command: q.Command, Inferred: q.Inferred(),
			Session: q.Session.ID, Live: live, Gone: agentrun.Restarts(q),
		})
	}
	sort.SliceStable(open, func(i, j int) bool { return open[i].Asked.After(open[j].Asked) })
	return open, nil
}

// AnswerQuestion is agentrun's, with the session measured again at the press.
func (b boardQuestions) AnswerQuestion(ctx context.Context, id, answer string) (string, error) {
	if b.launch == nil {
		return "", errors.New("status: no agent can be launched from this board, so nothing was answered")
	}
	var started string
	a := agentrun.Answer{
		Question: id, Words: answer, At: b.now(),
		Running: func(s agentrun.AskedSession) bool {
			return s.ID != "" && b.live(ctx, s.WorkDir, s.ID) == workspacedomain.LivenessRunning
		},
		Launch: b.launch,
	}
	if b.restart != nil {
		a.Restart = func(ctx context.Context, title, prompt string) (err error) {
			started, err = b.restart(ctx, title, prompt)
			return err
		}
	}
	q, err := agentrun.AnswerQuestion(ctx, b.store, a)
	switch {
	case errors.Is(err, agentrun.ErrQuestionSessionRunning):
		return "", fmt.Errorf("%w: %w", tui.ErrSessionRunning, err)
	case err != nil:
		return "", err
	case started != "":
		return "answered · its directory was gone, so " + started, nil
	case q.Session.ID == "":
		return "answered · a fresh session in " + agentrun.ScopeOf(b.root, q.Session.WorkDir) + " is told why", nil
	}
	return "answered · resuming the session in " + agentrun.ScopeOf(b.root, q.Session.WorkDir), nil
}

// DismissQuestion is agentrun's: the question closed, nothing resumed.
func (b boardQuestions) DismissQuestion(_ context.Context, id string) (string, error) {
	q, err := agentrun.DismissQuestion(b.store, id, b.now())
	if err != nil {
		return "", err
	}
	return "dismissed · nothing in " + agentrun.ScopeOf(b.root, q.Session.WorkDir) + " was resumed", nil
}

// boardLiveness is the asking session measured by the board's one agent
// reading. A session the reading does not list is unknown, not ended: it may
// have written nothing inside the reading's window.
func boardLiveness(ctx context.Context, dir, id string) workspacedomain.Liveness {
	home, err := os.UserHomeDir()
	if err != nil {
		return workspacedomain.LivenessUnknown
	}
	found, err := agentSessions(home).Sessions(ctx, []string{dir})
	if err != nil {
		return workspacedomain.LivenessUnknown
	}
	for _, s := range found[dir] {
		if s.SessionID == id {
			return s.Live
		}
	}
	return workspacedomain.LivenessUnknown
}
