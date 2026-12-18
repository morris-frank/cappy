package slack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// KindHuddleNotes is the artifact a finished huddle leaves behind: the
// AI-generated notes canvas Slack posts into the huddle thread.
//
// It is a second kind rather than a second source. The bytes come from the same
// workspace, the same enumerated channels and the same bot token as a message —
// what differs is that Slack states them as a file rather than inline, so taking
// custody of one costs two more round trips.
const KindHuddleNotes = "huddle_notes"

// mediaTypeHuddleNotes is what Slack actually answers a canvas download with:
// `text/html; charset=utf-8`, a `<div class="quip-canvas-content">` wrapping the
// notes. Recorded as the media type of the bytes rather than a tidier one cappy
// would prefer — the custodied artifact is what the source sent.
const mediaTypeHuddleNotes = "text/html"

// huddleThreadSubtype is the message Slack posts in a channel when a huddle
// starts, and the only place a huddle's own metadata is stated.
//
// It is deliberately **not** in capturedSubtypes: the notice itself is channel
// furniture, carrying no prose anybody wrote. What makes it worth reading is its
// `room` object, which is the only record of who was in the huddle and which
// file holds the notes.
const huddleThreadSubtype = "huddle_thread"

// filesInfoPath is the third Web API method this adapter calls, and the one that
// turns a file id into bytes anybody can fetch.
const filesInfoPath = "/api/files.info"

// maxNotesBytes caps one notes canvas. Slack's own notes run to a few kilobytes
// — the largest in the workspace this was measured against is 15 KiB — so this
// is three orders of magnitude of headroom and exists only so a file that is not
// what it claims cannot be read into memory without bound.
const maxNotesBytes = 8 << 20

// HuddleSweep is what one pass over the channel list found in the way of
// huddles.
type HuddleSweep struct {
	Found []Discovered
	// Channels is how many channels this sweep read, including the ones that
	// held no huddle at all.
	Channels int
	// Huddles is how many finished huddles those channels held, whether or not
	// each left notes behind. Reported beside Found because the two answer
	// different questions: a huddle nobody turned notes on for and a huddle
	// cappy failed to read are different facts, and only the first is ordinary.
	Huddles int
	// WithoutNotes is how many of those huddles stated no notes canvas. It is
	// the ordinary case for any huddle held before the feature existed, or one
	// where nobody started notes, and it is counted rather than warned about.
	WithoutNotes int
	// Watermark is the newest message timestamp this sweep saw, on the same
	// terms as a message sweep's: every row read moves it, including the ones
	// that were not huddles at all.
	Watermark time.Time
	// Unreachable is the message sweep's: joined channels Slack refused to
	// the bot as gone or not joined, passed over rather than failing the pass.
	Unreachable []string
}

