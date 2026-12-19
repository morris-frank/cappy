package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
)

// operation is the one catalogue row this surface answers, backlog-add's
// Slack binding, and the roster grant a mention needs.
const operation = "backlog-add"

// Handler answers each event the adapter hands it. Its zero value is not
// usable: every port and the directory are the composition root's.
type Handler struct {
	Slack    WebAPI
	Drafting Drafting
	Tasks    Tasks
	Roster   Roster
	// Directory is the worker's Slack roster, terraform's, as Slack
	// identities, each naming the address the Roster grants: the only
	// way a Slack user becomes an address, since this app asks Slack for no
	// email (its manifest has no users:read.email).
	Directory Directory
	// Subscriptions says whom the worker holds a Claude token for: a task
	// is its poster's where it does, spending their subscription, and
	// shared with the team where it does not, cannot say, or is nil.
	Subscriptions Subscriptions

	seen seen
}

// Routed is the catalogue rows this surface answers, for the conformance walk.
func Routed() []string { return []string{operation} }

// Handle answers one event: nothing for one not addressed to @cappy or
// already answered, else 👀, then a saved task or a decline in the thread.
// The error is what the boundary logs; what the thread was told is said in
// it already.
func (h *Handler) Handle(ctx context.Context, e Event) error {
	if !addressed(e) || !h.seen.first(e.ID, e.Channel+"/"+e.TS) {
		return nil
	}
	root := e.ThreadTS
	if root == "" {
		root = e.TS
	}
	// A reaction that fails costs the acknowledgement and not the save.
	reacted := h.Slack.React(ctx, e.Channel, e.TS, "eyes")

	address, decline := h.gate(ctx, e.User)
	if decline != "" {
		return errors.Join(reacted, h.Slack.Reply(ctx, e.Channel, root, decline))
	}
	thread, permalink, linkErr, err := h.read(ctx, e.Channel, root)
	if err != nil {
		return errors.Join(reacted, err,
			h.Slack.Reply(ctx, e.Channel, root, "not saved: cappy could not read this thread"))
	}
	reply, heldErr, err := h.save(ctx, e, address, thread, permalink)
	if err != nil {
		return errors.Join(reacted, linkErr, heldErr, err,
			h.Slack.Reply(ctx, e.Channel, root, "not saved: the task library refused it"))
	}
	return errors.Join(reacted, linkErr, heldErr, h.Slack.Reply(ctx, e.Channel, root, reply))
}

// gate is the roster address user asks as, or the decline the thread is
// told instead: unmapped where the directory names nobody, declined where
// the roster does not grant the operation.
func (h *Handler) gate(ctx context.Context, user string) (address, decline string) {
	address, mapped := h.Directory.Address(ctx, user)
	switch {
	case !mapped:
		return "", unmapped
	case h.Roster == nil || !h.Roster.Entitled(address, operation):
		return "", declined
	}
	return address, ""
}

// read is the thread rooted at root and its permalink. A thread that cannot
// be read is err, and nothing is saved; a permalink that cannot be had is
// linkErr and an empty link, since a thread with no link is still the
// thread: the link is a convenience the prompt carries where Slack gave one.
func (h *Handler) read(ctx context.Context, channel, root string) (thread []Message, permalink string, linkErr, err error) {
	thread, err = h.Slack.Thread(ctx, channel, root)
	if err != nil {
		return nil, "", nil, fmt.Errorf("slack: read the thread: %w", err)
	}
	permalink, linkErr = h.Slack.Permalink(ctx, channel, root)
	if linkErr != nil {
		permalink, linkErr = "", fmt.Errorf("slack: permalink: %w", linkErr)
	}
	return thread, permalink, linkErr, nil
}

// save drafts the task from the mention and its thread, carries the
// permalink in the prompt once, and saves it for address. It returns the
// reply naming the save, heldErr where the token store went unread, and err
// where the library refused the task.
func (h *Handler) save(ctx context.Context, e Event, address string, thread []Message, permalink string) (reply string, heldErr, err error) {
	asked, review := marked(instruction(e.Text, e.Self))
	draft := h.Drafting.Draft(ctx, words(asked, thread, permalink, e.Self))
	prompt := draft.Prompt
	if permalink != "" && !strings.Contains(prompt, permalink) {
		prompt += "\n\nSlack thread: " + permalink
	}
	held, heldErr := h.holds(ctx, address)
	saved, err := h.Tasks.Save(ctx, draft.Title, prompt, agentrun.OriginSlack.By(address), agentrun.Shared(held != subscribed), agentrun.Review(review))
	if err != nil {
		return "", heldErr, fmt.Errorf("slack: save: %w", err)
	}
	return savedReply(saved, address, held, review, draft.Declined), heldErr, nil
}

// holding is what the worker knows of a poster's subscription.
type holding int

const (
	unsubscribed holding = iota
	subscribed
	// unread is a token store that could not be read: no answer, so the
	// task is shared, and the thread is not told the poster holds none.
	unread
)

// holds is whether address holds a subscription on this worker. A store
// that cannot be read is unread and an error for the boundary to log,
// never a decline: the save goes ahead, shared.
func (h *Handler) holds(ctx context.Context, address string) (holding, error) {
	if h.Subscriptions == nil {
		return unsubscribed, nil
	}
	ok, err := h.Subscriptions.Holds(ctx, address)
	switch {
	case err != nil:
		return unread, fmt.Errorf("slack: read the stored Claude tokens, saving shared: %w", err)
	case ok:
		return subscribed, nil
	}
	return unsubscribed, nil
}

