// Package hubspot discovers messages in a HubSpot conversations inbox and hands
// their bytes to cappy's custody.
//
// It is an intake adapter rather than a CRM client: what it produces is
// captured artifacts with the association HubSpot asserts about them, and every
// message is stored as the raw JSON HubSpot answered with, less the signature
// on an attachment URL — see unsignAttachments. No Go SDK covers this surface —
// the official alpha and belong-inc/go-hubspot both ship only CustomChannels
// and VisitorIdentification — so the two Conversations endpoints are called by
// hand over internal/platform/httpx.
//
// The bytes are the artifact, and no projection of them is built here. A
// message is not a document cappy has a contract for: turning a thread into
// Markdown or an email means deciding what a message document *is*, and this
// unit deliberately does not invent that contract while the corpus is what
// needs saving.
//
// Why now. HubSpot's replacement lands at the January 2027 renewal, after which
// this corpus is unfetchable — so capture runs ahead of interpretation, which
// can be redone from custodied bytes at any time. Reactive automation is not
// moving: the live n8n workflow still reacts to conversations, and cappy only
// captures them.
package hubspot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"time"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// KindMessage is the only artifact kind a conversations inbox yields. A thread
// is not an artifact: it holds no bytes of its own, and what it knows about its
// messages travels with each of them as an association.
const KindMessage = "message"

// mediaTypeMessage is what the custodied bytes are. HubSpot's own JSON,
// verbatim: a re-encoded copy would be cappy's rendering of the record rather
// than the record.
const mediaTypeMessage = "application/json"

// messageType is the only value of a row's `type` cappy captures.
//
// The other documented values — COMMENT, WELCOME_MESSAGE — and any HubSpot adds
// later are not messages between people: a comment is an internal note on the
// thread, and a welcome message is chat furniture the portal emitted. Skipping
// anything that is not MESSAGE is carried over verbatim from the n8n workflow
// this replaces, where it earned its place, and it is a *skip* rather than a
// filter on a known list so a value nobody has seen yet cannot arrive as a
// captured artifact nothing can interpret.
const messageType = "MESSAGE"

// Discovered is one message HubSpot holds, with the bytes already in hand.
//
// There is no second fetch. The thread's message listing answers with each
// message in full, so re-requesting one by id would cost a round trip per
// message to receive what cappy already has — and would record, as the
// custodied artifact, bytes fetched at a different instant from the metadata
// beside them.
type Discovered struct {
	Kind      string
	ThreadID  string
	MessageID string
	// Locator is the message's own API path, which is stable across runs and
	// re-resolvable by hand. That is what lets the artifact store recognise a
	// re-fetch of something it already holds.
	Locator   string
	MediaType string
	// Association is what only the fetch could have known, recorded as HubSpot
	// stated it, and never reconstructed from the bytes afterwards.
	Association domain.Association

	// raw is HubSpot's message object, byte for byte as it arrived. Unexported
	// so the only way to hold these bytes is to have received them from
	// HubSpot: custody of bytes nobody fetched is the one thing an intake
	// adapter must not make possible.
	raw []byte
}

// Sweep is what one pass over the inbox found.
type Sweep struct {
	Found []Discovered
	// Threads is how many distinct threads this sweep read, including the ones
	// that held nothing capturable. Reported alongside the messages because the
	// two answer different questions: a window with a hundred threads and no
	// messages is a window cappy read, and its watermark moves.
	Threads int
	// Watermark is the newest latestMessageTimestamp across every thread this
	// sweep read, whether or not the thread yielded a message.
	//
	// It is the position actually reached rather than the clock at the start of
	// the run. Threads with no capturable rows still move it, or an inbox whose
	// newest threads are all system chatter would be re-read forever; and a
	// zero value — an empty sweep — leaves the caller's stored watermark where
	// it is rather than rewinding it.
	Watermark time.Time
}

// Connector reads one portal's conversations inbox.
type Connector struct{ client *Client }

// New returns a Connector.
//
// There is no Progress option, deliberately. Three Progress interfaces already
// exist in this repository and are being converged into one platform port; a
// fourth spelling of the same idea would be work for that unit to undo. A
// capture that wants to be watched should wait for the shared port rather than
// add to the pile it is there to remove.
func New(client *Client) *Connector { return &Connector{client: client} }