// CollectHuddleNotes discovers the AI notes canvas of every huddle newer than
// since, in every joined channel.
//
// **What a non-Enterprise bot token can and cannot reach, measured rather than
// assumed.** Probed on 2026-09-18 against a workspace with
// `is_enterprise_install: false`, `files:read` and no `canvases:read`:
//
//   - `huddles.list`, `huddles.notes`, `huddles.transcript`, `huddles.summary`,
//     `calls.list`, `canvases.read`, `canvases.access.get` — `unknown_method`.
//     There is no huddle namespace in the Web API.
//   - `huddles.history`, `huddles.get`, `admin.conversations.search`,
//     `discovery.conversations.recent`, `discovery.conversations.history` —
//     `not_allowed_token_type`. These exist and refuse a bot token; the
//     discovery pair additionally needs Enterprise Grid, which is the path this
//     capability would otherwise have had to wait for.
//   - `search.messages` — `not_allowed_token_type` even holding
//     `search:read.public`.
//   - `conversations.history` — **works**, and a finished huddle appears as a
//     `huddle_thread` message whose `room.transcript_file_id` names a `quip`
//     file. The field is misnamed: it is the notes *canvas*, not the transcript.
//   - `files.info` on that id — **works** on a bot token, and answers with
//     `is_huddle_canvas`, `is_modified_by_ai`, the huddle's start and end, a
//     separate `huddle_transcript_file_id`, and a `url_private`.
//   - downloading that `url_private` — **works**, HTTP 200, the notes as canvas
//     HTML. This is the capability.
//   - downloading the `huddle_transcript_file_id`'s own `url_private` — **HTTP
//     302 to a browser login**, on all four huddles that had one. The raw
//     transcript is not reachable by a bot token, and this sweep does not ask
//     for it. What would bring it back is a user token or Enterprise Grid
//     discovery, both of which are access decisions rather than code.
//
// The reach is the channel list and the bot's membership, exactly as the message
// sweep's is — not "the authorising user's own huddles". A huddle in a channel
// the bot is not in is not visible at all, which is the enumerated list doing
// its job rather than a limitation of the endpoint.
//
// It fails fast for the same reason Collect does: one shared watermark moves
// past everything this pass read, so a huddle quietly skipped is a hole nothing
// looks behind again.
func (c *Connector) CollectHuddleNotes(ctx context.Context, since time.Time) (HuddleSweep, error) {
	if len(c.channels) == 0 {
		return HuddleSweep{}, ErrNoChannels
	}

	var sweep HuddleSweep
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
		if err := c.huddlesIn(ctx, channel, since, &sweep); err != nil {
			if code, ok := Code(err); ok && unreachable(code) {
				sweep.Unreachable = append(sweep.Unreachable, channel)
				continue
			}
			return HuddleSweep{}, err
		}
		sweep.Channels++
	}

	if sweep.Channels == 0 {
		return HuddleSweep{}, ErrNoChannels
	}
	return sweep, nil
}

// huddlesIn reads one channel's window and takes the notes of every finished
// huddle in it.
func (c *Connector) huddlesIn(ctx context.Context, channelID string, since time.Time, sweep *HuddleSweep) error {
	raw, err := c.client.getPaged(ctx, c.historyURL(channelID, since))
	if err != nil {
		return fmt.Errorf("slack: read channel %s: %w", channelID, err)
	}

	for _, item := range raw {
		var record huddleRecord
		if err := json.Unmarshal(item, &record); err != nil {
			continue
		}
		if record.TS == "" {
			continue
		}
		// Before the huddle decision, deliberately, and on every row: a channel
		// that holds no huddles at all must still advance, or it is re-read from
		// the same position forever.
		if at, ok := parseTS(record.TS); ok && at.After(sweep.Watermark) {
			sweep.Watermark = at
		}
		if record.Subtype != huddleThreadSubtype {
			continue
		}
		sweep.Huddles++

		// A huddle still in progress has no notes yet, and one that ended
		// without anybody starting notes never will. Both state no file, and
		// both are ordinary.
		fileID := record.Room.TranscriptFileID
		if fileID == "" {
			sweep.WithoutNotes++
			continue
		}

		found, err := c.notes(ctx, channelID, record, fileID)
		if err != nil {
			return err
		}
		sweep.Found = append(sweep.Found, found)
	}
	return nil
}

// notes turns one huddle's file id into an artifact with its bytes in hand.
//
// The bytes are fetched here, during discovery, rather than in Fetch. That keeps
// the connector's promise that Fetch reads no network — the custody loop holds
// one rule for every source and must not learn that one kind of artifact is
// lazier than the others — and it means a notes canvas cappy cannot read stops
// the sweep at the point it was discovered rather than later.
func (c *Connector) notes(ctx context.Context, channelID string, record huddleRecord, fileID string) (Discovered, error) {
	info, err := c.client.fileInfo(ctx, fileID)
	if err != nil {
		return Discovered{}, fmt.Errorf("slack: read huddle notes %s in channel %s: %w", fileID, channelID, err)
	}
	if info.URLPrivate == "" {
		return Discovered{}, fmt.Errorf("slack: huddle notes %s in channel %s state no download", fileID, channelID)
	}

	body, err := c.client.download(ctx, info.URLPrivate)
	if err != nil {
		return Discovered{}, fmt.Errorf("slack: read huddle notes %s in channel %s: %w", fileID, channelID, err)
	}

	return Discovered{
		Kind:        KindHuddleNotes,
		ChannelID:   channelID,
		TS:          record.TS,
		Locator:     huddleNotesLocator(channelID, record.TS),
		MediaType:   mediaTypeHuddleNotes,
		raw:         body,
		Association: huddleAssociation(channelID, record, info),
	}, nil
}

