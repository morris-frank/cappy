package app_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
	"github.com/morris-frank/cappy/internal/surface/slack/app"
)

// Acceptance 1: a roster member mentions @cappy in a thread, and one task is
// saved, origin slack, its submitter their roster address, the whole thread
// and its permalink in the prompt, and the thread is told once. It is theirs
// where the worker holds a Claude token for them, so it spends their
// subscription, and shared with the team where it holds none.
func TestAMembersMentionInAThreadSavesOneTask(t *testing.T) {
	for _, tc := range []struct {
		name   string
		holds  bool
		shared bool
		owner  string
		reply  string
	}{
		{"with a subscription", true, false, "member@example.com", "for member@example.com, on your subscription"},
		{"without one", false, true, "", "for member@example.com, shared with the team: you hold no subscription on this worker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			if tc.holds {
				w.subscriptions.holders = []string{"member@example.com"}
			}
			root := "1762351351.000100"
			w.slack.threads[channel+"/"+root] = []app.Message{
				{User: "UOTHER", Text: "the trial exports need somewhere to land before prod", TS: root},
				{User: "UOTHER", Text: "named like the production bucket", TS: "1762351400.000200"},
				{User: member, Text: "<@" + bot + "> add the staging bucket", TS: "1762351500.000300"},
			}

			if err := w.handler.Handle(t.Context(), mention("Ev1", member, "1762351500.000300", root, "<@"+bot+"> add the staging bucket")); err != nil {
				t.Fatalf("Handle: %v", err)
			}

			saved, _ := w.lib.List()
			if len(saved) != 1 {
				t.Fatalf("saved %d tasks, want one", len(saved))
			}
			task := saved[0]
			if task.Origin.Surface() != savedtask.OriginSlack || task.Origin.Member() != "member@example.com" {
				t.Errorf("origin = %q, want slack by the roster's address", task.Origin)
			}
			if task.Shared != tc.shared || task.Owner() != tc.owner {
				t.Errorf("shared = %v, owner = %q; want shared %v, owner %q", task.Shared, task.Owner(), tc.shared, tc.owner)
			}
			permalink := "https://acme.slack.com/archives/" + channel + "/p" + root
			for _, want := range []string{
				"add the staging bucket",
				"the trial exports need somewhere to land before prod",
				"named like the production bucket",
				permalink,
			} {
				if !strings.Contains(task.Prompt, want) {
					t.Errorf("the prompt does not carry %q:\n%s", want, task.Prompt)
				}
			}
			if strings.Contains(w.draft.words[0], "<@"+bot+">") {
				t.Errorf("the draft kept the bot's own mention as an id nobody reads as mario: %q", w.draft.words[0])
			}

			if len(w.slack.reactions) != 1 || w.slack.reactions[0] != channel+"/1762351500.000300:eyes" {
				t.Errorf("reactions = %v, want 👀 on the mention", w.slack.reactions)
			}
			if len(w.slack.replies) != 1 {
				t.Fatalf("replies = %v, want one", w.slack.replies)
			}
			r := w.slack.replies[0]
			if r.channel != channel || r.thread != root {
				t.Errorf("replied in %s/%s, want the thread %s/%s", r.channel, r.thread, channel, root)
			}
			for _, want := range []string{task.Title, tc.reply, "ENG-" + task.ID} {
				if !strings.Contains(r.text, want) {
					t.Errorf("the reply %q does not name %q", r.text, want)
				}
			}
		})
	}
}

