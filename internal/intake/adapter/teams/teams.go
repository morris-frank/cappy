// Package teams discovers the signed-in operator's meeting transcripts and
// recordings and fetches their bytes.
//
// It is an intake adapter rather than a meeting one: what it produces is
// captured artifacts with the association Teams asserts about them, and
// assembling those into meetings is a separate step with its own rules.
//
// Delegated discovery reads the operator's calendar by join link. WithAppOnly
// restores archive/tenant-sweep's per-organizer collections and ad hoc calls,
// without its notification or recording-policy machinery: GETs only, so it
// changes nothing in the tenant. It is the manual backfill (`mise run
// backfill`), never a scheduled row.
package teams

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/progress"
)

// Artifact kinds. The transcript is canonical meeting material; the recording
// is retained but is not transcribed when a transcript exists, because Teams
// has already done that work and paying a second provider to redo it would
// produce a second, differently-wrong transcript of the same meeting.
const (
	KindTranscript = "transcript"
	KindRecording  = "recording"

	mediaTypeTranscript = "text/vtt"
	mediaTypeRecording  = "video/mp4"
)

// The collection windows. A first run reaches back far enough
// to be useful without pulling a tenant's whole history; a later run starts
// from the stored watermark less the overlap, because Graph makes a transcript
// available some time after the meeting it belongs to, and a window that starts
// exactly where the last one stopped drops whatever landed in between.
//
// The recording window is shorter than the transcript one because a recording
// is hundreds of megabytes and a transcript is kilobytes. Seven days rather
// than thirty is the compromise: it covers a week of drive recordings on a
// first run without pulling a month of video, and it is a bounded first bite
// ahead of the full backfill.
const (
	InitialTranscriptWindow = 30 * 24 * time.Hour
	InitialRecordingWindow  = 7 * 24 * time.Hour
	WatermarkOverlap        = 48 * time.Hour
)

// Status is one organizer's outcome. Its values are the same three
// progress.Status carries, because report converts one to the other by value —
// what each means *here* is Teams-specific and stays here, while the shared port
// only needs the three-way distinction. Kept in step by
// TestStatusMatchesTheProgressVocabulary, not by hope.
type Status string

const (
	// StatusOK means cappy read this organizer's collections.
	StatusOK Status = "ok"
	// StatusSkipped means a delegated calendar collection, or the app-only ad
	// hoc call listing, answered 404, so the account has no such content.
	StatusSkipped Status = "skipped"
	// StatusFailed means cappy could not read this organizer: 403, 429, 5xx, or
	// a timeout. The artifacts it holds are unknown, not absent.
	StatusFailed Status = "failed"
)

// Organizer is an enabled, non-guest account whose meetings cappy reads.
type Organizer struct {
	ID   string
	UPN  string
	Name string
}

// Discovered is one artifact Teams holds, before its bytes are fetched.
type Discovered struct {
	Kind      string
	Organizer Organizer
	// Locator is the Graph artifact id: stable across runs, which is what lets
	// the artifact store recognise a re-fetch of something it already holds.
	Locator    string
	ContentURL string
	MediaType  string
	// Association is what Teams asserts about this artifact, recorded at fetch
	// time so a later reinterpretation cannot silently rewrite it.
	Association domain.Association
}

// AccountResult is one organizer's outcome and whatever cappy found for them.
type AccountResult struct {
	Organizer  Organizer
	Status     Status
	Reason     string
	Discovered []Discovered
}

// report is one account's outcome in the shared progress vocabulary. The port
// carries the count rather than Discovered itself: a progress line has never
// needed more, and handing over this package's own type is what used to force
// the composition root to bridge two identical ports by hand.
func report(result AccountResult) progress.Account {
	return progress.Account{
		UPN:    result.Organizer.UPN,
		Status: progress.Status(result.Status),
		Reason: result.Reason,
		Found:  len(result.Discovered),
	}
}

// Connector reads the signed-in operator's meetings.
type Connector struct {
	graph *msgraph.Client
	now   func() time.Time
	// reporter says how far the sweep has got. The port is platform's rather
	// than this package's because the OneDrive sweep reports the same facts, and
	// two ports that differ only in whose types they name cannot be served by
	// one reporter without a wrapper in between.
	reporter progress.Sweep
	// admit, when set, says which of the calendar's meetings may be read at
	// all; nil reads every one.
	admit   func(joinURL string) bool
	appOnly bool
}

