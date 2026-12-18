// Package slack discovers messages in the Slack channels the bot was invited to and
// hands their bytes to cappy's custody.
//
// It is an intake adapter rather than a Slack client: what it produces is
// captured artifacts with the association Slack asserts about them, and every
// message is stored as the raw JSON Slack answered with. The two Web API methods
// it needs are called by hand over internal/platform/httpx rather than through
// slack-go — that library is a full workspace SDK with a socket-mode runtime and
// an events server attached, and a capture that reads two GETs should not carry
// the surface area to post as a bot.
//
// The bytes are the artifact, and no projection of them is built here. The same
// sentence as the HubSpot adapter's, for the same reason: turning a channel into
// Markdown means deciding what a message document *is*, and this unit
// deliberately does not invent that contract while the corpus is what needs
// saving.
//
// Why now, and what this deliberately does not do. The metadata the lab
// transcribes by hand — crop, cover, grouping, coordinates — arrives as prose in
// customer channels and is retained nowhere durable. This captures it. It does
// **not** interpret it, does not resolve which project a message is about, and
// writes nothing to any database: the write target is keyed by sample UUIDs that
// do not exist until the intake app mints them, and the project a message
// belongs to is not derivable from the channel, because one customer has several
// concurrent projects. Both are other units' problems, and a capture that
// pretended otherwise would be guessing.
//
// The channels read are the ones the bot was invited to (Client.Joined), never
// every channel it can see: a capture of those would be reading
// customer-confidential commercial material into a bucket on nobody's decision.
// Rejected: an operator-kept id list, which went stale every time a channel was
// archived or created, and named exactly the bot's memberships anyway.
package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// KindMessage is the only artifact kind a channel yields. A channel is not an
// artifact — it holds no bytes of its own — and neither is a thread: what a
// thread knows about its replies travels with each of them.
const KindMessage = "message"

// mediaTypeMessage is what the custodied bytes are. Slack's own JSON, verbatim:
// a re-encoded copy would be cappy's rendering of the record rather than the
// record.
const mediaTypeMessage = "application/json"

// capturedSubtypes are the message subtypes cappy takes custody of.
//
// An ordinary message a person typed carries **no** subtype at all, which is the
// empty string here. The three named ones are also messages a person wrote: a
// file share is a paste with an attachment, a thread broadcast is a threaded
// reply also sent to the channel, and a `/me` line is prose.
//
// Everything else is skipped, and it is an allow-list rather than a skip-list —
// the opposite of the HubSpot adapter's rule, deliberately. HubSpot's `type` has
// three documented values and messages are one of them; Slack's `subtype` is an
// open, undocumented-in-full set dominated by channel furniture (joins, leaves,
// topic changes, pins, huddle notices) that grows whenever Slack ships a
// feature. A skip-list would take custody of every new kind of furniture Slack
// invents; an allow-list captures nothing new until somebody decides it is
// worth capturing.
//
// `bot_message` is the deliberate omission worth naming, and it is a knob rather
// than a principle. Bot traffic in these channels is overwhelmingly alerting,
// and the people who paste sample metadata paste it by hand. An integration that
// forwarded customer email into a channel would arrive as `bot_message` and
// would be missed — if that starts happening, this is the line that changes.
var capturedSubtypes = map[string]struct{}{
	"":                 {},
	"file_share":       {},
	"thread_broadcast": {},
	"me_message":       {},
}

// Discovered is one message Slack holds, with the bytes already in hand.
//
// There is no second fetch. A channel's history answers with each message in
// full, so re-requesting one would cost a round trip to receive what cappy
// already has — and would record, as the custodied artifact, bytes fetched at a
// different instant from the metadata beside them.
type Discovered struct {
	Kind      string
	ChannelID string
	// TS is Slack's own identifier for the message: an epoch-seconds string with
	// six decimal places, unique within its channel. Kept as the string Slack
	// sent rather than as a time, because it is an identifier that happens to
	// look like a timestamp, and a float round trip would change it.
	TS string
	// Locator is the message's own stable name, and it is (channel, ts) because
	// a Slack ts is unique only within its channel. That is what lets the
	// artifact store recognise a re-fetch of something it already holds.
	Locator   string
	MediaType string
	// Association is what only the fetch could have known, recorded as Slack
	// stated it, and never reconstructed from the bytes afterwards.
	Association domain.Association

	// raw is Slack's message object, byte for byte as it arrived. Unexported so
	// the only way to hold these bytes is to have received them from Slack:
	// custody of bytes nobody fetched is the one thing an intake adapter must
	// not make possible.
	raw []byte
}

