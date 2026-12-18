// Package onedrive discovers meeting recordings in an organizer's OneDrive and
// fetches their bytes.
//
// It is the second Graph adapter and, often, a second route to the same bytes:
// Teams stores a meeting recording in the organizer's drive, so a file found
// here is frequently the very artifact internal/intake/adapter/teams captures
// through onlineMeetings. That duplication is not suppressed here. Identical
// bytes are one artifact and assembly is what applies the rule;
// a connector that tried to second-guess it would have to decide which copy is
// real, and it has no basis for that. What it does report is the QuickXorHash
// Graph states for each file, which is how the sweep recognises bytes cappy
// already holds and declines to download them again.
//
// What the drive adds is reach. A recording outlives the onlineMeeting record
// that produced it, survives the meeting being deleted from a calendar, and is
// there for meetings the operator did not organize — none of which the
// meeting's own recordings listing will show.
//
// What the drive costs is evidence. A drive item asserts no meeting
// identifiers at all, and its date comes from the filename, which is the
// weakest rule the date resolution admits.
package onedrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/progress"
)

// KindRecording is the only artifact kind a drive yields. A transcript lives in
// the meeting, not in the file store, so there is no second constant here.
const KindRecording = "recording"

// recordingsFolders are the names Teams gives the folder it saves a non-channel
// meeting recording into.
//
// There is more than one because Microsoft creates the folder in the drive's
// own language. Addressing a single hard-coded name is how a whole tenant
// silently reports nothing — the path 404s, a 404 is an ordinary "this account
// has never recorded a meeting", and the run exits 0 having found none of them.
//
// So the folder is found by listing the drive root and matching a name, not by
// addressing a path. A drive whose folder matches nothing here is reported with
// the names cappy looked for, which is what makes the next language a one-line
// change somebody can make from the error message rather than a silence nobody
// notices.
//
// Both names here are ones cappy has actually seen: "Recordings" in an English
// drive and "Aufnahmen" in a German tenant's. Guessing a
// translation does not work — the first attempt at this guessed
// "Aufzeichnungen", which is the better dictionary answer and is not what
// OneDrive calls the folder. If a third name turns up and this list becomes a
// chore, the alternative is to stop naming folders at all and scan every
// root-level folder for files carrying the stamp below, which is what actually
// identifies a recording.
var recordingsFolders = []string{"Recordings", "Aufnahmen"}

// Status is one account's outcome, with the same three values the Teams sweep
// uses: cappy reached the drive, the drive said there is nothing, or cappy
// could not tell. They are also progress.Status's three values, because report
// converts one to the other by value; kept in step by
// TestStatusMatchesTheProgressVocabulary, not by hope.
type Status string

const (
	// StatusOK means cappy listed this account's recordings folder.
	StatusOK Status = "ok"
	// StatusSkipped means the folder is not there: a 404. Most accounts in a
	// tenant have never recorded a meeting, so this is the common answer and
	// not a fault.
	StatusSkipped Status = "skipped"
	// StatusFailed means cappy could not read the drive: 403, 429, 5xx, or a
	// timeout. What it holds is unknown, which is not the same as empty.
	StatusFailed Status = "failed"
)

// Organizer is an account whose drive cappy reads.
//
// The list is supplied by the caller rather than queried here. One run reads
// one set of accounts, and a second directory query would let the Teams sweep
// and the drive sweep disagree about who is in the tenant — including in the
// window where somebody is offboarded between the two.
type Organizer struct {
	ID   string
	UPN  string
	Name string
}