// The two declines. Neither names the roster's contents or anybody else.
const (
	unmapped = "declined: your Slack account is on no row of cappy's roster, so cappy cannot say who is asking; " +
		"the operator adds your Slack id to terraform's Slack roster"
	declined = "declined: " + operation + " is not among what the roster grants you; the operator grants it"
)

// addressed is whether e is somebody asking @cappy: a mention, or a direct
// message, never the app's own message, and another bot's only where it
// mentions @cappy. An edit, a deletion or a join is nobody asking.
func addressed(e Event) bool {
	if e.User == e.Self || e.SelfApp != "" && e.AppID == e.SelfApp {
		return false
	}
	switch e.Subtype {
	case "", "bot_message", "file_share", "thread_broadcast":
	default:
		return false
	}
	mentions := e.Self != "" && strings.Contains(e.Text, "<@"+e.Self)
	if e.BotID != "" || e.Subtype == "bot_message" {
		return mentions
	}
	switch e.Type {
	case "app_mention":
		return true
	case "message":
		return e.ChannelType == "im"
	}
	return false
}

// mentionOf matches a user mention as Slack writes one, <@U123> or
// <@U123|name>.
var mentionOf = regexp.MustCompile(`<@([A-Z0-9]+)(\|[^>]*)?>`)

// instruction is the mention's words with @cappy's own mention taken out.
func instruction(text, self string) string {
	return strings.Join(strings.Fields(naming(text, self, "")), " ")
}

// reviewMark is how a mention asks for its task's pull requests to be left
// open: the library section's own spelling of the flag, since Slack has no
// flags and a word in the prose never reaches the integrator that merges.
var reviewMark = regexp.MustCompile(`(?i)\[review\]`)

// marked is the instruction without its review mark, and whether it had one.
func marked(instruction string) (string, bool) {
	if !reviewMark.MatchString(instruction) {
		return instruction, false
	}
	return strings.Join(strings.Fields(reviewMark.ReplaceAllString(instruction, " ")), " "), true
}

// naming writes @cappy's own mention in text as as, and every other as Slack
// wrote it: an id a reader of the task would not know is cappy.
func naming(text, self, as string) string {
	return mentionOf.ReplaceAllStringFunc(text, func(m string) string {
		if mentionOf.FindStringSubmatch(m)[1] == self {
			return as
		}
		return m
	})
}

// words is what is drafted: the instruction, then the whole thread it was
// asked in, each message by its author's Slack id, and where it lives.
func words(instruction string, thread []Message, permalink, self string) string {
	var b strings.Builder
	if instruction != "" {
		b.WriteString(instruction + "\n\n")
	}
	b.WriteString("The Slack thread it was asked in")
	if permalink != "" {
		b.WriteString(", " + permalink)
	}
	b.WriteString(":\n")
	for _, m := range thread {
		author := m.User
		if author == "" {
			author = m.BotID
		}
		b.WriteString("<@" + author + ">: " + strings.TrimSpace(naming(m.Text, self, "@cappy")) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// savedReply names what was saved, whom for, whose subscription it spends
// and where it is tracked.
func savedReply(saved Saved, address string, held holding, review bool, draftDeclined string) string {
	text := "saved *" + escape(saved.Title) + "* (`" + saved.ID + "`) for " + address
	switch held {
	case subscribed:
		text += ", on your subscription"
	case unread:
		text += ", shared with the team: cappy could not read whether you hold a subscription on this worker"
	default:
		text += ", shared with the team: you hold no subscription on this worker"
	}
	if review {
		text += ", held for review: its pull requests stay open for a person to merge"
	}
	switch {
	case saved.Issue != "":
		text += " · Linear " + escape(saved.Issue)
	case saved.IssueNote != "":
		text += " · not in Linear: " + escape(saved.IssueNote)
	default:
		text += " · no Linear issue: no tracker is configured"
	}
	if draftDeclined != "" {
		text += "\nsaved as typed: " + escape(draftDeclined)
	}
	return text
}

// escape is Slack's mrkdwn escaping: the three characters it reads as markup.
func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// seenCap bounds what seen remembers. Slack redelivers an unacknowledged
// event three times within minutes, and this surface acknowledges at once,
// so a few thousand keys is days of mentions, not a leak.
const seenCap = 4096

// seen is every event this process answered, by event_id and by the message
// it was about: a redelivery has the first's id, and one message reaching the
// surface as two events has the same channel and ts. In memory: a restart
// forgets, and Slack does not redeliver an event acknowledged before it.
type seen struct {
	mu    sync.Mutex
	keys  map[string]bool
	order []string
}

// first is true once per key set: false where any key was seen before.
func (s *seen) first(keys ...string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keys == nil {
		s.keys = map[string]bool{}
	}
	for _, k := range keys {
		if k != "" && s.keys[k] {
			return false
		}
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		s.keys[k] = true
		s.order = append(s.order, k)
	}
	for len(s.order) > seenCap {
		delete(s.keys, s.order[0])
		s.order = s.order[1:]
	}
	return true
}