// Sweep is what one pass over the channel list found.
type Sweep struct {
	Found []Discovered
	// Channels is how many channels this sweep read, including the ones that
	// held nothing capturable. Reported alongside the messages because the two
	// answer different questions: a channel read and found empty and a channel
	// never read are different facts, and only the first is behind the watermark.
	Channels int
	// Watermark is the newest message timestamp this sweep saw, across every
	// channel and including messages it skipped.
	//
	// Skipped messages move it on purpose. A channel whose newest traffic is all
	// joins and leaves would otherwise be re-read from the same position forever.
	// A zero value — an empty sweep — leaves the caller's stored watermark where
	// it is rather than rewinding it.
	Watermark time.Time
	// Unreachable lists the channels Slack refused to the bot as gone or not
	// joined between listing and reading (see unreachable). Not read, so not
	// behind the watermark: a channel the bot is newly invited into needs a
	// --full run for its history before the watermark.
	Unreachable []string
}

// Connector reads a list of channels.
type Connector struct {
	client *Client
	// channels is the list, in the order Slack listed it.
	channels []string
}

// New returns a Connector over the given channel ids.
//
// The ids are the caller's, always: Joined's, never a name match or prefix.
func New(client *Client, channels []string) *Connector {
	return &Connector{client: client, channels: channels}
}

// ErrNoChannels is returned by a sweep with nothing to read. It is an error and
// not an empty result: a bot in no channel has almost certainly lost its
// invitations or its workspace, and reporting "0 messages, success" would
// move nothing and look exactly like a quiet week.
var ErrNoChannels = fmt.Errorf("slack: no channels to read")

// Collect discovers every capturable message newer than since, in every
// joined channel, plus the replies to every thread it meets.
//
// It returns an error the moment anything fails, save a channel the bot can no
// longer read at all (unreachable), which is listed and passed over: a channel
// archived between listing and reading would otherwise fail the run, and that
// stops the whole workspace's capture over one channel nobody can read anyway.
// For everything else the rule is the one that matters here: a channel quietly skipped is a hole the single shared watermark
// moves past, and nothing ever looks behind it again. A capture that cannot be
// completed is stopped instead, and the caller keeps the watermark it already
// had. The same rule, and the same reasoning, as the HubSpot sweep.
//
// **The one gap, stated rather than hidden.** `conversations.history` answers
// with a channel's top-level messages, and a reply posted into a thread does not
// re-surface its parent. So a reply added today to a thread started before the
// watermark is not seen by an incremental sweep, and is captured only by a run
// with since zero. This is a property of the Slack API, not a choice — there is
// no "messages changed since" method — and the mitigation is a periodic full
// read rather than a cleverer incremental one.
func (c *Connector) Collect(ctx context.Context, since time.Time) (Sweep, error) {
	if len(c.channels) == 0 {
		return Sweep{}, ErrNoChannels
	}

	var sweep Sweep
	// Guards against a channel listed twice, which would otherwise be read twice
	// and report double the messages it holds.
	seen := make(map[string]struct{}, len(c.channels))

	for _, channel := range c.channels {
		channel = strings.TrimSpace(channel)
		if channel == "" {
			continue
		}
		if _, repeated := seen[channel]; repeated {
			continue
		}
		seen[channel] = struct{}{}

		found, newest, err := c.channel(ctx, channel, since)
		if code, ok := Code(err); ok && unreachable(code) {
			sweep.Unreachable = append(sweep.Unreachable, channel)
			continue
		}
		if err != nil {
			return Sweep{}, err
		}
		sweep.Channels++
		sweep.Found = append(sweep.Found, found...)
		// `newest` and not the newest of `found`: the watermark is the position
		// this sweep *read to*, and a message it declined to capture was still
		// read. See Sweep.Watermark.
		if newest.After(sweep.Watermark) {
			sweep.Watermark = newest
		}
	}

	if sweep.Channels == 0 {
		return Sweep{}, ErrNoChannels
	}
	return sweep, nil
}

