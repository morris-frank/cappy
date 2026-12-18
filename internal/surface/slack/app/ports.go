// Package app is the Slack surface's behaviour: what a mention of @cappy, or a
// direct message to it, makes happen, and the work loop's wave posted to a
// channel (wave.go). A mention is one thing, and only one: the thread is
// drafted into a saved task, recorded as the mentioning person's — owned by
// them where the worker holds their subscription, else shared with the team —
// and the thread is told so once. Nothing here queues, starts, resumes or
// dispatches an agent — no port below can — and a thread notice about work
// that later runs is phase 2's, not this package's.
//
// The vendor transport is the adapter's (Socket Mode and the four Web API
// calls); this package sees Slack only as the Event and the WebAPI port, so
// the rules hold whatever carries them.
package app

import (
	"context"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
)

// Event is one Slack event as the surface reads it: an app_mention, or a
// message in a direct message with the app. Its fields are Slack's, named
// for what they are here.
type Event struct {
	// ID is the Events API's event_id, the same on every redelivery.
	ID string
	// Type is "app_mention" or "message"; ChannelType "im" for a DM.
	Type        string
	ChannelType string
	Subtype     string
	Channel     string
	// User is who wrote the message; BotID and AppID are set where a bot
	// or an app did.
	User  string
	BotID string
	AppID string
	Text  string
	TS    string
	// ThreadTS is the thread's root where the message is in one, else empty.
	ThreadTS string
	// Self is this app's bot user, and SelfApp its app id, as the envelope's
	// authorizations and api_app_id name them: what "mentions @cappy" and
	// "the bot's own message" are read against.
	Self    string
	SelfApp string
}

// Message is one message of a thread, as conversations.replies answers it.
type Message struct {
	User  string
	BotID string
	Text  string
	TS    string
}

// WebAPI is the four Web API calls this surface makes, written by hand in the
// adapter.
type WebAPI interface {
	// React adds an emoji reaction, by name, to one message.
	React(ctx context.Context, channel, ts, name string) error
	// Thread is every message of the thread rooted at ts, the root first,
	// and just that message where it has no thread.
	Thread(ctx context.Context, channel, ts string) ([]Message, error)
	// Permalink is a link to the message at ts.
	Permalink(ctx context.Context, channel, ts string) (string, error)
	// Reply posts text into the thread rooted at threadTS.
	Reply(ctx context.Context, channel, threadTS, text string) error
}

// Draft is what the drafting pass made of the words: a title and a prompt,
// and why it fell back to the words where it did.
type Draft struct {
	Title    string
	Prompt   string
	Declined string
}

// Drafting is the one drafting pass a typed, spoken or replied task takes,
// chat's /add's. It answers a draft and never an error: a fallback to the
// words is a draft too.
type Drafting interface {
	Draft(ctx context.Context, words string) Draft
}

// Saved is a task the library took, and the tracker issue it was projected
// to: Issue where it reached one, else IssueNote saying why not, empty where
// no tracker is configured.
type Saved struct {
	ID        string
	Title     string
	Issue     string
	IssueNote string
}

// Tasks writes a task down: agentrun's SaveTask, the backlog-add every
// surface's save is. Writing is all it does.
type Tasks interface {
	Save(ctx context.Context, title, prompt string, origin agentrun.TaskOrigin, opts ...agentrun.SaveOption) (Saved, error)
}

// Roster is the worker's roster as this surface asks it, by the address the
// Slack directory resolved: the table the API and chat apply.
type Roster interface {
	Entitled(address, operation string) bool
}

// Subscriptions is whether the worker holds a stored Claude token for an
// address: agentrun's OwnerTokens, the source of its owner slots, asked one
// question. An error is a store that could not be read, not a no.
type Subscriptions interface {
	Holds(ctx context.Context, address string) (bool, error)
}

// Directory answers the address a Slack user is, from the worker's Slack
// roster. It takes a context because answering a miss may read the roster
// again: a member added after the worker started is mapped without a restart.
type Directory interface {
	Address(ctx context.Context, user string) (string, bool)
}