// Discovered is one recording the drive holds, before its bytes are fetched.
type Discovered struct {
	Kind      string
	Organizer Organizer
	// Locator is the driveItem id, stable across runs, which is what lets the
	// artifact store recognise a re-fetch of something it already holds.
	Locator    string
	ContentURL string
	MediaType  string
	// Name is the filename, kept because it is the only human-legible handle a
	// drive item has and every fact below was derived from it.
	Name string
	// QuickXorHash is Graph's file.hashes.quickXorHash, empty where Graph
	// stated none. It is the one fact about the bytes known before they are
	// fetched, which is what lets a sweep skip a recording cappy already holds.
	QuickXorHash string
	// Association is what the drive asserts, recorded at fetch time.
	Association domain.Association
}

// AccountResult is one account's outcome and whatever cappy found in it.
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

// Connector reads one tenant's drives.
type Connector struct {
	graph *msgraph.Client
	zone  *time.Location
	// reporter says how far the sweep has got, in the vocabulary the Teams
	// sweep also reports in — the two say the same things about the same
	// accounts, and one reporter serves both because of it.
	reporter progress.Sweep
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

// New returns a Connector.
//
// zone is the operator's zone, and it is a parameter rather than an option
// because nothing here works without it: a recording's filename states a wall
// clock and no offset, so the zone is what turns that into a day.
func New(graph *msgraph.Client, zone *time.Location, opts ...Option) *Connector {
	if zone == nil {
		zone = time.UTC
	}
	connector := &Connector{graph: graph, zone: zone, reporter: progress.Nop{}}
	for _, opt := range opts {
		opt(connector)
	}
	return connector
}

// collectConcurrency is how many drives are read at once. One folder listing
// per account is a single cheap request, but a tenant has tens of accounts and
// most of them answer 404 — which is still a round trip each.
const collectConcurrency = 8

// Collect lists every recording created after since, for each organizer given.
//
// It returns an error only when the run was cancelled. There is no tenant-wide
// request to fail here: a drive that cannot be read is one account's outcome,
// and the sweep keeps what it managed to find.
func (c *Connector) Collect(ctx context.Context, organizers []Organizer, since time.Time) ([]AccountResult, error) {
	c.reporter.Accounts(len(organizers))

	// Indexed rather than appended, so the output stays in the caller's
	// organizer order and a run's summary does not reshuffle itself.
	results := make([]AccountResult, len(organizers))

	var wait sync.WaitGroup
	slots := make(chan struct{}, collectConcurrency)
	for i, organizer := range organizers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			slots <- struct{}{}
			defer func() { <-slots }()

			if ctx.Err() != nil {
				return
			}
			results[i] = c.collectOne(ctx, organizer, since)
			c.reporter.AccountRead(report(results[i]))
		}()
	}
	wait.Wait()

	// Checked after the workers have stopped: a cancelled sweep has no result
	// worth reporting, and returning a half-read tenant as a complete one is
	// how a watermark advances past recordings cappy never looked for.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func (c *Connector) collectOne(ctx context.Context, organizer Organizer, since time.Time) AccountResult {
	result := AccountResult{Organizer: organizer, Status: StatusOK}

	folders, err := c.recordingFolders(ctx, organizer)
	if err != nil {
		return classify(result, err)
	}
	if len(folders) == 0 {
		// Most accounts in a tenant have genuinely never recorded a meeting, so
		// this is the ordinary answer. It names what cappy looked for, because
		// the other thing it can mean is a language nobody has added yet, and
		// those two must not be indistinguishable.
		result.Status = StatusSkipped
		result.Reason = "no recordings folder in this drive (looked for " +
			strings.Join(recordingsFolders, ", ") + ")"
		return result
	}

	for _, folder := range folders {
		raw, err := c.graph.GetPaged(ctx, c.childrenURL(organizer, folder))
		if err != nil {
			return classify(result, err)
		}
		for _, entry := range raw {
			var item driveItem
			if err := json.Unmarshal(entry, &item); err != nil {
				result.Status = StatusFailed
				result.Reason = fmt.Sprintf("onedrive: decode drive item: %v", err)
				return result
			}
			if found, ok := c.describe(organizer, item, since); ok {
				result.Discovered = append(result.Discovered, found)
			}
		}
	}

	return result
}