// unreachable is whether Slack's code says the channel is gone or the bot is
// not in it, rather than that the read failed: the listing is stale, and
// rereading it next hour will not change the answer.
func unreachable(code string) bool {
	switch code {
	case "not_in_channel", "channel_not_found", "is_archived":
		return true
	}
	return false
}

// channel reads one channel's window and every thread inside it, returning what
// it captured and the newest timestamp it saw — captured or not.
func (c *Connector) channel(ctx context.Context, channelID string, since time.Time) ([]Discovered, time.Time, error) {
	raw, err := c.client.getPaged(ctx, c.historyURL(channelID, since))
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("slack: read channel %s: %w", channelID, err)
	}

	found, threads, newest := c.harvest(channelID, raw)

	for _, parent := range threads {
		// Every reply, not only the ones after `since`. A thread cappy is
		// reading for the first time is read whole: its replies are the answers
		// to the message that made it worth capturing, and Slack charges the
		// same one call whether or not a window is applied. The cost is
		// re-fetching bytes the store already recognises.
		replies, err := c.client.getPaged(ctx, c.repliesURL(channelID, parent))
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("slack: read thread %s in channel %s: %w", parent, channelID, err)
		}
		// The parent is the first row of its own reply listing. Dropped here
		// rather than deduplicated later: it is already in `found` from the
		// history call, with identical bytes, and counting it twice would report
		// more messages than the channel holds.
		replyFound, _, newestReply := c.harvest(channelID, replies)
		// A reply is newer than its parent, and the parent is what the window
		// filtered on — so a thread is the one place the watermark can be moved
		// by something the window never saw. That is correct: the reply was read.
		if newestReply.After(newest) {
			newest = newestReply
		}
		for _, reply := range replyFound {
			if reply.TS == parent {
				continue
			}
			found = append(found, reply)
		}
	}
	return found, newest, nil
}

// harvest decodes a page of messages, returning the capturable ones, the
// timestamps of every thread parent among them, and the newest timestamp it saw
// — including on the messages it declined to capture.
func (c *Connector) harvest(channelID string, raw []json.RawMessage) ([]Discovered, []string, time.Time) {
	found := make([]Discovered, 0, len(raw))
	var threads []string
	var newest time.Time

	for _, item := range raw {
		var record messageRecord
		if err := json.Unmarshal(item, &record); err != nil {
			// A row Slack sent that is not an object cappy can read at all. Not
			// fatal, and not silent either: it is skipped here and the sweep's
			// own counts show fewer messages than the channel holds. Making it
			// fatal would let one malformed row stop a capture of thousands.
			continue
		}
		// A message with no ts cannot be named, so nothing could recognise a
		// re-fetch of it. Storing it under a locator that does not resolve is
		// worse than not storing it.
		if record.TS == "" {
			continue
		}
		// Before the capture decision, deliberately: a channel whose newest
		// traffic is all joins and leaves must still advance, or it is re-read
		// from the same position forever.
		if at, ok := parseTS(record.TS); ok && at.After(newest) {
			newest = at
		}
		// A thread parent is a message whose thread_ts is its own ts. Collected
		// whether or not the parent itself is capturable: a join notice that
		// somehow grew a thread still has replies worth reading, and the two
		// decisions are independent.
		if record.ThreadTS == record.TS && record.ReplyCount > 0 {
			threads = append(threads, record.TS)
		}
		if _, captured := capturedSubtypes[record.Subtype]; !captured {
			continue
		}

		found = append(found, Discovered{
			Kind:      KindMessage,
			ChannelID: channelID,
			TS:        record.TS,
			Locator:   messageLocator(channelID, record.TS),
			MediaType: mediaTypeMessage,
			// Retained exactly as it arrived, including edits, attachments and
			// reactions. What cappy does not read into a struct is still in the
			// bytes, which is the point of storing the bytes.
			raw:         append([]byte(nil), item...),
			Association: association(channelID, record),
		})
	}
	return found, threads, newest
}

