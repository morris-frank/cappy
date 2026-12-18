package app_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	"github.com/morris-frank/cappy/internal/surface/slack/app"
)

// reply is one message posted into a thread.
type reply struct{ channel, thread, text string }

// slack is the Web API as a test holds it: one thread per root, and every
// reaction and reply it was asked for.
type slack struct {
	mu        sync.Mutex
	threads   map[string][]app.Message
	reactions []string
	replies   []reply
}

func (s *slack) React(_ context.Context, channel, ts, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reactions = append(s.reactions, channel+"/"+ts+":"+name)
	return nil
}

func (s *slack) Thread(_ context.Context, channel, ts string) ([]app.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	thread, ok := s.threads[channel+"/"+ts]
	if !ok {
		return nil, errors.New("thread_not_found")
	}
	return thread, nil
}

func (s *slack) Permalink(_ context.Context, channel, ts string) (string, error) {
	return "https://acme.slack.com/archives/" + channel + "/p" + ts, nil
}

func (s *slack) Reply(_ context.Context, channel, thread, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies = append(s.replies, reply{channel, thread, text})
	return nil
}

// drafting is a drafting pass that titles every draft one way and keeps the
// words beside it, as the real pass's SavedPrompt does.
type drafting struct{ words []string }

func (d *drafting) Draft(_ context.Context, words string) app.Draft {
	d.words = append(d.words, words)
	return app.Draft{Title: "Add the staging bucket", Prompt: "Add a staging bucket.\n\nAs typed:\n" + words}
}

// library is agentrun's TaskLibrary in memory, so a save in these tests is
// agentrun's SaveTask and the task read back is the one it wrote.
type library struct {
	mu    sync.Mutex
	tasks []savedtask.Task
}

func (l *library) Save(task savedtask.Task) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tasks = append(l.tasks, task)
	return nil
}

func (l *library) List() ([]savedtask.Task, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.tasks), nil
}

func (l *library) Get(id string) (savedtask.Task, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, t := range l.tasks {
		if t.ID == id {
			return t, true, nil
		}
	}
	return savedtask.Task{}, false, nil
}

func (l *library) Delete(string) error { return errors.New("not here") }

// tasks binds Tasks to agentrun's SaveTask over the library, projecting to
// an issue named for the task.
type tasks struct{ lib *library }

type issues struct{}

func (issues) ProjectTask(_ context.Context, task savedtask.Task) (string, error) {
	return "ENG-" + task.ID, nil
}

func (t tasks) Save(ctx context.Context, title, prompt string, origin agentrun.TaskOrigin, opts ...agentrun.SaveOption) (app.Saved, error) {
	saved, projection, err := agentrun.SaveTask(ctx, t.lib, issues{}, title, prompt, origin, time.Unix(1_762_351_351, 0), opts...)
	if err != nil {
		return app.Saved{}, err
	}
	return app.Saved{ID: saved.ID, Title: saved.Title, Issue: projection.Ref, IssueNote: projection.Note}, nil
}

// roster grants each address the rows listed for it.
type roster map[string][]string

func (r roster) Entitled(address, operation string) bool {
	return slices.Contains(r[address], operation)
}

// subscriptions is the worker's stored Claude tokens by owner, or a store
// that cannot be read where err is set.
type subscriptions struct {
	holders []string
	err     error
}

func (s *subscriptions) Holds(_ context.Context, address string) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	return slices.Contains(s.holders, address), nil
}

// world is one handler and everything it touches.
type world struct {
	handler *app.Handler
	slack   *slack
	lib     *library
	draft   *drafting
	// subscriptions holds nobody's token until a test says otherwise.
	subscriptions *subscriptions
}

const (
	bot     = "UMARIO"
	botApp  = "AMARIO"
	member  = "UMEMBER"
	channel = "C0123456789"
)

func newWorld(t *testing.T) world {
	t.Helper()
	directory, err := slackid.New([]slackid.Row{
		{Address: "Member@Example.com", UserID: member},
		{Address: "guest@example.com", UserID: "UGUEST"},
	})
	if err != nil {
		t.Fatal(err)
	}
	w := world{slack: &slack{threads: map[string][]app.Message{}}, lib: &library{}, draft: &drafting{}, subscriptions: &subscriptions{}}
	w.handler = &app.Handler{
		Slack:         w.slack,
		Drafting:      w.draft,
		Tasks:         tasks{lib: w.lib},
		Roster:        roster{"member@example.com": {"backlog-add"}, "guest@example.com": {"speech-say"}},
		Directory:     staticDirectory{directory},
		Subscriptions: w.subscriptions,
	}
	return w
}

// mention is an app_mention by user in a thread rooted at root.
func mention(id, user, ts, root, text string) app.Event {
	return app.Event{
		ID: id, Type: "app_mention", Channel: channel, User: user, Text: text,
		TS: ts, ThreadTS: root, Self: bot, SelfApp: botApp,
	}
}

// staticDirectory is a Slack roster that never changes.
type staticDirectory struct{ slackid.Directory }

func (d staticDirectory) Address(_ context.Context, user string) (string, bool) {
	return d.Directory.Address(user)
}