// Collect discovers every capturable message in every thread whose latest
// message is newer than since.
//
// It returns an error the moment anything fails, and that is the rule that
// matters here: exhausted retries abort the sweep and never fold into
// skip-and-continue. The Teams sweep can report one organizer of forty as
// failed and keep the rest, because an organizer is an independent slice and
// its failure is visible in the run's own summary. A thread is not independent:
// threads are read against a single watermark, so a thread quietly skipped is a
// hole the watermark moves past and nothing ever looks behind again. A capture
// that cannot be completed is stopped instead, and the caller keeps the
// watermark it already had.
func (c *Connector) Collect(ctx context.Context, since time.Time) (Sweep, error) {
	var sweep Sweep

	// Archived threads are a separate pass because `archived` is a filter and
	// not an inclusion: one request answers with the live threads and the other
	// with the archived ones. A capture that ran only the default pass would
	// look complete and quietly leave every closed-and-filed conversation
	// behind — which for a corpus that stops being fetchable is the whole
	// point of running at all.
	seen := make(map[string]struct{})
	for _, archived := range []bool{false, true} {
		threads, err := c.client.getPaged(ctx, c.threadsURL(since, archived))
		if err != nil {
			return Sweep{}, err
		}

		for _, item := range threads {
			var thread threadRecord
			if err := json.Unmarshal(item, &thread); err != nil {
				return Sweep{}, fmt.Errorf("hubspot: decode thread: %w", err)
			}
			// A thread cappy cannot address is a thread it cannot read; and one
			// already read in the live pass is the same thread, whichever list
			// it also appears on.
			if thread.ID == "" {
				continue
			}
			if _, repeated := seen[thread.ID]; repeated {
				continue
			}
			seen[thread.ID] = struct{}{}
			sweep.Threads++

			if thread.LatestMessageTimestamp.After(sweep.Watermark) {
				sweep.Watermark = thread.LatestMessageTimestamp
			}

			found, err := c.messages(ctx, thread)
			if err != nil {
				return Sweep{}, err
			}
			sweep.Found = append(sweep.Found, found...)
		}
	}

	return sweep, nil
}

func (c *Connector) messages(ctx context.Context, thread threadRecord) ([]Discovered, error) {
	raw, err := c.client.getPaged(ctx, c.messagesURL(thread.ID))
	if err != nil {
		return nil, err
	}

	found := make([]Discovered, 0, len(raw))
	for _, item := range raw {
		var record messageRecord
		if err := json.Unmarshal(item, &record); err != nil {
			return nil, fmt.Errorf("hubspot: decode message in thread %s: %w", thread.ID, err)
		}
		// The skip rule. Everything that is not a message between people is
		// left where it is.
		if record.Type != messageType {
			continue
		}
		// A message with no id cannot be named twice, so nothing could
		// recognise a re-fetch of it. Storing it under a locator that does not
		// resolve is worse than not storing it.
		if record.ID == "" {
			continue
		}

		stable, err := unsignAttachments(item)
		if err != nil {
			return nil, fmt.Errorf("hubspot: message %s in thread %s: %w", record.ID, thread.ID, err)
		}

		found = append(found, Discovered{
			Kind:      KindMessage,
			ThreadID:  thread.ID,
			MessageID: record.ID,
			Locator:   messageLocator(thread.ID, record.ID),
			MediaType: mediaTypeMessage,
			// Retained as it arrived but for the attachment signatures, including
			// a truncationStatus that says HubSpot itself handed over less than
			// the whole text. Cappy records that claim rather than presenting a
			// shortened body as complete, and recovering an untruncated original
			// is a question for whoever reads the corpus, not for the run that
			// saves it.
			raw:         stable,
			Association: association(thread, record),
		})
	}
	return found, nil
}

// messageLocator is the source's own stable name for one message: the API path
// that returns it. Not a URL to re-fetch from — the host belongs to the client,
// and a locator that embedded one would stop resolving the day an account moved
// to a different HubSpot host.
func messageLocator(threadID, messageID string) string {
	return "conversations/threads/" + threadID + "/messages/" + messageID
}

