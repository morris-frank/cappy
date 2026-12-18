package main

import (
	"context"
	"errors"
	"fmt"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	lineargraphql "github.com/morris-frank/cappy/internal/linear/adapter/graphql"
	linearapp "github.com/morris-frank/cappy/internal/linear/app"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// linearCredentialNames lists the environment/.env variable names the task
// projection accepts, most specific first — see internal/platform/secrets. The
// generic name is accepted second so a host that already exports it for
// another tool works unchanged.
var linearCredentialNames = []string{
	"CAPPY_LINEAR_API_KEY",
	"LINEAR_API_KEY",
}

// linearTeamNames is the other half of the configuration: the *key* of the
// team an issue is created in ("ENG"), which is what an operator knows their
// team by. Resolving it to Linear's own id is the adapter's one lookup.
var linearTeamNames = []string{
	"CAPPY_LINEAR_TEAM",
	"LINEAR_TEAM",
}

// newTaskProjector resolves the credential the speech keys are resolved and
// returns the port SaveTask projects through — or nil, which is the whole of
// what an absent credential means here.
//
// nil rather than an error, and that is the decision this function records: a
// task somebody dictated is work they have already done, and refusing to save
// it because a token is missing would lose the words to a configuration
// problem. Every other credential in this binary is a dependency the operation
// cannot run without; this one is a copy of what the operation produced.
//
// A package-level var for the reason newDictateBackend is one: it is the seam
// tests replace, keeping every test free of a real network call.
var newTaskProjector = func() agentrun.TaskProjector {
	if tasks, ok := resolveLinearTasks(); ok {
		return tasks
	}
	return nil
}

// newTaskTracker is agentrun.Service's Tracker, resolved the same way and nil
// for the same reason: a launch must not stop for want of a token. A seam for
// newTaskProjector's reason. It reads library because a launch carries only its
// saved task's id, and whether the task is projected at all is its origin's.
var newTaskTracker = func(library taskOrigins) agentrun.TaskTracker {
	if tasks, ok := resolveLinearTasks(); ok {
		tasks.library = library
		return tasks
	}
	return nil
}

// taskOrigins is the one read of the task library the tracker makes: a task's origin.
type taskOrigins interface {
	Get(id string) (agentrundomain.SavedTask, bool, error)
}

// resolveLinearTasks answers false where either half of the configuration is
// missing. The interfaces above are answered nil explicitly, because a nil
// linearTasks wrapped in one is not a nil interface.
//
// CAPPY_LINEAR_API_KEY and CAPPY_LINEAR_TEAM are the whole of the
// configuration, resolved here at the composition root exactly as the speech
// keys are; a key with no team is as unprojectable as no key.
func resolveLinearTasks() (linearTasks, bool) {
	apiKey, err := secrets.Resolve(linearCredentialNames...)
	if err != nil {
		return linearTasks{}, false
	}
	team, err := secrets.Resolve(linearTeamNames...)
	if err != nil {
		// A key with no team is as unprojectable as no key: an issue is
		// created in a team, and guessing which would put cappy's tasks in
		// whichever one the API answered with first.
		return linearTasks{}, false
	}
	return linearTasks{issues: lineargraphql.New(apiKey, team)}, true
}

// linearTasks adapts agentrun's saved task to the linear context's own value.
// It is here rather than in either context because that is what a composition
// root is for: neither may import the other's types.
type linearTasks struct {
	issues  linearapp.Issues
	library taskOrigins
}

func (l linearTasks) ProjectTask(ctx context.Context, task agentrundomain.SavedTask) (string, error) {
	if l.issues == nil {
		return "", errors.New("linear: no tracker configured")
	}
	issue, err := linearapp.NewProjector(l.issues).Project(ctx, linearapp.Task{
		Slug:   task.ID,
		Title:  task.Title,
		Prompt: task.Prompt,
		Origin: task.Origin,
	})
	if err != nil {
		return "", err
	}
	return issueRef(issue), nil
}

// linearTasks is also agentrun.Service's Tracker, which moves a launch
// composed from a saved task to started and, on an ok run, to finished: chat
// submits and launches in-process, and the launch is where the lifecycle is
// projected (operator decision of 2026-09-23).
var _ agentrun.TaskTracker = linearTasks{}

func (l linearTasks) ProjectStarted(ctx context.Context, task agentrundomain.Task) (string, error) {
	return l.move(ctx, task, (*linearapp.Projector).Start)
}

func (l linearTasks) ProjectFinished(ctx context.Context, task agentrundomain.Task) (string, error) {
	return l.move(ctx, task, (*linearapp.Projector).Finish)
}

func (l linearTasks) move(ctx context.Context, task agentrundomain.Task, to func(*linearapp.Projector, context.Context, linearapp.Task) (linearapp.Issue, error)) (string, error) {
	if l.issues == nil {
		return "", errors.New("linear: no tracker configured")
	}
	origin, err := l.origin(task.ID)
	if err != nil {
		return "", err
	}
	issue, err := to(linearapp.NewProjector(l.issues), ctx, linearapp.Task{
		Slug:   task.ID,
		Title:  agentrundomain.TitleFromPrompt(task.Prompt),
		Prompt: task.Prompt,
		Origin: origin,
	})
	if err != nil {
		return "", err
	}
	return issueRef(issue), nil
}

// origin is where the launched task was written down. A task the library does
// not hold has no recorded origin and is projected as before; a library that
// could not be read is a refused projection rather than a guess, since unknown
// is not "not the loop's".
func (l linearTasks) origin(id string) (agentrundomain.TaskOrigin, error) {
	if l.library == nil {
		return agentrundomain.OriginUnknown, nil
	}
	task, _, err := l.library.Get(id)
	if err != nil {
		return "", fmt.Errorf("linear: read saved task %s: %w", id, err)
	}
	return task.Origin, nil
}

func issueRef(issue linearapp.Issue) string {
	// The identifier is what a person types and says out loud; the URL is what
	// a terminal makes clickable. The identifier, with the URL where there is
	// no identifier to give.
	if issue.Identifier != "" {
		return issue.Identifier
	}
	return issue.URL
}

// projectedAs names the issue a saved task reached, for the line that already
// says it was saved. It says nothing at all where nothing is configured: a
// machine that projects nowhere is the ordinary case, and a note about it on
// every save would be noise on the one line an operator reads.
func projectedAs(projection agentrun.TaskProjection) string {
	if projection.Ref == "" {
		return ""
	}
	return " → " + projection.Ref
}

// projectionNote is the other half: a projection that was attempted and did
// not happen is said out loud on stderr, where the diagnostics go, because it
// is a copy somebody is expecting that is not there.
func projectionNote(projection agentrun.TaskProjection) string {
	if !projection.Attempted || projection.Ref != "" {
		return ""
	}
	return projection.Note
}