// recordingFolders finds the drive's recordings folder by listing the root and
// matching a name, rather than by addressing a path that may not exist in this
// drive's language.
func (c *Connector) recordingFolders(ctx context.Context, organizer Organizer) ([]string, error) {
	raw, err := c.graph.GetPaged(ctx, fmt.Sprintf("%s/users/%s/drive/root/children?$select=id,name,folder&$top=200",
		c.graph.BaseURL(), url.PathEscape(organizer.ID)))
	if err != nil {
		return nil, err
	}

	var ids []string
	for _, entry := range raw {
		var item driveItem
		if err := json.Unmarshal(entry, &item); err != nil {
			return nil, fmt.Errorf("onedrive: decode drive item: %w", err)
		}
		// The folder facet, not the name, is what makes something a folder — a
		// file called "Recordings" is a file.
		if item.ID == "" || item.Folder == nil {
			continue
		}
		for _, name := range recordingsFolders {
			if strings.EqualFold(item.Name, name) {
				ids = append(ids, item.ID)
				break
			}
		}
	}
	return ids, nil
}

// classify turns a Graph error into an account outcome. Only 404 is a skip —
// an account with no OneDrive at all. Every other status leaves the drive's
// contents unknown, and reporting unknown as empty is how a throttled account
// silently loses its recordings.
func classify(result AccountResult, err error) AccountResult {
	if status, ok := msgraph.Status(err); ok && status == 404 {
		result.Status = StatusSkipped
		result.Reason = "this account has no drive"
		return result
	}
	result.Status = StatusFailed
	// msgraph strips the query string and truncates Graph's message, so this
	// carries no token and no response body.
	result.Reason = err.Error()
	return result
}

func (c *Connector) childrenURL(organizer Organizer, folderID string) string {
	return fmt.Sprintf("%s/users/%s/drive/items/%s/children?%s",
		c.graph.BaseURL(),
		url.PathEscape(organizer.ID),
		url.PathEscape(folderID),
		// $select keeps the payload to the five fields below; file carries
		// Graph's hashes. No $filter: Graph
		// does not accept one on createdDateTime for a children collection, so
		// the cutoff is applied in describe. A recordings folder holds tens of
		// items, not thousands, which is what makes that acceptable.
		"$select=id,name,createdDateTime,webUrl,file&$top=200",
	)
}

func (c *Connector) describe(organizer Organizer, item driveItem, since time.Time) (Discovered, bool) {
	// No file facet means a folder, and no id means nothing cappy could fetch
	// twice. Either way it is not an artifact.
	if item.ID == "" || item.File.MimeType == "" {
		return Discovered{}, false
	}
	if !since.IsZero() && !item.CreatedDateTime.After(since) {
		return Discovered{}, false
	}

	title, occurredAt, ok := parseName(item.Name, c.zone)
	if !ok {
		// A drive holds whatever its owner puts in it. Without the stamp Teams
		// appends there is no date, and no date means a quarantined meeting per
		// file — so an unrecognised name is left where it is rather than
		// captured into a pile cappy cannot file.
		return Discovered{}, false
	}

	return Discovered{
		Kind:      KindRecording,
		Organizer: organizer,
		Locator:   item.ID,
		// The Graph item endpoint, not the item's own @microsoft.graph.download
		// Url: that one is pre-authenticated, expires within the hour, and would
		// be stale by the time a long sweep reached it. Graph answers this with
		// a redirect to the same storage, and msgraph drops the bearer token on
		// the way.
		ContentURL: fmt.Sprintf("%s/users/%s/drive/items/%s/content",
			c.graph.BaseURL(), url.PathEscape(organizer.ID), url.PathEscape(item.ID)),
		MediaType:    item.File.MimeType,
		Name:         item.Name,
		QuickXorHash: item.File.Hashes.QuickXorHash,
		Association: domain.Association{
			// No pairKey, occurrenceKey or seriesKey. A drive item carries none
			// of Teams' meeting identifiers, so this recording merges with the
			// Teams copy of itself on identical bytes — and with nothing else
			// at all. Inventing a key from the filename would be exactly the
			// heuristic merge the hard-identifier rule exists to forbid.
			OccurredAt:       occurredAt,
			OccurredAtSource: domain.DateSourceFilenameParsed,
			// The day is claimed and the instant is not. The stamp is a wall
			// clock with no offset, resolved just now in the operator's zone,
			// which settles the day; but it is when the recording started, and
			// that is near to rather than equal to when the meeting did
			// — which is why a filename-parsed date is the weakest evidence
			// there is and a source-stated start outranks it.
			OccurredAtPrecision: domain.DatePrecisionDate,
			Title:               title,
			SourceURL:           item.WebURL,
		},
	}, true
}

