package main

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	slackadapter "github.com/morris-frank/cappy/internal/surface/slack/adapter"
	slackapp "github.com/morris-frank/cappy/internal/surface/slack/app"
)

// The Slack app's two keys, the worker's alone (worker_secrets.go): the bot
// token its four Web API calls spend, and the app-level token its socket is
// opened with. Never CAPPY_SLACK_TOKEN, the intake reader's, which only
// cmd/cappy-corpus links.
const (
	envSlackBotToken = "CAPPY_SLACK_BOT_TOKEN"
	envSlackAppToken = "CAPPY_SLACK_APP_TOKEN"
)

// slackRosterSecret is terraform's rendered Slack roster, [[roster]] rows of
// email, slack_id and slack_handle, the worker's only source of Slack ids,
// read by the VM's identity as worker_secrets.go's keys are. config.toml's
// slack_id is cappy-corpus's and never read here: rejected, two hand-kept
// copies of one mapping drifting apart.
const slackRosterSecret = "mario-worker-slack-roster"

// serveSlack is the Slack surface's composition root, one of watch's
// optional surfaces: with either key missing it says so in one line and in
// state, which the board badges, and returns, and watch runs on without it.
// Otherwise it connects while this worker holds the app's lock
// (telegram_lock.go's, under locks/slack-…), so one worker answers each
// mention, and returns when ctx ends.
func serveSlack(ctx context.Context, state *chatState) {
	off := func(why string, args ...any) {
		state.set(false, why)
		slog.WarnContext(ctx, "slack: off; "+why, args...)
	}
	bot, botErr := secrets.Resolve(envSlackBotToken)
	appToken, appErr := secrets.Resolve(envSlackAppToken)
	if botErr != nil || appErr != nil {
		state.set(false, "no Slack keys")
		slog.InfoContext(ctx, "slack: off; @mario answers nothing until both keys are set",
			"needs", envSlackBotToken+" and "+envSlackAppToken)
		return
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		off("config.toml will not read", "err", err)
		return
	}
	dirs, err := agentRunDirs()
	if err != nil {
		off("no data root", "err", err)
		return
	}
	client := slackadapter.New(bot, appToken)
	var roster secrets.Store
	if store := namedSecretManager(os.Getenv); store != nil {
		roster = store
	}
	handler, err := slackHandler(ctx, cfg, os.Getenv, roster, dirs.dataDir, client)
	if err != nil {
		off(err.Error())
		return
	}
	lockStore, err := chatLockStore(cfg)
	if err != nil {
		off("the app's lock has no store", "err", err)
		return
	}
	lock := newSurfaceLock(lockStore, "slack", appToken, chatLockHolder())
	slog.InfoContext(ctx, "slack: ready")
	holdChat(ctx, lock, state, chatLockTTL/3, func(ctx context.Context) {
		client.Listen(ctx, func(ctx context.Context, e slackapp.Event) {
			if err := handler.Handle(ctx, e); err != nil {
				slog.WarnContext(ctx, "slack: a mention was not answered whole", "event", e.ID, "err", err)
			}
		})
	})
}

// slackHandler binds the surface's ports: the Slack roster secret in store
// as its directory, read at start and again on a miss at most once a minute,
// the worker's roster as its grant, chat's drafting pass, agentrun's SaveTask
// into this data root's library, and the stored Claude tokens as whom a task
// is owned by. Nothing it binds queues or launches: the library is all it
// writes.
func slackHandler(ctx context.Context, cfg config.Config, getenv func(string) string, store secrets.Store, dataDir string, web slackapp.WebAPI) (*slackapp.Handler, error) {
	directory := rosterSlack(ctx, store, time.Now)
	roster, err := workerRoster(cfg, getenv)
	if err != nil {
		return nil, err
	}
	return &slackapp.Handler{
		Slack:         web,
		Drafting:      slackDrafting{},
		Tasks:         slackTasks{library: taskLibrary(dataDir)},
		Roster:        roster,
		Directory:     directory,
		Subscriptions: slackSubscriptions{owners: ownerTokens(getenv)},
	}, nil
}

// slackSubscriptions answers whether an address holds a stored Claude token,
// read afresh on each mention from the store the rotation's owner slots come
// from, so a token stored since start counts. Addresses compare as email
// does, case aside. With no store it holds nobody's.
type slackSubscriptions struct{ owners agentrun.OwnerTokens }