// A token store that cannot be read is no answer: the task is saved shared,
// as the safe default, the thread is told the store went unread rather than
// that the poster holds no subscription, and the error reaches the boundary.
func TestAnUnreadableTokenStoreSavesSharedAndSaysSo(t *testing.T) {
	w := newWorld(t)
	w.subscriptions.holders = []string{"member@example.com"}
	w.subscriptions.err = errors.New("secret manager: permission denied")
	ts := "1762351650.000100"
	w.slack.threads[channel+"/"+ts] = []app.Message{{User: member, Text: "<@" + bot + "> rotate the key", TS: ts}}

	err := w.handler.Handle(t.Context(), mention("Ev-store", member, ts, "", "<@"+bot+"> rotate the key"))
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("Handle = %v, want the unread store for the boundary to log", err)
	}
	saved, _ := w.lib.List()
	if len(saved) != 1 || !saved[0].Shared || saved[0].Owner() != "" {
		t.Fatalf("saved %+v, want one shared task", saved)
	}
	if len(w.slack.replies) != 1 {
		t.Fatalf("replies = %v, want one", w.slack.replies)
	}
	text := w.slack.replies[0].text
	if !strings.HasPrefix(text, "saved") || !strings.Contains(text, "shared with the team") ||
		strings.Contains(text, "you hold no subscription") {
		t.Errorf("reply = %q, want a shared save that does not claim the poster holds no subscription", text)
	}
}

// A mention with no thread drafts just that message, and is answered in a
// thread of its own.
func TestAMentionWithNoThreadDraftsJustTheMessage(t *testing.T) {
	w := newWorld(t)
	ts := "1762351600.000100"
	w.slack.threads[channel+"/"+ts] = []app.Message{{User: member, Text: "<@" + bot + "> rotate the key", TS: ts}}

	if err := w.handler.Handle(t.Context(), mention("Ev2", member, ts, "", "<@"+bot+"> rotate the key")); err != nil {
		t.Fatal(err)
	}
	if saved, _ := w.lib.List(); len(saved) != 1 {
		t.Fatalf("saved %d, want one", len(saved))
	}
	if len(w.slack.replies) != 1 || w.slack.replies[0].thread != ts {
		t.Errorf("replies = %v, want one, threaded on the message", w.slack.replies)
	}
}

// [review] in the mention holds the task's pull requests for a person to
// merge, is taken out of the words drafted, and the thread is told so.
func TestAReviewMarkHoldsTheTasksPullRequestsOpen(t *testing.T) {
	w := newWorld(t)
	ts := "1762351650.000100"
	text := "<@" + bot + "> rotate the key [Review]"
	w.slack.threads[channel+"/"+ts] = []app.Message{{User: member, Text: text, TS: ts}}

	if err := w.handler.Handle(t.Context(), mention("Ev9", member, ts, "", text)); err != nil {
		t.Fatal(err)
	}
	saved, _ := w.lib.List()
	if len(saved) != 1 || !saved[0].Review {
		t.Fatalf("saved = %+v, want one task held for review", saved)
	}
	if !strings.HasPrefix(w.draft.words[0], "rotate the key\n\n") {
		t.Errorf("the mark reached the draft's instruction: %q", w.draft.words[0])
	}
	if len(w.slack.replies) != 1 || !strings.Contains(w.slack.replies[0].text, "its pull requests stay open for a person to merge") {
		t.Errorf("replies = %v, want the hold named", w.slack.replies)
	}
}

// A DM is a mention: a member's direct message saves as one does.
func TestADirectMessageCountsAsAMention(t *testing.T) {
	w := newWorld(t)
	ts := "1762351700.000100"
	w.slack.threads["D1/"+ts] = []app.Message{{User: member, Text: "write the release note", TS: ts}}

	event := app.Event{ID: "Ev3", Type: "message", ChannelType: "im", Channel: "D1", User: member, Text: "write the release note", TS: ts, Self: bot, SelfApp: botApp}
	if err := w.handler.Handle(t.Context(), event); err != nil {
		t.Fatal(err)
	}
	if saved, _ := w.lib.List(); len(saved) != 1 {
		t.Fatalf("saved %d, want one", len(saved))
	}
}

