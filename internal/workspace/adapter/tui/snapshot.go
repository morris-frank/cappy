package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// Snapshot is every reading the board draws, taken at once by whoever holds
// the data: the worker answers it as its API's board row, and a desk client
// draws it through Remote, never reading the task library, run log or
// rotation itself. Failed names each reading that could not be taken, by its
// field's name, with its reason, so a reading the worker could not take is
// drawn as failed rather than as empty.
type Snapshot struct {
	Board domain.Board
	// Digest is the task digest the watch last composed, beside the board it
	// summarises: Failed names it when unreadable, and a zero ComposedAt is
	// none composed yet.
	Digest     agentrun.DigestRecord
	Agents     map[string][]domain.AgentSession
	Tasks      TaskList
	Schedules  []TaskSchedule
	Questions  []OpenQuestion
	Launches   []Launch
	Pacing     Pacing
	Burn       BurnReading
	LoopPacing LoopPacing
	LoopStep   LoopStep
	Schedule   ScheduleState
	Plan       string
	Upcoming   []Upcoming
	PlanOrder  []PlanItem
	Quota      string
	// Chat is whether the worker polls chat: see worker.go.
	Chat   ChatReading
	Failed map[string]string
}

// MarshalJSON carries each error as its words: an error value marshals to
// nothing, and a source that failed must not arrive as one that was fine.
func (s Snapshot) MarshalJSON() ([]byte, error) {
	type plain Snapshot
	w := struct {
		plain
		SourceErrs   map[domain.SourceName]string `json:",omitempty"`
		RepoErrs     map[int]string               `json:",omitempty"`
		TaskStateErr string                       `json:",omitempty"`
	}{plain: plain(s)}
	// The copy carries no error value, which would marshal to an object that
	// will not unmarshal into one.
	w.Board.Sources = append([]domain.SourceState(nil), s.Board.Sources...)
	w.Board.Repos = append([]domain.Repo(nil), s.Board.Repos...)
	w.Tasks.StateErr = nil
	for i := range w.Board.Sources {
		w.Board.Sources[i].Err = nil
	}
	for i := range w.Board.Repos {
		w.Board.Repos[i].Err = nil
	}
	for _, src := range s.Board.Sources {
		if src.Err != nil {
			if w.SourceErrs == nil {
				w.SourceErrs = map[domain.SourceName]string{}
			}
			w.SourceErrs[src.Name] = src.Err.Error()
		}
	}
	for i, repo := range s.Board.Repos {
		if repo.Err != nil {
			if w.RepoErrs == nil {
				w.RepoErrs = map[int]string{}
			}
			w.RepoErrs[i] = repo.Err.Error()
		}
	}
	if s.Tasks.StateErr != nil {
		w.TaskStateErr = s.Tasks.StateErr.Error()
	}
	return json.Marshal(w)
}

// UnmarshalJSON restores each error from its words.
func (s *Snapshot) UnmarshalJSON(raw []byte) error {
	type plain Snapshot
	var w struct {
		plain
		SourceErrs   map[domain.SourceName]string
		RepoErrs     map[int]string
		TaskStateErr string
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return err
	}
	*s = Snapshot(w.plain)
	for i := range s.Board.Sources {
		if words, ok := w.SourceErrs[s.Board.Sources[i].Name]; ok {
			s.Board.Sources[i].Err = errors.New(words)
		}
	}
	for i, words := range w.RepoErrs {
		if 0 <= i && i < len(s.Board.Repos) {
			s.Board.Repos[i].Err = errors.New(words)
		}
	}
	if w.TaskStateErr != "" {
		s.Tasks.StateErr = errors.New(w.TaskStateErr)
	}
	return nil
}

// Remote answers every reading port from one Snapshot fetched from whoever
// holds the data, held for a moment so one frame's many reads cost one
// request. A fetch that fails is every port's error, in its words, which the
// tabs draw; Invalidate is what an event saying something changed calls.
//
// The lock guards the bookkeeping and never the fetch: one fetch runs at a
// time, and a read arriving while it runs is answered by the snapshot already
// held, so no tab waits on another's request; only a read with nothing held
// yet waits for it.
type Remote struct {
	fetch func(context.Context) (Snapshot, error)
	fresh time.Duration
	now   func() time.Time

	mu    sync.Mutex
	held  Snapshot
	taken time.Time
	err   error
	// have is whether any fetch has answered, which Invalidate leaves alone.
	have bool
	// fetching is closed when the fetch running lands; nil is none running.
	fetching chan struct{}
	// seed is a reading already taken, and seedAsked when the first frame
	// first asked it: see Seed.
	seed      *Snapshot
	seedAsked time.Time
}

// NewRemote reads through fetch, holding an answer for fresh.
func NewRemote(fetch func(context.Context) (Snapshot, error), fresh time.Duration) *Remote {
	return &Remote{fetch: fetch, fresh: fresh, now: time.Now}
}

// Seed hands r a snapshot its caller already read, so the first frame is
// drawn from it: every ask within a FrameInterval of the first is answered by
// s, and the next, or any after Invalidate, reads as before.
func (r *Remote) Seed(s Snapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seed, r.seedAsked = &s, time.Time{}
}