// unsignAttachments returns the message's bytes with every attachment URL
// reduced to the resource it names, dropping the CloudFront signature HubSpot
// appends.
//
// This is the one edit made to a captured message, and it is made because the
// signature is not part of the message. HubSpot re-signs on every read — the
// same attachment answered with `Expires=1789488596` and again, seconds later,
// with `Expires=1789489553` and a fresh `Signature` — so bytes retained whole
// differ on every sweep, and the artifact store is right to call that a changed
// artifact. Left in, every message carrying a file failed the default policy
// forever and accumulated one content-addressed copy per run under `capture`.
//
// Nothing is lost by dropping it: the query is a credential with minutes of
// life, not content, and cappy fetches no attachment. What remains is the URL a
// reader would need to ask HubSpot for a link of their own.
//
// Only the attachments array is rewritten, and it is spliced back into the
// original bytes rather than the message being re-marshalled, so a message with
// no attachment — and every other field of one that has them — is stored
// exactly as it arrived.
func unsignAttachments(item []byte) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(item, &fields); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	before, ok := fields["attachments"]
	if !ok {
		return append([]byte(nil), item...), nil
	}

	var attachments []map[string]json.RawMessage
	if err := json.Unmarshal(before, &attachments); err != nil {
		return nil, fmt.Errorf("decode attachments: %w", err)
	}

	changed := false
	for _, attachment := range attachments {
		raw, ok := attachment["url"]
		if !ok {
			continue
		}
		var signed string
		if err := json.Unmarshal(raw, &signed); err != nil {
			// A url that is not a string is HubSpot saying something this does
			// not understand, and guessing at it is worse than storing it.
			continue
		}
		parsed, err := url.Parse(signed)
		if err != nil || parsed.RawQuery == "" {
			continue
		}
		parsed.RawQuery = ""
		parsed.Fragment = ""
		unsigned, err := json.Marshal(parsed.String())
		if err != nil {
			return nil, fmt.Errorf("encode attachment url: %w", err)
		}
		attachment["url"] = unsigned
		changed = true
	}
	if !changed {
		return append([]byte(nil), item...), nil
	}

	after, err := json.Marshal(attachments)
	if err != nil {
		return nil, fmt.Errorf("encode attachments: %w", err)
	}
	// before is a verbatim slice of item, so it is there to be found.
	return bytes.Replace(item, before, after, 1), nil
}

// association is what only the fetch could have known about this message.
func association(thread threadRecord, record messageRecord) domain.Association {
	assoc := domain.Association{
		// The thread, named as the series it is. Not PairKey and not
		// OccurrenceKey: those two are the only keys that ever merge two
		// captures automatically, and two messages in one thread
		// are two messages. SeriesKey names the thing that contains them, which
		// is exactly what a conversation thread is.
		SeriesKey: thread.ID,
		// The email subject where there is one. A chat message carries none,
		// and inventing a title from the first line of the body would be cappy
		// asserting something HubSpot did not.
		Title: record.Subject,
		// No SourceURL. The inbox deep link needs the portal id, which is not
		// in any payload read here, and a URL assembled from a guessed portal
		// is a link that resolves to somebody else's inbox or to nothing.
	}

	if !record.CreatedAt.IsZero() {
		// HubSpot states when the message was created, and that is the event
		// itself rather than a proxy for it — unlike a Teams transcript, which
		// is published minutes after the meeting it describes. So this earns
		// datetime precision, which is reserved for a source stating the
		// occurrence's own instant.
		assoc.OccurredAt = record.CreatedAt
		assoc.OccurredAtSource = domain.DateSourceProvided
		assoc.OccurredAtPrecision = domain.DatePrecisionDateTime
	}

	assoc.Participants = append(participants(record.Senders, "sender"),
		participants(record.Recipients, "recipient")...)
	return assoc
}

// participants reads each actor in one role, skipping an actor with neither
// name nor handle. The delivery identifier is the handle — an email address or
// a phone number — because a HubSpot actor id means nothing outside the portal
// that minted it, while an address is who a human would say this was.
func participants(actors []actorRecord, role string) []domain.Participant {
	var out []domain.Participant
	for _, actor := range actors {
		handle := actor.DeliveryIdentifier.Value
		if handle == "" && actor.Name == "" {
			continue
		}
		out = append(out, domain.Participant{DisplayName: actor.Name, Handle: handle, Role: role})
	}
	return out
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
		return nil, fmt.Errorf("hubspot: %s has no captured bytes", artifact.Locator)
	}
	return io.NopCloser(bytes.NewReader(artifact.raw)), nil
}