// Acceptance 2: somebody the roster does not name, or names without the
// backlog-add grant, is declined in words in the thread, and nothing is saved.
func TestAMentionByAnUnmappedOrUngrantedUserIsDeclinedInWords(t *testing.T) {
	for _, tc := range []struct{ name, user, want string }{
		{"unmapped", "USTRANGER", "roster"},
		{"ungranted", "UGUEST", "backlog-add"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			ts := "1762351800.000100"
			w.slack.threads[channel+"/"+ts] = []app.Message{{User: tc.user, Text: "<@" + bot + "> do a thing", TS: ts}}

			if err := w.handler.Handle(t.Context(), mention("Ev-"+tc.name, tc.user, ts, "", "<@"+bot+"> do a thing")); err != nil {
				t.Fatal(err)
			}
			if saved, _ := w.lib.List(); len(saved) != 0 {
				t.Errorf("saved %v for a user the roster does not grant", saved)
			}
			if len(w.slack.replies) != 1 || w.slack.replies[0].thread != ts {
				t.Fatalf("replies = %v, want one decline in the thread", w.slack.replies)
			}
			text := w.slack.replies[0].text
			if !strings.HasPrefix(text, "declined") || !strings.Contains(text, tc.want) {
				t.Errorf("decline = %q, want it to say why, naming %q", text, tc.want)
			}
			if len(w.draft.words) != 0 {
				t.Error("a declined mention was drafted, spending the model on words nobody may save")
			}
		})
	}
}

// Acceptance 3: the bot's own messages are ignored, and another bot's are
// ignored unless they mention @cappy.
func TestBotMessagesAreIgnoredUnlessTheyMentionCappy(t *testing.T) {
	ts := "1762351900.000100"
	for _, tc := range []struct {
		name  string
		event app.Event
		saved int
	}{
		{"its own message in a DM", app.Event{ID: "Ev-own", Type: "message", ChannelType: "im", Channel: "D1", User: bot, BotID: "BMARIO", AppID: botApp, Text: "saved it", TS: ts}, 0},
		{"its own app, under another user", app.Event{ID: "Ev-own-app", Type: "message", ChannelType: "im", Channel: "D1", User: "UELSE", BotID: "BMARIO", AppID: botApp, Text: "<@" + bot + "> saved", TS: ts}, 0},
		{"another bot not mentioning it", app.Event{ID: "Ev-bot", Type: "message", ChannelType: "im", Channel: "D1", User: member, BotID: "BOTHER", Subtype: "bot_message", Text: "deploy finished", TS: ts}, 0},
		{"another bot mentioning it", app.Event{ID: "Ev-bot-mention", Type: "message", ChannelType: "im", Channel: "D1", User: member, BotID: "BOTHER", Subtype: "bot_message", Text: "<@" + bot + "> file the failed deploy", TS: ts}, 1},
		{"an edit", app.Event{ID: "Ev-edit", Type: "message", ChannelType: "im", Channel: "D1", Subtype: "message_changed", TS: ts}, 0},
		{"a channel message that is no mention", app.Event{ID: "Ev-channel", Type: "message", ChannelType: "channel", Channel: channel, User: member, Text: "<@" + bot + "> hi", TS: ts}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.slack.threads[tc.event.Channel+"/"+ts] = []app.Message{{User: tc.event.User, Text: tc.event.Text, TS: ts}}
			tc.event.Self, tc.event.SelfApp = bot, botApp

			if err := w.handler.Handle(t.Context(), tc.event); err != nil {
				t.Fatal(err)
			}
			saved, _ := w.lib.List()
			if len(saved) != tc.saved {
				t.Errorf("saved %d, want %d", len(saved), tc.saved)
			}
			if tc.saved == 0 && (len(w.slack.replies) != 0 || len(w.slack.reactions) != 0) {
				t.Errorf("an ignored message was answered: replies %v, reactions %v", w.slack.replies, w.slack.reactions)
			}
		})
	}
}

// Acceptance 4: the same event delivered twice saves one task and answers
// once, and so does the one message reaching the surface as two events.
func TestTheSameEventDeliveredTwiceSavesOneTask(t *testing.T) {
	w := newWorld(t)
	ts := "1762352000.000100"
	w.slack.threads[channel+"/"+ts] = []app.Message{{User: member, Text: "<@" + bot + "> once", TS: ts}}
	event := mention("Ev-again", member, ts, "", "<@"+bot+"> once")

	for range 2 {
		if err := w.handler.Handle(t.Context(), event); err != nil {
			t.Fatal(err)
		}
	}
	event.ID = "Ev-again-as-another"
	if err := w.handler.Handle(t.Context(), event); err != nil {
		t.Fatal(err)
	}
	if saved, _ := w.lib.List(); len(saved) != 1 {
		t.Errorf("saved %d tasks for one mention delivered three times, want one", len(saved))
	}
	if len(w.slack.replies) != 1 || len(w.slack.reactions) != 1 {
		t.Errorf("answered %d times and reacted %d, want once each", len(w.slack.replies), len(w.slack.reactions))
	}
}