// Invalidate makes the next read fetch.
func (r *Remote) Invalidate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.taken, r.seed = time.Time{}, nil
}

func (r *Remote) read(ctx context.Context) (Snapshot, error) {
	r.mu.Lock()
	if r.seed != nil {
		if r.seedAsked.IsZero() {
			r.seedAsked = r.now()
		}
		if r.now().Sub(r.seedAsked) < FrameInterval {
			defer r.mu.Unlock()
			return *r.seed, nil
		}
		r.seed = nil
	}
	if !r.taken.IsZero() && r.now().Sub(r.taken) < r.fresh {
		defer r.mu.Unlock()
		return r.held, r.err
	}
	if running := r.fetching; running != nil {
		if r.have {
			defer r.mu.Unlock()
			return r.held, r.err
		}
		r.mu.Unlock()
		select {
		case <-running:
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.held, r.err
	}
	done := make(chan struct{})
	r.fetching = done
	r.mu.Unlock()

	held, err := r.fetch(ctx)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.held, r.err, r.taken, r.have, r.fetching = held, err, r.now(), true, nil
	close(done)
	return held, err
}

// reading is one field of the snapshot, or its failure.
func reading[T any](r *Remote, ctx context.Context, field string, pick func(Snapshot) T) (T, error) {
	s, err := r.read(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	if why, failed := s.Failed[field]; failed {
		var zero T
		return zero, fmt.Errorf("%s: %s", field, why)
	}
	return pick(s), nil
}

func (r *Remote) Collect(ctx context.Context) (domain.Board, error) {
	return reading(r, ctx, "Board", func(s Snapshot) domain.Board { return s.Board })
}

// Agents answers what the worker measured for the roots it walked; the roots
// asked for are the board's own, so they are the same.
func (r *Remote) Agents(ctx context.Context, _ []string) (map[string][]domain.AgentSession, error) {
	return reading(r, ctx, "Agents", func(s Snapshot) map[string][]domain.AgentSession { return s.Agents })
}

func (r *Remote) TaskStates(ctx context.Context) (TaskList, error) {
	return reading(r, ctx, "Tasks", func(s Snapshot) TaskList { return s.Tasks })
}

func (r *Remote) TaskSchedules(ctx context.Context) ([]TaskSchedule, error) {
	return reading(r, ctx, "Schedules", func(s Snapshot) []TaskSchedule { return s.Schedules })
}

func (r *Remote) OpenQuestions(ctx context.Context) ([]OpenQuestion, error) {
	return reading(r, ctx, "Questions", func(s Snapshot) []OpenQuestion { return s.Questions })
}

func (r *Remote) AgentLaunches(ctx context.Context) ([]Launch, error) {
	return reading(r, ctx, "Launches", func(s Snapshot) []Launch { return s.Launches })
}

func (r *Remote) Pacing(ctx context.Context) (Pacing, error) {
	return reading(r, ctx, "Pacing", func(s Snapshot) Pacing { return s.Pacing })
}

func (r *Remote) Burn(ctx context.Context) (BurnReading, error) {
	return reading(r, ctx, "Burn", func(s Snapshot) BurnReading { return s.Burn })
}

func (r *Remote) LoopPacing(ctx context.Context) (LoopPacing, error) {
	return reading(r, ctx, "LoopPacing", func(s Snapshot) LoopPacing { return s.LoopPacing })
}

// LoopStep has no error to say, so a worker that will not answer is the
// unknown phase, which is never idle.
func (r *Remote) LoopStep(ctx context.Context) LoopStep {
	step, _ := reading(r, ctx, "LoopStep", func(s Snapshot) LoopStep { return s.LoopStep })
	return step
}

func (r *Remote) ScheduleState(ctx context.Context) (ScheduleState, error) {
	return reading(r, ctx, "Schedule", func(s Snapshot) ScheduleState { return s.Schedule })
}

func (r *Remote) Plan(ctx context.Context) (string, error) {
	return reading(r, ctx, "Plan", func(s Snapshot) string { return s.Plan })
}

func (r *Remote) Upcoming(ctx context.Context) ([]Upcoming, error) {
	return reading(r, ctx, "Upcoming", func(s Snapshot) []Upcoming { return s.Upcoming })
}

func (r *Remote) PlanOrder(ctx context.Context) ([]PlanItem, error) {
	return reading(r, ctx, "PlanOrder", func(s Snapshot) []PlanItem { return s.PlanOrder })
}

func (r *Remote) QuotaBoard(ctx context.Context) (string, error) {
	return reading(r, ctx, "Quota", func(s Snapshot) string { return s.Quota })
}

func (r *Remote) TaskDigest(ctx context.Context) (agentrun.DigestRecord, error) {
	return reading(r, ctx, "Digest", func(s Snapshot) agentrun.DigestRecord { return s.Digest })
}

func (r *Remote) OpenSummary(ctx context.Context) (OpenSummary, error) {
	return reading(r, ctx, "Digest", func(s Snapshot) OpenSummary {
		return OpenSummary{Text: s.Digest.Open.Text, Tasks: s.Digest.Open.Tasks, ComposedAt: s.Digest.ComposedAt}
	})
}