// messageLocator is the source's own stable name for one message: the channel
// and the ts, which together are unique and never change. Not a URL — a Slack
// permalink needs the workspace domain, which is in no payload read here, and a
// link assembled from a guessed domain resolves to somebody else's workspace or
// to nothing. The same reasoning the HubSpot adapter records for omitting a
// deep link.
func messageLocator(channelID, ts string) string {
	return "slack/channels/" + channelID + "/messages/" + ts
}

// association is what only the fetch could have known about this message.
func association(channelID string, record messageRecord) domain.Association {
	assoc := domain.Association{
		// The channel, named as the series it is. Not PairKey and not
		// OccurrenceKey: those two are the only keys that ever merge two
		// captures automatically, and two messages in one channel are two
		// messages.
		//
		// The channel and not the thread, although the thread is the closer
		// analogue of a HubSpot conversation. Two reasons: most messages are in
		// no thread, so a thread key would be empty for the majority and would
		// leave them related to nothing; and `thread_ts` is in the bytes, which
		// is where anything recoverable from the bytes belongs. The channel id
		// is **not** in the bytes — `conversations.history` does not echo it —
		// so it is recorded here or it is lost.
		//
		// The id and not the name. A Slack channel can be renamed and its id
		// cannot, so the name is a label for a human and the id is the fact.
		// Capturing the name would also mean a `conversations.list` call and a
		// `channels:read` scope this adapter otherwise does not need.
		SeriesKey: channelID,
		// No Title. A Slack message has no subject, and synthesising one from
		// the first line of the text would be cappy asserting something Slack
		// did not.
	}

	if at, ok := parseTS(record.TS); ok {
		// Slack's ts *is* when the message was posted — the event itself rather
		// than a proxy for it, unlike a Teams transcript published minutes after
		// the meeting it describes. So this earns datetime precision, which is
		// reserved for a source stating the occurrence's own instant.
		assoc.OccurredAt = at
		assoc.OccurredAtSource = domain.DateSourceProvided
		assoc.OccurredAtPrecision = domain.DatePrecisionDateTime
	}

	// The author, as a sender. A channel message has no recipient list — the
	// channel is who received it, and that is already the SeriesKey — so
	// recording every other member as a recipient would be cappy inventing a
	// roster Slack never stated.
	if handle := record.author(); handle != "" {
		assoc.Participants = append(assoc.Participants, domain.Participant{
			DisplayName: record.UserProfile.DisplayName,
			Handle:      handle,
			Role:        "sender",
		})
	}
	return assoc
}

// Fetch hands over the message's bytes. The caller closes the reader.
//
// The bytes were captured during discovery, so this reads no network — the
// signature matches the other connectors so one custody loop can serve all of
// them without knowing which source it is holding.
func (c *Connector) Fetch(ctx context.Context, artifact Discovered) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(artifact.raw) == 0 {
		// A Discovered that came from anywhere but a sweep. Handing back an
		// empty body would store zero bytes under a real locator and record a
		// hash of nothing as this message's identity.
		return nil, fmt.Errorf("slack: %s has no captured bytes", artifact.Locator)
	}
	return io.NopCloser(bytes.NewReader(artifact.raw)), nil
}