// Acceptance 6, this package's half: nothing the handler holds can launch an
// agent. Its every port is one of the five declared here, and none of them has
// a method that queues, starts, resumes or dispatches work, so the negative is
// a property of the type and not of a path a test happened to take.
func TestNothingTheHandlerHoldsCanLaunchAnAgent(t *testing.T) {
	handler := reflect.TypeFor[app.Handler]()
	allowed := map[reflect.Type]bool{
		reflect.TypeFor[app.WebAPI]():        true,
		reflect.TypeFor[app.Drafting]():      true,
		reflect.TypeFor[app.Tasks]():         true,
		reflect.TypeFor[app.Roster]():        true,
		reflect.TypeFor[app.Directory]():     true,
		reflect.TypeFor[app.Subscriptions](): true,
	}
	for i := range handler.NumField() {
		field := handler.Field(i)
		if field.Type.Kind() != reflect.Interface {
			continue
		}
		if !allowed[field.Type] {
			t.Errorf("Handler.%s is a %s, a port this test has not read for launching", field.Name, field.Type)
		}
		for m := range field.Type.NumMethod() {
			name := field.Type.Method(m).Name
			for _, verb := range []string{"Launch", "Start", "Dispatch", "Submit", "Queue", "Resume", "Run"} {
				if strings.Contains(name, verb) {
					t.Errorf("Handler.%s has %s, and a Slack mention launches nothing", field.Name, name)
				}
			}
		}
	}
}

// failingSlack is the test's Web API with a thread that cannot be read or a
// permalink Slack will not give.
type failingSlack struct {
	*slack
	threadErr, linkErr error
}

func (s failingSlack) Thread(ctx context.Context, channel, ts string) ([]app.Message, error) {
	if s.threadErr != nil {
		return nil, s.threadErr
	}
	return s.slack.Thread(ctx, channel, ts)
}

func (s failingSlack) Permalink(ctx context.Context, channel, ts string) (string, error) {
	if s.linkErr != nil {
		return "", s.linkErr
	}
	return s.slack.Permalink(ctx, channel, ts)
}

// refusingTasks is a task library that refuses every save.
type refusingTasks struct{}

func (refusingTasks) Save(context.Context, string, string, agentrun.TaskOrigin, ...agentrun.SaveOption) (app.Saved, error) {
	return app.Saved{}, errors.New("library: disk full")
}

// bareDrafting drafts a prompt that does not carry the words, so not the
// permalink either.
type bareDrafting struct{}

func (bareDrafting) Draft(context.Context, string) app.Draft {
	return app.Draft{Title: "Rotate the key", Prompt: "Rotate the key."}
}

// A thread that cannot be read saves nothing, tells the thread so, and hands
// the boundary the wrapped cause.
func TestAThreadThatCannotBeReadSavesNothingAndSaysSo(t *testing.T) {
	w := newWorld(t)
	cause := errors.New("ratelimited")
	w.handler.Slack = failingSlack{slack: w.slack, threadErr: cause}
	ts := "1762352100.000100"

	err := w.handler.Handle(t.Context(), mention("Ev-thread", member, ts, "", "<@"+bot+"> rotate the key"))
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "slack: read the thread: ratelimited") {
		t.Errorf("Handle = %v, want the wrapped thread read failure", err)
	}
	if saved, _ := w.lib.List(); len(saved) != 0 {
		t.Errorf("saved %v from a thread never read", saved)
	}
	if len(w.draft.words) != 0 {
		t.Error("an unread thread was drafted")
	}
	if len(w.slack.replies) != 1 || w.slack.replies[0].text != "not saved: cappy could not read this thread" || w.slack.replies[0].thread != ts {
		t.Errorf("replies = %v, want the one read failure in the thread", w.slack.replies)
	}
	if len(w.slack.reactions) != 1 {
		t.Errorf("reactions = %v, want 👀 still", w.slack.reactions)
	}
}