// Option configures a Connector.
type Option func(*Connector)

// WithProgress reports the sweep as it happens. Human-facing rendering is the
// composition root's job; this only says what happened, never how it looks.
func WithProgress(reporter progress.Sweep) Option {
	return func(c *Connector) {
		if reporter != nil {
			c.reporter = reporter
		}
	}
}

// WithMeetings reads only the meetings admit names by join link. A meeting it
// refuses is never resolved, so nothing of it is listed or fetched: the gate
// is the caller's, and this only keeps to it.
func WithMeetings(admit func(joinURL string) bool) Option {
	return func(c *Connector) { c.admit = admit }
}

// WithAppOnly reads every enabled non-guest organizer using app credentials.
func WithAppOnly() Option {
	return func(c *Connector) { c.appOnly = true }
}

func New(graph *msgraph.Client, opts ...Option) *Connector {
	connector := &Connector{graph: graph, now: time.Now, reporter: progress.Nop{}}
	for _, opt := range opts {
		opt(connector)
	}
	return connector
}

// Collect discovers every artifact created after the given cutoffs on the
// signed-in operator's meetings.
//
// It returns an error only when the account itself could not be read — a
// failure to read /me leaves cappy with no idea who signed in. Anything
// narrower is a per-organizer outcome, so a run keeps what it managed to find.
func (c *Connector) Collect(ctx context.Context, since Cutoffs) ([]AccountResult, error) {
	if c.appOnly {
		return c.collectTenant(ctx, since)
	}
	organizer, err := c.operator(ctx)
	if err != nil {
		return nil, err
	}

	c.reporter.Accounts(1)
	result := c.collectOne(ctx, organizer, since)
	c.reporter.AccountRead(report(result))

	// A cancelled run has no result worth reporting, and returning a
	// half-swept account as a complete one is how a watermark advances past
	// meetings cappy never looked for.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []AccountResult{result}, nil
}

// collectTenant preserves the archive's bounded concurrency and stable order.
func (c *Connector) collectTenant(ctx context.Context, since Cutoffs) ([]AccountResult, error) {
	raw, err := c.graph.GetPaged(ctx, c.graph.BaseURL()+
		"/users?$select=id,userPrincipalName,displayName,accountEnabled,userType&$top=999")
	if err != nil {
		return nil, err
	}
	var organizers []Organizer
	for _, item := range raw {
		var user graphUser
		if err := json.Unmarshal(item, &user); err != nil {
			return nil, fmt.Errorf("teams: decode user: %w", err)
		}
		if user.AccountEnabled && !strings.EqualFold(user.UserType, "Guest") && user.ID != "" {
			organizers = append(organizers, Organizer{ID: user.ID, UPN: user.UPN, Name: user.DisplayName})
		}
	}
	sort.Slice(organizers, func(i, j int) bool { return organizers[i].UPN < organizers[j].UPN })
	c.reporter.Accounts(len(organizers))
	results := make([]AccountResult, len(organizers))
	var wait sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i, organizer := range organizers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			results[i] = c.collectAppOnly(ctx, organizer, since)
			c.reporter.AccountRead(report(results[i]))
		}()
	}
	wait.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// collectAppOnly reads one organizer's meetings and ad hoc calls. What the
// onlineMeetings listings found is kept even when the ad hoc calls skip or fail.
func (c *Connector) collectAppOnly(ctx context.Context, organizer Organizer, since Cutoffs) AccountResult {
	result := AccountResult{Organizer: organizer, Status: StatusOK}
	base := c.graph.BaseURL() + "/users/" + url.PathEscape(organizer.ID)
	found, err := c.meetingArtifacts(ctx, organizer, base, since)
	if err == nil {
		err = c.resolveMeetings(ctx, organizer, base, found)
	}
	if err != nil {
		result.Status, result.Reason = StatusFailed, err.Error()
		return result
	}
	result.Discovered = found
	calls, skip, err := c.adHocCalls(ctx, organizer, base, since)
	if skip {
		result.Status, result.Reason = StatusSkipped, "no ad hoc call transcripts for this organizer"
		return result
	}
	if err != nil {
		result.Status, result.Reason = StatusFailed, err.Error()
		return result
	}
	result.Discovered = append(found, calls...)
	return result
}