// CutoffFrom is where a sweep starts reading: the stored watermark exactly, with
// no leeway, or the beginning of the channel when full is set.
//
// Zero leeway, and it is safe for a reason worth stating. The stored watermark
// is written as RFC3339, which carries no fractional seconds, so reading it back
// **truncates** — a watermark of 12:00:03.472 returns as 12:00:03. Truncation
// moves the cutoff earlier, so the next sweep re-reads a fraction of a second of
// messages it already holds and the artifact store recognises them. The error is
// in the direction that costs a re-fetch rather than the one that loses a
// message, which is the only direction it may be in.
//
// full is the escape hatch, and it is the only way back past the watermark: an
// incremental sweep can never reach a message older than the position it starts
// from. It is also the only way to pick up a reply posted into a thread older
// than the watermark — see Collect for why that gap exists.
func CutoffFrom(watermark time.Time, full bool) time.Time {
	if full {
		return time.Time{}
	}
	return watermark
}

func (c *Connector) historyURL(channelID string, since time.Time) string {
	query := url.Values{}
	query.Set("channel", channelID)
	query.Set("limit", strconv.Itoa(pageSize))
	// `oldest` is exclusive unless `inclusive` is set, and it is deliberately not
	// set: the watermark names a message already captured, and re-capturing it
	// every run would be one guaranteed redundant round trip per channel per run.
	if !since.IsZero() {
		query.Set("oldest", formatTS(since))
	}
	return c.client.BaseURL() + historyPath + "?" + query.Encode()
}

func (c *Connector) repliesURL(channelID, parentTS string) string {
	query := url.Values{}
	query.Set("channel", channelID)
	query.Set("ts", parentTS)
	query.Set("limit", strconv.Itoa(pageSize))
	return c.client.BaseURL() + repliesPath + "?" + query.Encode()
}

// parseTS reads a Slack timestamp. The format is epoch seconds, a dot, and six
// digits of microseconds.
//
// Parsed by splitting on the dot rather than through a float, because a float64
// cannot hold ten significant digits and six decimals without rounding — and
// this value is an identifier, so a ts that came back one microsecond different
// would name a message that does not exist. Only the time is derived this way;
// the identifier itself is always kept as the string Slack sent.
func parseTS(ts string) (time.Time, bool) {
	seconds, fraction, _ := strings.Cut(ts, ".")

	sec, err := strconv.ParseInt(seconds, 10, 64)
	if err != nil {
		return time.Time{}, false
	}

	// Right-padded to microseconds so "1.5" reads as half a second rather than
	// five microseconds. Slack always sends six digits; a shorter one is a value
	// from somewhere else, and reading it wrong silently would be worse than
	// reading it generously.
	fraction = (fraction + "000000")[:6]
	micros, err := strconv.ParseInt(fraction, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(sec, micros*int64(time.Microsecond)).UTC(), true
}

// formatTS writes a cutoff the way Slack writes one. The inverse of parseTS, and
// only ever applied to a watermark — never to a message's own identifier, which
// travels as the string it arrived as.
func formatTS(at time.Time) string {
	at = at.UTC()
	return fmt.Sprintf("%d.%06d", at.Unix(), at.Nanosecond()/int(time.Microsecond))
}

// The Slack payload cappy reads, named for what it is rather than mirrored
// wholesale: every field here is one this package uses. What is *not* read is
// still captured — the custodied artifact is the whole message object, so a
// field nobody has needed yet is preserved in the bytes rather than lost to this
// struct's shape.
type messageRecord struct {
	TS         string `json:"ts"`
	ThreadTS   string `json:"thread_ts"`
	ReplyCount int    `json:"reply_count"`
	Subtype    string `json:"subtype"`
	User       string `json:"user"`
	BotID      string `json:"bot_id"`

	// UserProfile is present on some history payloads and absent on most. Read
	// opportunistically: when Slack states a display name it is worth recording,
	// and when it does not, resolving one would mean a `users.info` call per
	// author and a `users:read` scope for a label.
	UserProfile struct {
		DisplayName string `json:"display_name"`
	} `json:"user_profile"`
}

// author is the source's own address for whoever posted this. A user id, or a
// bot id when a bot posted it. Not a name: a Slack user id is stable and a
// display name is not, and resolving ids to people across sources is explicitly
// not this slice's problem.
func (m messageRecord) author() string {
	if m.User != "" {
		return m.User
	}
	return m.BotID
}