func (s slackSubscriptions) Holds(ctx context.Context, address string) (bool, error) {
	if s.owners == nil {
		return false, nil
	}
	held, err := s.owners.OwnerTokens(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(held, func(t agentrun.OwnerToken) bool {
		return strings.EqualFold(t.Owner, address)
	}), nil
}

// slackRosterRefresh is the least time between two reads of the roster
// secret a miss starts: often enough that a member added to terraform's
// roster is mapped on their next mention, rarely enough that a stranger
// mentioning @mario in a loop costs Secret Manager one read a minute.
const slackRosterRefresh = time.Minute

// rosterSlack is the Slack roster secret as Slack identities, each row's
// slack_id and slack_handle as its email; entitlements stay config.toml's,
// joined by that email, so a granted person with no row here has no Slack
// identity and is declined in words, never guessed. With no store, or a
// secret that is absent, unreadable or invalid, it is one log line and a
// directory naming nobody: Slack declines everyone, and watch runs on.
//
// A lookup that misses reads the secret again, at most once per
// slackRosterRefresh by now, so a newly added member needs no restart; a
// read that fails keeps the last good directory and logs one line. The read
// at start does not count against the minute, so the first miss always reads.
func rosterSlack(ctx context.Context, store secrets.Store, now func() time.Time) *slackDirectory {
	r := &slackDirectory{store: store, now: now}
	if store == nil {
		slog.WarnContext(ctx, "slack: no Slack identities; no Secret Manager project to read the roster from",
			"needs", envSecretsProject, "secret", slackRosterSecret)
		return r
	}
	directory, err := readSlackRoster(ctx, store)
	if err != nil {
		slog.WarnContext(ctx, "slack: no Slack identities; the roster secret was not read", "secret", slackRosterSecret, "err", err)
		return r
	}
	r.directory = directory
	return r
}

// slackDirectory is the surface's Directory port over the roster secret.
type slackDirectory struct {
	store secrets.Store
	now   func() time.Time

	mu        sync.Mutex
	directory slackid.Directory
	refreshed time.Time
}

func (r *slackDirectory) Address(ctx context.Context, user string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if address, ok := r.directory.Address(user); ok || r.store == nil {
		return address, ok
	}
	at := r.now()
	if !r.refreshed.IsZero() && at.Sub(r.refreshed) < slackRosterRefresh {
		return "", false
	}
	r.refreshed = at
	directory, err := readSlackRoster(ctx, r.store)
	if err != nil {
		slog.WarnContext(ctx, "slack: the roster secret was not re-read; keeping the last good directory", "secret", slackRosterSecret, "err", err)
		return "", false
	}
	r.directory = directory
	return r.directory.Address(user)
}

func readSlackRoster(ctx context.Context, store secrets.Store) (slackid.Directory, error) {
	value, err := store.Access(ctx, slackRosterSecret)
	if err != nil {
		return slackid.Directory{}, err
	}
	members, err := config.ParseRoster([]byte(value))
	if err != nil {
		return slackid.Directory{}, err
	}
	rows := make([]slackid.Row, 0, len(members))
	for _, member := range members {
		rows = append(rows, slackid.Row{Address: member.Email, UserID: member.SlackID, Handle: member.SlackHandle})
	}
	return slackid.New(rows)
}

// slackDrafting is the tasks tab's boardTaskDrafter, the same TaskDrafter
// over the same key, with the typed words kept in the saved prompt. What
// differs is the reason a declined draft carries: the tab's form shows the
// error, while a thread is somewhere an error's words — a provider's body, a
// path — must not reach, so the thread gets one fixed sentence per kind of
// fallback and the daemon's log gets the reason itself.
type slackDrafting struct{}

func (slackDrafting) Draft(ctx context.Context, words string) slackapp.Draft {
	draft := boardTaskDrafter{}.DraftTask(ctx, words)
	out := slackapp.Draft{Title: draft.Title, Prompt: draft.Prompt}
	if draft.Note == "" {
		return out
	}
	slog.InfoContext(ctx, "task draft declined", "reason", draft.Note)
	out.Declined = "the model's draft could not be used"
	if _, err := secrets.Resolve(openrouterCredentialNames...); err != nil {
		out.Declined = "no model key is configured"
	}
	return out
}

// slackTasks saves through agentrun's SaveTask and its Linear projection,
// as every surface's backlog-add does.
type slackTasks struct{ library agentrun.TaskLibrary }

func (t slackTasks) Save(ctx context.Context, title, prompt string, origin agentrun.TaskOrigin, opts ...agentrun.SaveOption) (slackapp.Saved, error) {
	saved, projection, err := agentrun.SaveTask(ctx, t.library, newTaskProjector(), title, prompt, origin, time.Now(), opts...)
	if err != nil {
		return slackapp.Saved{}, err
	}
	return slackapp.Saved{ID: saved.ID, Title: saved.Title, Issue: projection.Ref, IssueNote: projectionNote(projection)}, nil
}