// meetingArtifacts lists the organizer's meeting transcripts, then recordings.
func (c *Connector) meetingArtifacts(ctx context.Context, organizer Organizer, base string, since Cutoffs) ([]Discovered, error) {
	transcripts, err := c.discover(ctx, organizer, KindTranscript,
		base+"/onlineMeetings/"+collection("getAllTranscripts", "meetingOrganizerUserId", organizer.ID, since.Transcripts), since.Transcripts)
	if err != nil {
		return nil, err
	}
	recordings, err := c.discover(ctx, organizer, KindRecording,
		base+"/onlineMeetings/"+collection("getAllRecordings", "meetingOrganizerUserId", organizer.ID, since.Recordings), since.Recordings)
	if err != nil {
		return nil, err
	}
	return append(transcripts, recordings...), nil
}

// resolveMeetings applies each meeting's details to its artifacts, reading
// and checking them once per series key. Do not capture immutable sidecars
// until the meeting's readers are known.
func (c *Connector) resolveMeetings(ctx context.Context, organizer Organizer, base string, found []Discovered) error {
	details := map[string]graphMeeting{}
	for i := range found {
		key := found[i].Association.SeriesKey
		if key == "" {
			return errors.New("teams: meeting artifact has no meeting ID")
		}
		detail, ok := details[key]
		if !ok {
			if err := c.graph.GetJSON(ctx, base+"/onlineMeetings/"+url.PathEscape(key), &detail); err != nil {
				return err
			}
			if err := checkMeeting(organizer, detail); err != nil {
				return err
			}
			details[key] = detail
		}
		apply(&found[i].Association, detail)
	}
	return nil
}

// checkMeeting requires the organizer's address to match and every attendee
// to have one, since addresses are what make a person a reader.
func checkMeeting(organizer Organizer, detail graphMeeting) error {
	organizerAddress := strings.TrimSpace(organizer.UPN)
	if organizerAddress == "" || !strings.EqualFold(organizerAddress, strings.TrimSpace(detail.Participants.Organizer.UPN)) {
		return errors.New("teams: meeting organizer address is missing or inconsistent")
	}
	for _, attendee := range detail.Participants.Attendees {
		if strings.TrimSpace(attendee.UPN) == "" {
			return errors.New("teams: meeting attendee has no address")
		}
	}
	return nil
}

// adHocCalls lists the organizer's ad hoc call transcripts and resolves each
// call's readers; skip reports the listing's 404.
func (c *Connector) adHocCalls(ctx context.Context, organizer Organizer, base string, since Cutoffs) (calls []Discovered, skip bool, err error) {
	calls, err = c.discover(ctx, organizer, KindTranscript,
		base+"/adhocCalls/"+collection("getAllTranscripts", "userId", organizer.ID, since.Transcripts), since.Transcripts)
	// Operator decision 2026-11-16: Graph answers this listing 404 for most
	// accounts in the tenant; only here is that a skip, never on the
	// onlineMeetings listings, and what those found is kept.
	if status, ok := msgraph.Status(err); ok && status == 404 {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	for i := range calls {
		if err := c.attend(ctx, &calls[i]); err != nil {
			return nil, false, err
		}
	}
	return calls, false, nil
}

// collection uses the function's startDateTime parameter, not a $filter that
// Graph accepts but ignores. discover also enforces the window on the response.
func collection(operation, parameter, organizer string, since time.Time) string {
	parameters := parameter + "='" + url.PathEscape(organizer) + "'"
	if !since.IsZero() {
		parameters += ",startDateTime=" + since.UTC().Format(time.RFC3339)
	}
	return operation + "(" + parameters + ")"
}

// ErrCallRecordPending means Graph has not published an ad hoc call's readers.
var ErrCallRecordPending = errors.New("teams: the call record is not published yet")

// attend fails while the call record is pending so its readers can be retried.
func (c *Connector) attend(ctx context.Context, found *Discovered) error {
	if strings.TrimSpace(found.Organizer.UPN) == "" || strings.TrimSpace(found.Association.OccurrenceKey) == "" {
		return errors.New("teams: call has no organizer address or call ID")
	}
	found.Association.Participants = []domain.Participant{{
		DisplayName: found.Organizer.Name, Handle: found.Organizer.UPN, Role: "organizer",
	}}
	raw, err := c.graph.GetPaged(ctx, c.graph.BaseURL()+"/communications/callRecords/"+
		url.PathEscape(found.Association.OccurrenceKey)+"/participants_v2")
	if status, ok := msgraph.Status(err); ok && status == 404 {
		return ErrCallRecordPending
	}
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return errors.New("teams: call record has no participants")
	}
	named := map[string]bool{found.Organizer.ID: true}
	for _, item := range raw {
		var record graphParticipant
		if err := json.Unmarshal(item, &record); err != nil {
			return fmt.Errorf("teams: decode call participant: %w", err)
		}
		id := record.Identity.User.ID
		if id == "" {
			return errors.New("teams: call participant has no user ID")
		}
		if named[id] {
			continue
		}
		named[id] = true
		var user graphUser
		err := c.graph.GetJSON(ctx, c.graph.BaseURL()+"/users/"+url.PathEscape(id)+
			"?$select=id,userPrincipalName,displayName", &user)
		// Not in this tenant (deleted, or another tenant's): kept by name
		// only, so no address makes them a reader (operator decision 2026-11-16).
		if status, ok := msgraph.Status(err); ok && status == 404 {
			found.Association.Participants = append(found.Association.Participants,
				domain.Participant{DisplayName: record.Identity.User.DisplayName, Role: "attendee"})
			continue
		}
		if err != nil {
			return err
		}
		if strings.TrimSpace(user.UPN) == "" {
			return errors.New("teams: call participant has no address")
		}
		found.Association.Participants = append(found.Association.Participants,
			domain.Participant{DisplayName: user.DisplayName, Handle: user.UPN, Role: "attendee"})
	}
	return nil
}