// huddleNotesLocator is the source's own stable name for one huddle's notes: the
// channel and the huddle thread's ts.
//
// The thread ts and not the file id, although both are stable. The ts is what
// identifies the huddle in the channel it happened in, and Slack replaces the
// notes *file* when it regenerates notes — so a locator keyed by file id would
// store the second version as a new artifact beside the first rather than as
// what it is, a revision of the same huddle's notes for the store's Put to
// decide about.
func huddleNotesLocator(channelID, ts string) string {
	return "slack/channels/" + channelID + "/huddles/" + ts + "/notes"
}

// huddleAssociation is what only the fetch could have known about these notes.
func huddleAssociation(channelID string, record huddleRecord, info fileRecord) domain.Association {
	assoc := domain.Association{
		// The channel, for the reason a message's SeriesKey is the channel: it
		// is the series these bytes belong to, and it is not in the bytes —
		// neither conversations.history nor files.info echoes it.
		SeriesKey: channelID,
		// The title Slack itself gave the canvas, which unlike a message's
		// synthesised subject is a real one the source stated.
		Title: info.Title,
	}

	// The huddle's own start, which is what these notes are notes *of*. Slack
	// states it twice — `room.date_start` on the message and `huddle_date_start`
	// on the file — and they agree; the file's is preferred because it is stated
	// by the thing being captured. Falling back to the thread ts keeps a huddle
	// whose file omits it associated with the moment it appeared in the channel.
	switch {
	case info.HuddleDateStart > 0:
		assoc.OccurredAt = time.Unix(info.HuddleDateStart, 0).UTC()
		assoc.OccurredAtSource = domain.DateSourceProvided
		assoc.OccurredAtPrecision = domain.DatePrecisionDateTime
	case record.Room.DateStart > 0:
		assoc.OccurredAt = time.Unix(record.Room.DateStart, 0).UTC()
		assoc.OccurredAtSource = domain.DateSourceProvided
		assoc.OccurredAtPrecision = domain.DatePrecisionDateTime
	default:
		if at, ok := parseTS(record.TS); ok {
			assoc.OccurredAt = at
			assoc.OccurredAtSource = domain.DateSourceProvided
			assoc.OccurredAtPrecision = domain.DatePrecisionDateTime
		}
	}

	// Everyone Slack says was in the huddle, as attendees. This is the one
	// association a huddle has that a message does not: a channel message has an
	// author and no roster, and a huddle has a roster and no author. Recorded as
	// ids, for the reason the message author is — a Slack user id is stable and
	// a display name is not.
	//
	// participant_history and not participants: the second is who was in the
	// room at the instant the payload was serialised, which for an ended huddle
	// is nobody.
	for _, user := range record.Room.ParticipantHistory {
		if user == "" {
			continue
		}
		assoc.Participants = append(assoc.Participants, domain.Participant{
			Handle: user,
			Role:   "attendee",
		})
	}
	return assoc
}