// A permalink Slack will not give costs the link and not the save: the task
// is saved without one and the failure reaches the boundary.
func TestAPermalinkFailureStillSaves(t *testing.T) {
	w := newWorld(t)
	cause := errors.New("channel_not_found")
	w.handler.Slack = failingSlack{slack: w.slack, linkErr: cause}
	ts := "1762352200.000100"
	w.slack.threads[channel+"/"+ts] = []app.Message{{User: member, Text: "<@" + bot + "> rotate the key", TS: ts}}

	err := w.handler.Handle(t.Context(), mention("Ev-link", member, ts, "", "<@"+bot+"> rotate the key"))
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "slack: permalink: channel_not_found") {
		t.Errorf("Handle = %v, want the wrapped permalink failure", err)
	}
	saved, _ := w.lib.List()
	if len(saved) != 1 {
		t.Fatalf("saved %d, want one", len(saved))
	}
	if strings.Contains(saved[0].Prompt, "https://") || strings.Contains(saved[0].Prompt, "Slack thread:") {
		t.Errorf("the prompt names a link Slack never gave:\n%s", saved[0].Prompt)
	}
	if !strings.HasPrefix(w.draft.words[0], "rotate the key\n\nThe Slack thread it was asked in:\n") {
		t.Errorf("drafted %q, want the thread with no link", w.draft.words[0])
	}
	if len(w.slack.replies) != 1 || !strings.HasPrefix(w.slack.replies[0].text, "saved") {
		t.Errorf("replies = %v, want the save", w.slack.replies)
	}
}

// A save the library refuses tells the thread so and hands the boundary the
// wrapped refusal beside every other failure on the way.
func TestASaveTheLibraryRefusesSaysSo(t *testing.T) {
	w := newWorld(t)
	linkCause := errors.New("channel_not_found")
	w.handler.Slack = failingSlack{slack: w.slack, linkErr: linkCause}
	w.handler.Tasks = refusingTasks{}
	ts := "1762352300.000100"
	w.slack.threads[channel+"/"+ts] = []app.Message{{User: member, Text: "<@" + bot + "> rotate the key", TS: ts}}

	err := w.handler.Handle(t.Context(), mention("Ev-refused", member, ts, "", "<@"+bot+"> rotate the key"))
	if err == nil || !strings.Contains(err.Error(), "slack: save: library: disk full") || !errors.Is(err, linkCause) {
		t.Errorf("Handle = %v, want the wrapped refusal and the permalink failure", err)
	}
	if len(w.slack.replies) != 1 || w.slack.replies[0].text != "not saved: the task library refused it" {
		t.Errorf("replies = %v, want the refusal in the thread", w.slack.replies)
	}
}

// The permalink is in the saved prompt once: appended where the draft left it
// out, not again where the draft already carries it.
func TestThePermalinkIsInThePromptOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		bare bool
	}{{"draft leaves it out", true}, {"draft carries it", false}} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			if tc.bare {
				w.handler.Drafting = bareDrafting{}
			}
			ts := "1762352400.000100"
			w.slack.threads[channel+"/"+ts] = []app.Message{{User: member, Text: "<@" + bot + "> rotate the key", TS: ts}}

			if err := w.handler.Handle(t.Context(), mention("Ev-once", member, ts, "", "<@"+bot+"> rotate the key")); err != nil {
				t.Fatal(err)
			}
			saved, _ := w.lib.List()
			if len(saved) != 1 {
				t.Fatalf("saved %d, want one", len(saved))
			}
			permalink := "https://acme.slack.com/archives/" + channel + "/p" + ts
			if n := strings.Count(saved[0].Prompt, permalink); n != 1 {
				t.Errorf("the prompt carries the permalink %d times, want once:\n%s", n, saved[0].Prompt)
			}
			if tc.bare && saved[0].Prompt != "Rotate the key.\n\nSlack thread: "+permalink {
				t.Errorf("prompt = %q, want the draft with the link appended", saved[0].Prompt)
			}
		})
	}
}