// CutoffFrom is where a sweep starts reading: the stored watermark exactly,
// with no leeway, or the beginning of the inbox when full is set.
//
// Zero leeway, where the Teams sweep re-reads its last two days, and the
// difference is not an oversight in either. Teams needs the overlap because a
// transcript appears some time after the meeting it belongs to, so a window
// starting where the last one stopped drops whatever landed in between. HubSpot
// states a thread's own latestMessageTimestamp at the moment the message
// arrives, and Collect aborts rather than skipping — so the watermark only ever
// advances over an inbox that was read completely, and there is no gap for an
// overlap to cover. An overlap here would only re-fetch bytes the artifact
// store already holds.
//
// full is the escape hatch, and it is the only way back past the watermark: an
// incremental sweep can never reach a thread older than the position it starts
// from, so the first run to write a watermark would otherwise put the whole
// backlog permanently out of reach.
func CutoffFrom(watermark time.Time, full bool) time.Time {
	if full {
		return time.Time{}
	}
	return watermark
}

// fullReadFrom is the lower bound a full read asks from: the smallest instant
// the portal will accept, which is not zero.
//
// Measured, because it is not documented: latestMessageTimestampAfter=
// 1970-01-01T00:00:00Z is 400 VALIDATION_ERROR "Invalid value", and so is the
// equivalent 0 in epoch milliseconds, while one second later is accepted. Zero
// is not a value there.
//
// Omitting the filter is not the alternative it appears to be. Dropping it means
// also dropping sort — HubSpot answers 400 "latestMessageTimestampAfter must be
// set when sorting by latestMessageTimestamp" — and the unsorted endpoint pages
// by an id cursor that stops advancing after two pages: 200 threads out of
// 2,788, silently. The sorted form's cursor is a timestamp-and-id keyset and
// walks the whole inbox. So the bound stays, one second above the value that is
// refused.
var fullReadFrom = time.Unix(1, 0).UTC()

func (c *Connector) threadsURL(since time.Time, archived bool) string {
	query := url.Values{}
	query.Set("limit", strconv.Itoa(pageSize))
	// sort and its companion travel together: HubSpot documents
	// latestMessageTimestampAfter as required when sorting by that field, and
	// refuses the sort without it. The sort's *direction* is undocumented, and
	// nothing here depends on it — every listed thread is read, and the
	// watermark is the newest timestamp seen rather than the last one — so an
	// inbox that pages newest-first is captured identically to one that does
	// not. What the sort does buy is a cursor that reaches the end of the inbox.
	query.Set("sort", "latestMessageTimestamp")
	if since.IsZero() {
		since = fullReadFrom
	}
	// Formatted the way HubSpot writes one back.
	query.Set("latestMessageTimestampAfter", since.UTC().Format(time.RFC3339))
	if archived {
		query.Set("archived", "true")
	}
	return c.client.BaseURL() + conversationsPath + "/threads?" + query.Encode()
}

func (c *Connector) messagesURL(threadID string) string {
	return c.client.BaseURL() + conversationsPath + "/threads/" +
		url.PathEscape(threadID) + "/messages"
}

// The HubSpot payloads cappy reads, named for what they are rather than
// mirrored wholesale: every field here is one this package uses. What is *not*
// read is still captured — the custodied artifact is the whole message object,
// so a field nobody has needed yet is preserved in the bytes rather than lost
// to this struct's shape.
type threadRecord struct {
	ID                     string    `json:"id"`
	LatestMessageTimestamp time.Time `json:"latestMessageTimestamp"`
}

type messageRecord struct {
	ID         string        `json:"id"`
	Type       string        `json:"type"`
	CreatedAt  time.Time     `json:"createdAt"`
	Subject    string        `json:"subject"`
	Senders    []actorRecord `json:"senders"`
	Recipients []actorRecord `json:"recipients"`
}

type actorRecord struct {
	Name               string `json:"name"`
	DeliveryIdentifier struct {
		Value string `json:"value"`
	} `json:"deliveryIdentifier"`
}