// recordingStamp matches the marker Teams appends to a recording's filename:
//
//	Soil trial review-20260804_113000-Meeting Recording.mp4
//	Soil trial review-20260804_113000UTC-Meeting Recording.mp4
//
// Both forms are live in one tenant at once — Microsoft changed the convention
// partway through 2026 and did not rename what was already there. The optional
// suffix is not decoration: it is the only thing that says which zone the
// numbers are in, and a matcher that demanded a hyphen straight after the
// digits would skip every newer recording without a word.
//
// The leading group is greedy, so a subject that contains its own stamp-shaped
// text cannot claim the real one — the last match wins. What follows the stamp
// is deliberately unmatched: "Meeting Recording" is localised per tenant, and
// requiring the English words would find nothing outside an English tenant.
var recordingStamp = regexp.MustCompile(`^(.*)-(\d{8}_\d{6})(UTC)?-`)

// parseName reads a recording's subject and start from its filename.
func parseName(name string, zone *time.Location) (title string, at time.Time, ok bool) {
	match := recordingStamp.FindStringSubmatch(name)
	if match == nil {
		return "", time.Time{}, false
	}

	// A stamp that says UTC is in UTC. One that says nothing is the organizer's
	// own wall clock, which is why the connector needs a zone at all — and why
	// reading the newer form in that zone would put a late-evening meeting on
	// the wrong day.
	stamped := zone
	if match[3] != "" {
		stamped = time.UTC
	}

	at, err := time.ParseInLocation("20060102_150405", match[2], stamped)
	if err != nil {
		// Shaped like a stamp and not one — 20261332_000000. Rejected rather
		// than salvaged: a filename cappy half-understands is worse evidence
		// than one it does not recognise at all.
		return "", time.Time{}, false
	}

	return strings.TrimSpace(match[1]), at, true
}

// Fetch streams a recording's bytes. The caller closes the reader.
func (c *Connector) Fetch(ctx context.Context, artifact Discovered) (io.ReadCloser, error) {
	if artifact.ContentURL == "" {
		return nil, errors.New("onedrive: artifact has no content url")
	}
	// No Accept: a drive item has one representation, and asking for a media
	// type Graph has not been asked to convert to earns a 406.
	return c.graph.GetContent(ctx, artifact.ContentURL, "")
}

// driveItem is the Graph payload cappy reads, named for what it is rather than
// mirrored wholesale: every field here is one this package uses.
type driveItem struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	WebURL          string    `json:"webUrl"`
	CreatedDateTime time.Time `json:"createdDateTime"`
	File            struct {
		MimeType string `json:"mimeType"`
		Hashes   struct {
			QuickXorHash string `json:"quickXorHash"`
		} `json:"hashes"`
	} `json:"file"`
	// Folder is present only on a folder, which is how a folder is told from a
	// file. A pointer so its absence is distinguishable from a zero value.
	Folder *struct {
		ChildCount int `json:"childCount"`
	} `json:"folder"`
}