func (c *Connector) collectOne(ctx context.Context, organizer Organizer, since Cutoffs) AccountResult {
	result := AccountResult{Organizer: organizer, Status: StatusOK}

	meetings, err := c.calendar(ctx, since.CalendarFrom(), c.now())
	if err != nil {
		return classify(result, err)
	}

	refused := 0
	for _, entry := range meetings {
		if c.admit != nil && !c.admit(entry.joinURL) {
			continue
		}
		artifacts, err := c.artifacts(ctx, organizer, entry.joinURL, since)
		result.Discovered = append(result.Discovered, artifacts...)
		status, _ := msgraph.Status(err)
		switch {
		case err == nil:
		case status == 404:
			// Graph no longer holds the meeting: expired, or never online.
		case status == 403 && !entry.organizer:
			// Whether an attendee may read a meeting's artifacts is the
			// organizer's and the tenant's to say, and Microsoft documents
			// only the organizer's read. Counted, not failed: no later run
			// will be let in either.
			refused++
		default:
			// Unknown, not empty: the watermark stays, and what was read is
			// held rather than dropped: classify keeps Discovered.
			return classify(result, err)
		}
	}
	if refused > 0 {
		result.Reason = fmt.Sprintf("%d attended meetings refused their artifacts", refused)
	}
	return result
}

// calendarEntry is one online meeting on the operator's calendar, by its join
// link. A recurring meeting's occurrences share one link and one onlineMeeting,
// so they are one entry.
type calendarEntry struct {
	joinURL   string
	organizer bool
}

// calendar lists the online meetings on the operator's calendar between from
// and to, in calendar order.
func (c *Connector) calendar(ctx context.Context, from, to time.Time) ([]calendarEntry, error) {
	// Graph answers onlineMeeting as null unless isOnlineMeeting is selected too.
	raw, err := c.graph.GetPaged(ctx, c.graph.BaseURL()+"/me/calendarView?"+url.Values{
		"startDateTime": {from.UTC().Format(time.RFC3339)},
		"endDateTime":   {to.UTC().Format(time.RFC3339)},
	}.Encode()+"&$select=isOrganizer,isOnlineMeeting,onlineMeeting&$top=100")
	if err != nil {
		return nil, err
	}

	var entries []calendarEntry
	seen := map[string]int{}
	for _, item := range raw {
		var event graphEvent
		if err := json.Unmarshal(item, &event); err != nil {
			return nil, fmt.Errorf("teams: decode calendar event: %w", err)
		}
		join := event.OnlineMeeting.JoinURL
		if join == "" {
			continue
		}
		if i, ok := seen[join]; ok {
			entries[i].organizer = entries[i].organizer || event.IsOrganizer
			continue
		}
		seen[join] = len(entries)
		entries = append(entries, calendarEntry{joinURL: join, organizer: event.IsOrganizer})
	}
	return entries, nil
}

