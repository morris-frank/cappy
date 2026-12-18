// Package domain models Intake: capturing one artifact from an external
// source into cappy's custody. A local file was the first source; Teams,
// OneDrive, a HubSpot conversations inbox, a Slack channel, a Zotero group
// library, a public feed and one person's Jamie
// meetings are the ones after it.
//
// Local-audio matching is still absent on purpose: a
// SourceKind nothing can produce is unreachable state, and the constant would
// claim a capability that does not exist (AGENTS.md, "modelled state must be
// reachable").
package domain

import (
	"errors"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
)

// RunRef names the internal/runlog Run that performed a capture. It is a bare
// identifier, not runlog's type: contexts reference each other by ID, exactly
// as runlog's own IntakeRef references this one.
type RunRef string

// IntakeID identifies an Intake. Conventionally a UUIDv7, minted by an
// app-layer port (see internal/intake/app), same reasoning as
// internal/runlog's identifiers.
type IntakeID string

// SourceKind names where an Intake came from.
type SourceKind string

const (
	SourceKindLocalFile SourceKind = "local-file"
	SourceKindTeams     SourceKind = "teams"
	SourceKindOneDrive  SourceKind = "onedrive"
	// SourceKindHubSpot is one message in a HubSpot conversations inbox, and its
	// producer is `cappy-corpus capture pull hubspot`. It arrives with that command rather than
	// with the client that reads the inbox: a kind whose only reader is a test is
	// unreachable modelled state, which is why the adapter landed first and this
	// constant waited for the custody path that emits it.
	SourceKindHubSpot SourceKind = "hubspot"
	// SourceKindSlack is one message in a Slack channel, and its producer is
	// `cappy-corpus messages`. It arrives with that command for the same reason
	// SourceKindHubSpot did: a kind nothing emits is unreachable modelled state.
	//
	// A message and not a channel, and not a thread. A channel holds no bytes of
	// its own, and a thread is a grouping Slack asserts about messages rather than
	// an artifact — so the thread travels with each message as an association,
	// exactly as a HubSpot conversation thread does.
	SourceKindSlack SourceKind = "slack"
	// SourceKindLink is one public http(s) URL fetched once — a fulltext
	// feed's article, or one an operator handed the retired `capture add`: the locator is the URL as typed, and
	// the association's SourceURL the URL the bytes came from after redirects.
	SourceKindLink SourceKind = "link"
	// SourceKindZotero is one item in the team's Zotero group library, and its
	// producer is `cappy-corpus capture pull zotero`. Read only.
	SourceKindZotero SourceKind = "zotero"
	// SourceKindJamie is one meeting the holder of a personal Jamie key
	// recorded, held as Jamie's own JSON, and its producer is `cappy-corpus
	// capture pull jamie`. A meeting's source, read by its attendees.
	SourceKindJamie SourceKind = "jamie"
	// SourceKindFeed is one entry of an RSS or Atom feed config.toml's
	// [[feeds]] lists, and its producer is `cappy-corpus capture pull feeds`: its bytes
	// are the entry as the feed stated it, never the article it links to,
	// which a fulltext feed copies as a SourceKindLink capture beside it. It
	// is not in SourceKinds: see there.
	SourceKindFeed SourceKind = "feed"
	// SourceKindLiterature is one paper a [[literature]] saved query found in
	// PubMed or bioRxiv — its record and abstract, and its open-access full
	// text where the query asks — and its producer is `cappy-corpus capture pull
	// literature`. It is not in SourceKinds: see there.
	SourceKindLiterature SourceKind = "literature"
	// SourceKindSessions is one ended Claude Code or Codex session, sent by its
	// owner's desk (`cappy sessions push`) and held redacted by serve, which
	// grants it to that owner, its one participant, alone.
	SourceKindSessions SourceKind = "sessions"
)

// Source locates where an artifact was captured from.
//
// Locator is the source's own stable name for the artifact — a filesystem path
// for a local file, a Graph artifact id for Teams — and is what makes a second
// refresh recognize an artifact it already holds. It is not a URL to re-fetch
// from: Graph's content URLs are pre-authenticated and expire, so storing one
// would record a locator that stops resolving within the hour.
type Source struct {
	Kind    SourceKind
	Locator string
}

// CapturedArtifact is intake's description of what it captured: the kernel's
// artifact.Ref, which runlog's ArtifactRef embeds too, and what only custody
// records.
type CapturedArtifact struct {
	artifact.Ref

	// QuickXorHash is OneDrive's hash of the same bytes, empty where none was
	// recorded. A lookup key and never the identity: it is the one hash Graph
	// states before a drive item is downloaded.
	QuickXorHash string

	// Origin is what produced the bytes, when something read them and could
	// tell. It is optional and empty means nothing sniffed them: the connectors
	// take custody of what a source handed them and never look inside, and
	// OriginUnknown there would claim a detection that never ran. Only
	// Detect fills it.
	Origin Origin
}

// DateSource names how an occurrence's date was established. Only the values
// something in cappy can actually produce exist: Teams states the occurrence's
// own start instant, OneDrive's filename carries a date, and one imported legacy
// meeting had a date in its title and nowhere else.
//
// Two more are deliberately absent. container-measured needs a media-container
// dependency cappy does not have; user-supplied arrives with the override store,
// which is a later slice. Each is absent because nothing can emit it, not
// because it was forgotten.
type DateSource string

const (
	DateSourceProvided       DateSource = "source-provided"
	DateSourceFilenameParsed DateSource = "filename-parsed"
)

