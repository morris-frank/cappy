// Package app holds what projecting cappy's own saved tasks into Linear
// consists of: the marker that identifies one, the body it is written into,
// and the decision to adapt an issue or create one.
//
// Downstream only, and that is the whole shape of this context. Linear is
// never read back into mario: a saved task's state lives in the task library
// and nowhere else, so an issue somebody closed, re-titled or moved in Linear
// changes nothing here. Two writers over one object is a conflict nothing can
// adjudicate, and the way
// out taken here is that only one of the two is ever read.
package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
)

// markerPrefix is written into an issue's body and is how a projection finds
// what it wrote last time. It is an exact string and deliberately not a title
// comparison: a title is derived from the prompt's first line and changes
// whenever the words do, so matching on one would create a second issue for a
// task somebody reworded, and matching on similarity would make which issue is
// updated a guess.
const markerPrefix = "mario-task: "

// Task is what this context knows about a saved task: its identity, its label,
// the words somebody wrote and where they were written down. It is agentrun's
// SavedTask with the context boundary in between — the composition root adapts
// one to the other, because a context never imports another's domain types;
// the origin is the shared kernel's value and so crosses as itself.
type Task struct {
	Slug   string
	Title  string
	Prompt string
	Origin savedtask.Origin
}

// projected is whether a task reaches the tracker at all. A task the work
// loop wrote (OriginLoop) does not: it is the loop's own bookkeeping, and the
// tracker is where people see what people asked for. Every other origin,
// unknown included, is somebody's request and keeps its issue. Skipping is
// prospective only — an issue projected before this rule is neither moved nor
// closed, because the projection never reads the tracker to decide.
func projected(task Task) bool {
	return task.Origin.Surface() != savedtask.OriginLoop
}

// Issue is the issue a projection landed on, as much of it as is worth
// carrying back: enough to name in a reply, and nothing cappy stores.
type Issue struct {
	ID         string
	Identifier string
	URL        string
}

// Issues is the port onto the tracker. Find is the only read, and it reads
// cappy's own marker rather than anything about the work — see markerPrefix.
// Start and CreateStarted put an issue in the team's started state, Finish and
// CreateFinished in its completed one; which state that is, is the tracker's
// to answer.
type Issues interface {
	Find(ctx context.Context, marker string) (Issue, bool, error)
	Create(ctx context.Context, title, body string) (Issue, error)
	CreateStarted(ctx context.Context, title, body string) (Issue, error)
	CreateFinished(ctx context.Context, title, body string) (Issue, error)
	Update(ctx context.Context, id, title, body string) (Issue, error)
	Start(ctx context.Context, id string) (Issue, error)
	Finish(ctx context.Context, id string) (Issue, error)
}

// Projector writes a task downstream.
type Projector struct{ issues Issues }

// NewProjector binds a projector to a tracker.
func NewProjector(issues Issues) *Projector { return &Projector{issues: issues} }

// Project adapts the issue carrying this task's marker, or creates one where
// there is none; a task the loop wrote is the zero Issue (see projected). It is idempotent by the marker: saving the same task twice
// leaves one issue, which is what makes a retry safe.
func (p *Projector) Project(ctx context.Context, task Task) (Issue, error) {
	if !projected(task) {
		return Issue{}, nil
	}
	existing, found, title, body, err := p.find(ctx, task)
	if err != nil {
		return Issue{}, err
	}
	if found {
		issue, err := p.issues.Update(ctx, existing.ID, title, body)
		if err != nil {
			return Issue{}, fmt.Errorf("linear: update %s: %w", existing.ID, err)
		}
		return issue, nil
	}
	issue, err := p.issues.Create(ctx, title, body)
	if err != nil {
		return Issue{}, fmt.Errorf("linear: create %s: %w", task.Slug, err)
	}
	return issue, nil
}

// Start moves the issue carrying this task's marker to the team's started
// state, or creates it already started where there is none — a task can be
// claimed without ever having been saved. Only the state moves: the words were
// projected when the task was saved, and a claim is not a rewording.
func (p *Projector) Start(ctx context.Context, task Task) (Issue, error) {
	if !projected(task) {
		return Issue{}, nil
	}
	existing, found, title, body, err := p.find(ctx, task)
	if err != nil {
		return Issue{}, err
	}
	if found {
		issue, err := p.issues.Start(ctx, existing.ID)
		if err != nil {
			return Issue{}, fmt.Errorf("linear: start %s: %w", existing.ID, err)
		}
		return issue, nil
	}
	issue, err := p.issues.CreateStarted(ctx, title, body)
	if err != nil {
		return Issue{}, fmt.Errorf("linear: create %s started: %w", task.Slug, err)
	}
	return issue, nil
}

// Finish moves the issue carrying this task's marker to the team's completed
// state, or creates it already completed where there is none — the start's
// projection may have been refused while the run it describes went on to
// finish. Only the state moves, for Start's reason. It is called for a run that
// ended ok and never otherwise: a failed run leaves the issue where it started.
func (p *Projector) Finish(ctx context.Context, task Task) (Issue, error) {
	if !projected(task) {
		return Issue{}, nil
	}
	existing, found, title, body, err := p.find(ctx, task)
	if err != nil {
		return Issue{}, err
	}
	if found {
		issue, err := p.issues.Finish(ctx, existing.ID)
		if err != nil {
			return Issue{}, fmt.Errorf("linear: finish %s: %w", existing.ID, err)
		}
		return issue, nil
	}
	issue, err := p.issues.CreateFinished(ctx, title, body)
	if err != nil {
		return Issue{}, fmt.Errorf("linear: create %s finished: %w", task.Slug, err)
	}
	return issue, nil
}

// find looks the task's issue up by its marker, and derives the title and body
// a create would write.
func (p *Projector) find(ctx context.Context, task Task) (Issue, bool, string, string, error) {
	if strings.TrimSpace(task.Slug) == "" {
		return Issue{}, false, "", "", fmt.Errorf("linear: a task with no slug cannot be projected")
	}
	title := task.Title
	if strings.TrimSpace(title) == "" {
		title = task.Slug
	}
	existing, found, err := p.issues.Find(ctx, Marker(task.Slug))
	if err != nil {
		return Issue{}, false, "", "", fmt.Errorf("linear: find %s: %w", task.Slug, err)
	}
	return existing, found, title, Body(task), nil
}

// Marker is the exact string a projected task carries in its body.
func Marker(slug string) string { return markerPrefix + slug }

// Body writes the prompt, then the marker on its own last line. The marker is
// last so an operator reading the issue reads the request first, and it is
// written verbatim rather than decorated so the search that looks for it is
// the same string this function wrote.
func Body(task Task) string {
	return strings.TrimSpace(task.Prompt) + "\n\n" + Marker(task.Slug)
}