// onlineMeeting finds the meeting a join link names, as the operator sees it;
// a zero meeting where Graph knows none.
func (c *Connector) onlineMeeting(ctx context.Context, joinURL string) (graphMeeting, error) {
	filter := "JoinWebUrl eq '" + strings.ReplaceAll(joinURL, "'", "''") + "'"
	raw, err := c.graph.GetPaged(ctx, c.graph.BaseURL()+"/me/onlineMeetings?$filter="+
		strings.ReplaceAll(url.QueryEscape(filter), "+", "%20"))
	if err != nil || len(raw) == 0 {
		return graphMeeting{}, err
	}
	var meeting graphMeeting
	if err := json.Unmarshal(raw[0], &meeting); err != nil {
		return graphMeeting{}, fmt.Errorf("teams: decode online meeting: %w", err)
	}
	return meeting, nil
}

// artifacts lists the transcripts and recordings created after the cutoffs on
// the meeting a join link names, each carrying what the meeting says about it;
// none where Graph knows no meeting by that link.
func (c *Connector) artifacts(ctx context.Context, organizer Organizer, joinURL string, since Cutoffs) ([]Discovered, error) {
	meeting, err := c.onlineMeeting(ctx, joinURL)
	if err != nil || meeting.ID == "" {
		return nil, err
	}
	base := c.graph.BaseURL() + "/me/onlineMeetings/" + url.PathEscape(meeting.ID)
	transcripts, err := c.discover(ctx, organizer, KindTranscript, base+"/transcripts", since.Transcripts)
	if err != nil {
		return nil, err
	}
	recordings, err := c.discover(ctx, organizer, KindRecording, base+"/recordings", since.Recordings)
	if err != nil {
		return transcripts, err
	}
	found := append(transcripts, recordings...)
	for i := range found {
		apply(&found[i].Association, meeting)
	}
	return found, nil
}

// classify turns a Graph error into an organizer outcome. Only 404 is a skip:
// every other status leaves what the organizer holds unknown, and reporting
// unknown as empty is how a throttled account silently loses a week of
// meetings.
func classify(result AccountResult, err error) AccountResult {
	if status, ok := msgraph.Status(err); ok && status == 404 {
		result.Status = StatusSkipped
		result.Reason = "no meeting content for this organizer"
		return result
	}
	result.Status = StatusFailed
	// msgraph strips the query string and truncates Graph's message, so this
	// carries no token and no response body. It does carry the request path,
	// which names the user and the meeting — tenant-internal, and the only thing
	// that makes a failure diagnosable.
	result.Reason = err.Error()
	return result
}

// Cutoffs is the createdDateTime each collection is read from. The two differ
// because recordings are large and their initial window is deliberately small.
type Cutoffs struct {
	Transcripts time.Time
	Recordings  time.Time
}

// CalendarFrom is where the calendar is read from: the earlier cutoff, less
// artifactDelay, since a transcript is published after its meeting and a
// meeting that started up to that long before the cutoff can still hold a
// new one.
func (c Cutoffs) CalendarFrom() time.Time {
	from := c.Transcripts
	if c.Recordings.Before(from) {
		from = c.Recordings
	}
	return from.Add(-artifactDelay)
}

// CutoffsFrom computes the window for a run. A zero watermark is a first run
// and gets the initial windows; anything else is re-read from the watermark
// less the overlap. force ignores the watermark, which is what makes
// `cappy-corpus meetings --force` a full re-read rather than a no-op.
func CutoffsFrom(now, watermark time.Time, force bool) Cutoffs {
	if force || watermark.IsZero() {
		return Cutoffs{
			Transcripts: now.Add(-InitialTranscriptWindow),
			Recordings:  now.Add(-InitialRecordingWindow),
		}
	}
	from := watermark.Add(-WatermarkOverlap)
	return Cutoffs{Transcripts: from, Recordings: from}
}