// DatePrecision distinguishes a known instant from a known day. A Teams
// occurrence resolves to an instant; a recording known only by its artifact's
// createdDateTime resolves to the day that instant implies, which is not the
// same claim: an artifact's createdDateTime is a proxy for the occurrence's
// start, so no time is synthesised from it.
type DatePrecision string

const (
	DatePrecisionDateTime DatePrecision = "datetime"
	DatePrecisionDate     DatePrecision = "date"
)

// Participant is someone the source says was invited. It is not evidence that
// they spoke: a roster and a speaker list are different claims, and only the
// transcript supports the second.
type Participant struct {
	DisplayName string
	Handle      string
	Role        string
}

// Association is what only the fetch could have known, recorded when the bytes
// are fetched and never reconstructed from them afterwards. Anything
// recoverable later from the bytes is not recorded here, and a source fact with
// no slot is dropped rather than smuggled in — the block is closed deliberately.
//
// Every field is optional. A local file has none of them, and a connector that
// cannot retrieve a meeting's detail still captures the bytes — permissively,
// because the date gate belongs at the index and the projection rather than at
// capture: connectors are permissive, explicit input is strict.
type Association struct {
	// PairKey, OccurrenceKey and SeriesKey are the source's own identifiers.
	// The first two are the only identifiers that merge two captures
	// automatically (meeting's resemblance is no identifier); SeriesKey names the recurring series and merging on it
	// would collapse a year of weeklies into one meeting.
	PairKey       string
	OccurrenceKey string
	SeriesKey     string

	OccurredAt          time.Time
	OccurredAtSource    DateSource
	OccurredAtPrecision DatePrecision

	Title        string
	SourceURL    string
	Participants []Participant

	// Speakers is who the source says spoke, and Summary is a summary the source
	// itself carried. Both are the source's own claims, recorded at fetch time
	// rather than derived: a summary cappy generated would be indistinguishable
	// from one the source wrote, and a speaker list recomputed from the words
	// would answer a different question than "who did the source say was
	// talking".
	//
	// Summary's producers are the one-off import of the legacy archive, a feed
	// entry's own summary and a paper's abstract. Those two are in the bytes
	// too, and copied here at capture because Summary is where every reader
	// looks; a capture held before they were is left as it is, its summary
	// read from those bytes at projection (intake/app's HeldSummaries).
	Speakers []string
	Summary  string

	// Citation is the item's CSL-JSON as the source returned it, undecoded:
	// the vocabulary is the source's. Its producer is `cappy-corpus capture pull zotero`.
	Citation []byte

	// AddedAt is when the source says the item entered its library — Zotero's
	// dateAdded, which the CSL-JSON does not carry. Its producer is `cappy-corpus capture pull zotero`.
	AddedAt time.Time

	// Zotero is the item's metadata beyond its CSL-JSON, the first fetch's,
	// and nil for every other source. Its producer is `cappy-corpus capture pull zotero`.
	Zotero *ZoteroItem
}

// Intake is the aggregate root: one capture of one artifact from one
// source.
type Intake struct {
	ID          IntakeID
	Source      Source
	CapturedAt  time.Time
	Artifact    CapturedArtifact
	Association Association
}

var (
	ErrMissingID       = errors.New("intake: id is required")
	ErrMissingLocator  = errors.New("intake: source locator is required")
	ErrMissingCaptured = errors.New("intake: capturedAt is required")

	ErrDateWithoutSource       = errors.New("intake: occurredAt requires occurredAtSource")
	ErrDateWithoutPrecision    = errors.New("intake: occurredAt requires occurredAtPrecision")
	ErrDateEvidenceWithoutDate = errors.New("intake: date evidence without an occurredAt to qualify")
)

// NewIntake builds an Intake, validating the fields JSON Schema equivalents
// would call required.
func NewIntake(id IntakeID, source Source, capturedAt time.Time, artifact CapturedArtifact, association Association) (Intake, error) {
	if id == "" {
		return Intake{}, ErrMissingID
	}
	if source.Locator == "" {
		return Intake{}, ErrMissingLocator
	}
	if capturedAt.IsZero() {
		return Intake{}, ErrMissingCaptured
	}
	if err := validateArtifact(artifact); err != nil {
		return Intake{}, err
	}
	if err := validateAssociation(association); err != nil {
		return Intake{}, err
	}

	return Intake{
		ID:          id,
		Source:      source,
		CapturedAt:  capturedAt,
		Artifact:    artifact,
		Association: association,
	}, nil
}

// validateAssociation keeps the date and its evidence inseparable. A date with
// no stated source is a date nothing can be decided about later: the resolution
// rule is part of the record, not a detail of whichever connector happened to
// fetch it, and a precision without an instant to qualify describes nothing at
// all.
func validateAssociation(association Association) error {
	hasDate := !association.OccurredAt.IsZero()

	switch {
	case hasDate && association.OccurredAtSource == "":
		return ErrDateWithoutSource
	case hasDate && association.OccurredAtPrecision == "":
		return ErrDateWithoutPrecision
	case !hasDate && (association.OccurredAtSource != "" || association.OccurredAtPrecision != ""):
		return ErrDateEvidenceWithoutDate
	default:
		return nil
	}
}

func validateArtifact(artifact CapturedArtifact) error {
	switch {
	case artifact.Kind == "":
		return errors.New("intake: artifact kind is required")
	case artifact.Location == "":
		return errors.New("intake: artifact location is required")
	case artifact.ContentHash == "":
		return errors.New("intake: artifact contentHash is required")
	case artifact.MediaType == "":
		return errors.New("intake: artifact mediaType is required")
	default:
		return nil
	}
}