// huddleRecord is the part of a `huddle_thread` message cappy reads. As with
// messageRecord, what is not read here is not lost — but unlike a message, these
// bytes are *not* the artifact: what gets stored is the notes canvas, and this
// object is only how cappy finds it.
type huddleRecord struct {
	TS      string `json:"ts"`
	Subtype string `json:"subtype"`
	Room    struct {
		ID string `json:"id"`
		// TranscriptFileID names the notes **canvas**, not the transcript. The
		// name is Slack's and is wrong: the id it carries resolves to a file of
		// type `quip` whose `is_huddle_canvas` is true, and the actual
		// transcript is a *different* id stated on that file. Kept as Slack
		// spells it so a reader matching this struct against a real payload does
		// not have to guess which field was renamed.
		TranscriptFileID   string   `json:"transcript_file_id"`
		DateStart          int64    `json:"date_start"`
		ParticipantHistory []string `json:"participant_history"`
	} `json:"room"`
}

// fileRecord is the part of a `files.info` answer cappy reads.
type fileRecord struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// URLPrivate is where the bytes are, and it is on files.slack.com rather
	// than slack.com — a different host, still authenticated by the same bearer
	// token.
	URLPrivate      string `json:"url_private"`
	HuddleDateStart int64  `json:"huddle_date_start"`
	// HuddleTranscriptFileID names the raw transcript, which a bot token cannot
	// download — see CollectHuddleNotes. Read so that the one field proving this
	// is a huddle canvas is visible in the struct, and deliberately never
	// fetched.
	HuddleTranscriptFileID string `json:"huddle_transcript_file_id"`
	IsHuddleCanvas         bool   `json:"is_huddle_canvas"`
}

// fileInfo resolves one file id to the metadata that says where its bytes are.
func (c *Client) fileInfo(ctx context.Context, fileID string) (fileRecord, error) {
	query := url.Values{}
	query.Set("file", fileID)

	var answer struct {
		File fileRecord `json:"file"`
	}
	if err := c.getObject(ctx, c.baseURL+filesInfoPath+"?"+query.Encode(), &answer); err != nil {
		return fileRecord{}, err
	}
	return answer.File, nil
}

// download reads a file's bytes from Slack's file host.
//
// **A redirect is a refusal, and this is the decision in this file.** Slack does
// not answer an unauthorised file download with an error envelope or even a 4xx:
// it answers **302 to a browser login page**, which a client following redirects
// reads as HTTP 200 with an HTML sign-in form in the body. That is the one
// failure that would put plausible bytes under a real locator and record the
// hash of a login page as a huddle's notes — permanently, because the store
// takes the first bytes it is given as the artifact's identity. So redirects are
// refused rather than followed, and a 302 is reported as what it is.
//
// It is not hypothetical: it is exactly what the raw huddle transcript answers
// with, on every huddle measured.
func (c *Client) download(ctx context.Context, rawURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, c.jsonTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("slack: build request for %s: %w", httpx.RedactURL(rawURL), err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)

	// A copy, so refusing redirects is a property of this one call rather than a
	// change to the shared client every other request here is made with.
	noRedirect := *c.httpClient
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	resp, err := noRedirect.Do(req)
	if err != nil {
		return nil, fmt.Errorf("slack: get %s: %w", httpx.RedactURL(rawURL), httpx.RedactErr(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBody))
		apiErr := &Error{StatusCode: resp.StatusCode, URL: httpx.RedactURL(rawURL)}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			// Named, because the status alone reads as "follow me" and the
			// thing being followed is a login form. This is what an
			// unauthorised file download looks like from Slack.
			apiErr.Code = "not_authed_for_file"
		}
		return nil, apiErr
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxNotesBytes+1))
	if err != nil {
		return nil, fmt.Errorf("slack: read %s: %w", httpx.RedactURL(rawURL), httpx.RedactErr(err))
	}
	if len(body) > maxNotesBytes {
		// Refused rather than truncated. Truncated bytes would be stored as the
		// artifact and hashed as its identity, which is a corruption nothing
		// downstream could detect.
		return nil, fmt.Errorf("slack: %s is larger than %d bytes", httpx.RedactURL(rawURL), maxNotesBytes)
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("slack: %s answered with no bytes", httpx.RedactURL(rawURL))
	}
	return body, nil
}