// operator is the one account cappy reads meetings for: the one who signed in.
func (c *Connector) operator(ctx context.Context) (Organizer, error) {
	var user graphUser
	if err := c.graph.GetJSON(ctx, c.graph.BaseURL()+"/me?$select=id,userPrincipalName,displayName", &user); err != nil {
		return Organizer{}, err
	}
	if user.ID == "" {
		return Organizer{}, errors.New("teams: /me named no user")
	}
	return Organizer{ID: user.ID, UPN: user.UPN, Name: user.DisplayName}, nil
}

func (c *Connector) discover(ctx context.Context, organizer Organizer, kind, collection string, since time.Time) ([]Discovered, error) {
	raw, err := c.graph.GetPaged(ctx, collection)
	if err != nil {
		return nil, err
	}

	found := make([]Discovered, 0, len(raw))
	for _, item := range raw {
		var record graphArtifact
		if err := json.Unmarshal(item, &record); err != nil {
			return nil, fmt.Errorf("teams: decode %s: %w", kind, err)
		}

		if c.appOnly && record.CreatedDateTime.IsZero() {
			return nil, fmt.Errorf("teams: %s %s has no createdDateTime", kind, record.ID)
		}

		// Graph has silently ignored a filter on this collection before.
		if !record.CreatedDateTime.After(since) {
			continue
		}
		if record.ID == "" {
			if c.appOnly {
				return nil, fmt.Errorf("teams: %s has no ID", kind)
			}
			continue
		}
		// Graph's own content URL names the organizer's path, which an
		// attendee's token may not read; the listing's own path it may.
		content := collection + "/" + url.PathEscape(record.ID) + "/content"
		if c.appOnly {
			content = record.TranscriptContentURL
			if kind == KindRecording {
				content = record.RecordingContentURL
			}
			if content == "" {
				return nil, fmt.Errorf("teams: %s %s has no content URL", kind, record.ID)
			}
		}
		found = append(found, discovered(organizer, kind, content, record))
	}

	return found, nil
}

// discovered is one Graph record as an artifact fetched from contentURL.
func discovered(organizer Organizer, kind, contentURL string, record graphArtifact) Discovered {
	mediaType := mediaTypeTranscript
	if kind == KindRecording {
		mediaType = mediaTypeRecording
	}
	// Graph can leave createdDateTime null; the meeting's end is the same day
	// and no later than the transcript.
	occurred := record.CreatedDateTime
	if occurred.IsZero() {
		occurred = record.EndDateTime
	}
	return Discovered{
		Kind:       kind,
		Organizer:  organizer,
		Locator:    record.ID,
		ContentURL: contentURL,
		MediaType:  mediaType,
		Association: domain.Association{
			// What Teams fills the association block with. meetingId is
			// the series and is
			// never a merge key: a weekly standup shares one across every
			// occurrence, so merging on it would collapse a quarter of
			// meetings into a single note.
			PairKey:       record.ContentCorrelationID,
			OccurrenceKey: record.CallID,
			SeriesKey:     record.MeetingID,
			// Provisional, and deliberately at date precision: an
			// artifact's createdDateTime is a proxy for the meeting, not
			// the meeting's own start. Teams publishes
			// a transcript minutes after the meeting ends, so the instant
			// is wrong while the day it implies is right. The detail
			// meeting upgrades it when the real start is available.
			OccurredAt:          occurred,
			OccurredAtSource:    domain.DateSourceProvided,
			OccurredAtPrecision: domain.DatePrecisionDate,
		},
	}
}

func apply(association *domain.Association, detail graphMeeting) {
	if startsThisOccurrence(detail.StartDateTime, association.OccurredAt) {
		// The occurrence's own start instant, which is the strongest date
		// evidence there is and the only thing Teams offers that earns datetime
		// precision.
		association.OccurredAt = detail.StartDateTime
		association.OccurredAtPrecision = domain.DatePrecisionDateTime
	}
	association.Title = detail.Subject
	association.SourceURL = detail.JoinWebURL

	roster := make([]domain.Participant, 0, 1+len(detail.Participants.Attendees))
	if p, ok := participant(detail.Participants.Organizer, "organizer"); ok {
		roster = append(roster, p)
	}
	for _, attendee := range detail.Participants.Attendees {
		if p, ok := participant(attendee, "attendee"); ok {
			roster = append(roster, p)
		}
	}
	if len(roster) > 0 {
		association.Participants = roster
	}
}

// artifactDelay is how long after a meeting starts its transcript may still
// plausibly appear. Graph publishes one minutes after the meeting ends, so a
// day is generous; what matters is that it is shorter than the gap between two
// occurrences of the tightest recurrence, which is a daily meeting.
const artifactDelay = 24 * time.Hour

// startsThisOccurrence reports whether a meeting's start can be the start of
// the occurrence this artifact came from.
//
// It has to be asked because a recurring meeting has one onlineMeeting id for
// the whole series, so its detail carries the *series* start — the first
// occurrence's. Taking that verbatim would date every standup in a quarter to
// the day the series began, which is a series start wearing the name of the
// "occurrence's own start" the strongest rule asks for. When the start belongs
// to a different occurrence the artifact keeps its own createdDateTime at date
// precision, which is that rule's stated fallback: a proxy is taken as the day
// it implies and no time is synthesised from it.
//
// An artifact cannot exist before the meeting that produced it, so a start
// after the creation instant is another occurrence's, not this one's.
func startsThisOccurrence(start, created time.Time) bool {
	if start.IsZero() || created.IsZero() {
		return false
	}
	elapsed := created.Sub(start)
	return elapsed >= 0 && elapsed <= artifactDelay
}

func participant(raw graphParticipant, role string) (domain.Participant, bool) {
	name := raw.Identity.User.DisplayName
	if name == "" && raw.UPN == "" {
		return domain.Participant{}, false
	}
	return domain.Participant{DisplayName: name, Handle: raw.UPN, Role: role}, true
}

// Fetch streams an artifact's bytes. The caller closes the reader.
func (c *Connector) Fetch(ctx context.Context, artifact Discovered) (io.ReadCloser, error) {
	if artifact.ContentURL == "" {
		return nil, errors.New("teams: artifact has no content url")
	}
	// Accept is what makes Graph hand back a transcript as WebVTT rather than
	// its JSON representation; a recording ignores it.
	return c.graph.GetContent(ctx, artifact.ContentURL, artifact.MediaType)
}

// The Graph payloads cappy reads, named for what they are rather than mirrored
// wholesale: every field here is one this package uses.
type graphUser struct {
	ID             string `json:"id"`
	UPN            string `json:"userPrincipalName"`
	DisplayName    string `json:"displayName"`
	AccountEnabled bool   `json:"accountEnabled"`
	UserType       string `json:"userType"`
}

// SeriesKey is the series key a Teams capture of a call carries, its
// meetingId, made from the organiser's object id and the meeting's chat
// thread as Graph makes it: base64 of "1*<organizer>*0**<thread>". Serve's
// page stamps it on a transcript Granular files live, which knows those two
// and nothing else Teams keys a capture by, so assembly can join the two
// (meeting/domain's seriesKey).
func SeriesKey(organizerOID, thread string) string {
	return base64.StdEncoding.EncodeToString([]byte("1*" + organizerOID + "*0**" + thread))
}

type graphEvent struct {
	IsOrganizer   bool `json:"isOrganizer"`
	OnlineMeeting struct {
		JoinURL string `json:"joinUrl"`
	} `json:"onlineMeeting"`
}

type graphArtifact struct {
	ID                   string    `json:"id"`
	MeetingID            string    `json:"meetingId"`
	CallID               string    `json:"callId"`
	ContentCorrelationID string    `json:"contentCorrelationId"`
	CreatedDateTime      time.Time `json:"createdDateTime"`
	EndDateTime          time.Time `json:"endDateTime"`
	TranscriptContentURL string    `json:"transcriptContentUrl"`
	RecordingContentURL  string    `json:"recordingContentUrl"`
}

type graphMeeting struct {
	ID            string    `json:"id"`
	Subject       string    `json:"subject"`
	StartDateTime time.Time `json:"startDateTime"`
	JoinWebURL    string    `json:"joinWebUrl"`
	Participants  struct {
		Organizer graphParticipant   `json:"organizer"`
		Attendees []graphParticipant `json:"attendees"`
	} `json:"participants"`
}

type graphParticipant struct {
	UPN      string `json:"upn"`
	Identity struct {
		User struct {
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
		} `json:"user"`
	} `json:"identity"`
}
