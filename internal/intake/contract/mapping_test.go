package contract_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/intakesidecar"
	"github.com/morris-frank/cappy/internal/intake/contract"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
)

const storedAt = "/var/mario/intake/teams/MSMjMCMjMGE1ZjJmZjMtNGRjMy00.transcript"

func decodeFixture(t *testing.T, name string) (intakesidecar.IntakeSidecar, error) {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "intake", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}

	var sidecar intakesidecar.IntakeSidecar
	return sidecar, json.Unmarshal(data, &sidecar)
}

func TestFromSidecar(t *testing.T) {
	sidecar, err := decodeFixture(t, "teams-transcript.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}

	intake, runID, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}

	if intake.Source.Kind != domain.SourceKindTeams {
		t.Errorf("Source.Kind = %q, want teams", intake.Source.Kind)
	}
	if runID != "019fda81-83cf-72d1-bd4a-f55b6715f8af" {
		t.Errorf("runID = %q, want the sidecar's runId", runID)
	}
	if intake.Artifact.Location != storedAt {
		t.Errorf("Artifact.Location = %q, want the caller-supplied path", intake.Artifact.Location)
	}
	if want := time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC); !intake.Association.OccurredAt.Equal(want) {
		t.Errorf("OccurredAt = %v, want %v", intake.Association.OccurredAt, want)
	}
	if intake.Association.OccurredAtSource != domain.DateSourceProvided {
		t.Errorf("OccurredAtSource = %q, want source-provided", intake.Association.OccurredAtSource)
	}
	if len(intake.Association.Participants) != 2 ||
		intake.Association.Participants[0].Role != "organizer" ||
		intake.Association.Participants[1].DisplayName != "Tess Vos" {
		t.Errorf("Participants = %+v, want the roster in order", intake.Association.Participants)
	}
	// The second participant has no handle in the fixture. An absent optional
	// must arrive as empty, not as a nil dereference.
	if intake.Association.Participants[1].Handle != "" {
		t.Errorf("Participants[1].Handle = %q, want empty", intake.Association.Participants[1].Handle)
	}
}

// One writer and one reader, and what one writes the other reads back
// unchanged. Anything that survives this loop is a fact the store can be
// trusted to still hold after a restart.
func TestRoundTrip(t *testing.T) {
	sidecar, err := decodeFixture(t, "teams-transcript.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}

	intake, runID, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}

	roundTripped, gotRunID, err := contract.FromSidecar(contract.ToSidecar(intake, runID), storedAt)
	if err != nil {
		t.Fatalf("FromSidecar(ToSidecar(...)) error = %v, want nil", err)
	}

	if gotRunID != runID {
		t.Errorf("runID = %q, want %q", gotRunID, runID)
	}
	if !roundTripped.CapturedAt.Equal(intake.CapturedAt) {
		t.Errorf("CapturedAt = %v, want %v", roundTripped.CapturedAt, intake.CapturedAt)
	}
	roundTripped.CapturedAt = intake.CapturedAt // Compared above; time.Time is not ==-comparable across locations.
	if !roundTripped.Association.OccurredAt.Equal(intake.Association.OccurredAt) {
		t.Errorf("OccurredAt = %v, want %v", roundTripped.Association.OccurredAt, intake.Association.OccurredAt)
	}
	roundTripped.Association.OccurredAt = intake.Association.OccurredAt

	if diff := compare(roundTripped, intake); diff != "" {
		t.Errorf("round trip changed the intake: %s", diff)
	}
}

// The sidecar `cappy-corpus capture pull hubspot` writes: a `hubspot` source kind, an API path
// for a locator, and the two participant roles a conversation has rather than a
// meeting's. The fixture is a record the command actually produced, not one
// written from the schema — a format that has only ever met its own assumptions
// has not been tested.
//
// Both widenings are asserted here because both were found the same way: the
// enum they were added to could not express a captured record, and the sidecar
// was unreadable the moment a second run tried to recognise bytes it already
// held.
func TestFromSidecarReadsAHubSpotCapturedMessage(t *testing.T) {
	sidecar, err := decodeFixture(t, "hubspot-message.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}

	intake, _, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}

	if intake.Source.Kind != domain.SourceKindHubSpot {
		t.Errorf("Source.Kind = %q, want hubspot", intake.Source.Kind)
	}
	// The direction the source asserted, which is the whole reason the role enum
	// was widened rather than every actor being recorded as an attendee.
	roles := []string{}
	for _, participant := range intake.Association.Participants {
		roles = append(roles, participant.Role)
	}
	if len(roles) != 2 || roles[0] != "sender" || roles[1] != "recipient" {
		t.Errorf("participant roles = %v, want [sender recipient]", roles)
	}

	roundTripped, _, err := contract.FromSidecar(contract.ToSidecar(intake, "019fda81-83cf-72d1-bd4a-f55b6715f8b1"), storedAt)
	if err != nil {
		t.Fatalf("FromSidecar(ToSidecar(...)) error = %v, want nil", err)
	}
	roundTripped.CapturedAt, roundTripped.Association.OccurredAt = intake.CapturedAt, intake.Association.OccurredAt
	if diff := compare(roundTripped, intake); diff != "" {
		t.Errorf("round trip changed the intake: %s", diff)
	}
}

// The sidecar `cappy-corpus messages` writes: a `slack` source kind, a (channel, ts)
// locator, and a channel id in the series key. The fixture is a record the
// command actually produced, not one written from the schema — a format that has
// only ever met its own assumptions has not been tested.
//
// The `slack` widening is asserted here because it was added the same way the
// `hubspot` one was: the enum could not express a captured record.
func TestFromSidecarReadsASlackCapturedMessage(t *testing.T) {
	sidecar, err := decodeFixture(t, "slack-message.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}

	intake, _, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}

	if intake.Source.Kind != domain.SourceKindSlack {
		t.Errorf("Source.Kind = %q, want slack", intake.Source.Kind)
	}
	// The channel id, which is the one fact about a Slack message that is not
	// recoverable from its own bytes: conversations.history does not echo it. If
	// the contract dropped it, the capture would be of messages belonging to
	// nothing.
	if intake.Association.SeriesKey != "C0INTAKE" {
		t.Errorf("Association.SeriesKey = %q, want the channel id", intake.Association.SeriesKey)
	}
	// One sender and no recipient. A channel message states who wrote it and
	// nothing about who received it, so the role enum needed no widening for
	// this source — reuse rather than a fifth value.
	roles := []string{}
	for _, participant := range intake.Association.Participants {
		roles = append(roles, participant.Role)
	}
	if len(roles) != 1 || roles[0] != "sender" {
		t.Errorf("participant roles = %v, want [sender]", roles)
	}

	roundTripped, _, err := contract.FromSidecar(contract.ToSidecar(intake, "019fda81-83cf-72d1-bd4a-f55b6715f8b1"), storedAt)
	if err != nil {
		t.Fatalf("FromSidecar(ToSidecar(...)) error = %v, want nil", err)
	}
	roundTripped.CapturedAt, roundTripped.Association.OccurredAt = intake.CapturedAt, intake.Association.OccurredAt
	if diff := compare(roundTripped, intake); diff != "" {
		t.Errorf("round trip changed the intake: %s", diff)
	}
}

// A link's sidecar, as `cappy-corpus add http://go.dev/blog/errors-are-values`
// wrote it: the URL as typed is the locator and the URL after the redirect to
// https is the source URL.
func TestFromSidecarReadsACapturedLink(t *testing.T) {
	sidecar, err := decodeFixture(t, "link-page.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	intake, _, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}
	if intake.Source.Kind != domain.SourceKindLink || intake.Source.Locator != "http://go.dev/blog/errors-are-values" {
		t.Errorf("Source = %+v, want the link as typed", intake.Source)
	}
	if intake.Association.SourceURL != "https://go.dev/blog/errors-are-values" {
		t.Errorf("Association.SourceURL = %q, want the final URL", intake.Association.SourceURL)
	}
	roundTripped, _, err := contract.FromSidecar(contract.ToSidecar(intake, "01a0d6c8-a21a-775d-9867-bdcbfb43dec9"), storedAt)
	if err != nil {
		t.Fatalf("FromSidecar(ToSidecar(...)) error = %v, want nil", err)
	}
	roundTripped.CapturedAt = intake.CapturedAt
	if diff := compare(roundTripped, intake); diff != "" {
		t.Errorf("round trip changed the intake: %s", diff)
	}
}

// A feed entry's sidecar, copied from a real pull of Seed World's feed: the
// locator is the entry's GUID under its feed's name, and the title, link and
// stated date are the feed's own.
func TestFromSidecarReadsACapturedFeedEntry(t *testing.T) {
	sidecar, err := decodeFixture(t, "feed-entry.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	intake, _, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}
	if intake.Source.Kind != domain.SourceKindFeed || intake.Source.Locator != "feeds/seedworld/https://www.seedworld.com/?p=127708" {
		t.Errorf("Source = %+v, want the entry by its feed and GUID", intake.Source)
	}
	if intake.Association.SourceURL != "https://www.seedworld.com/europe/2026/10/02/organic-breeding-rules-variety-choice/" {
		t.Errorf("Association.SourceURL = %q, want the entry's link", intake.Association.SourceURL)
	}
	if intake.Association.OccurredAtSource != domain.DateSourceProvided || intake.Association.OccurredAt.IsZero() {
		t.Errorf("Association = %+v, want the feed's stated date", intake.Association)
	}
	roundTripped, _, err := contract.FromSidecar(contract.ToSidecar(intake, "01a105f1-bf0a-74eb-96b1-7112e16b1741"), storedAt)
	if err != nil {
		t.Fatalf("FromSidecar(ToSidecar(...)) error = %v, want nil", err)
	}
	roundTripped.CapturedAt = intake.CapturedAt
	if diff := compare(roundTripped, intake); diff != "" {
		t.Errorf("round trip changed the intake: %s", diff)
	}
}

// A Zotero item's sidecar carries the item's CSL-JSON undecoded, and a round
// trip hands back the bytes it was given.
func TestFromSidecarReadsACapturedZoteroItem(t *testing.T) {
	sidecar, err := decodeFixture(t, "zotero-item.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	intake, _, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}
	if intake.Source.Kind != domain.SourceKindZotero || intake.Source.Locator != "zotero/groups/6463098/items/8SYZHBBC" {
		t.Errorf("Source = %+v, want the item by its key", intake.Source)
	}
	var citation struct {
		DOI string `json:"DOI"`
	}
	if err := json.Unmarshal(intake.Association.Citation, &citation); err != nil || citation.DOI != "10.1093/nar/gkaf1040" {
		t.Errorf("Association.Citation = %s (%v), want Zotero's CSL-JSON with its DOI", intake.Association.Citation, err)
	}
	if want := time.Date(2026, 9, 23, 2, 18, 31, 0, time.UTC); !intake.Association.AddedAt.Equal(want) {
		t.Errorf("Association.AddedAt = %v, want Zotero's dateAdded %v", intake.Association.AddedAt, want)
	}
	roundTripped, _, err := contract.FromSidecar(contract.ToSidecar(intake, "01a0e1c4-29f1-7a88-b0c4-1d5e3f7a9c26"), storedAt)
	if err != nil {
		t.Fatalf("FromSidecar(ToSidecar(...)) error = %v, want nil", err)
	}
	if diff := compare(roundTripped, intake); diff != "" {
		t.Errorf("round trip changed the intake: %s", diff)
	}
}

// A Zotero item's sidecar carries what CSL-JSON has no slot for — its type,
// every creator's role, its tags, its collections by name, its child notes'
// HTML and each attachment's annotations under it — and a round trip keeps it
// exactly; a sidecar from before it reads as having none.
func TestFromSidecarReadsAZoteroItemsMetadata(t *testing.T) {
	sidecar, err := decodeFixture(t, "zotero-item-metadata.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	intake, _, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}
	item := intake.Association.Zotero
	if item == nil {
		t.Fatal("Association.Zotero = nil, want the item's metadata")
	}
	if item.Version != 2159 || item.ItemType != "journalArticle" || item.BestAttachment != "FULBD8YN" || item.PublicationTitle != "Nucleic Acids Research" || item.DOI != "10.1093/nar/gkaf1040" {
		t.Errorf("Zotero = %+v", item)
	}
	if len(item.Creators) != 6 || item.Creators[0] != (domain.ZoteroCreator{CreatorType: "author", FirstName: "Donovan H", LastName: "Parks"}) {
		t.Errorf("Creators = %+v", item.Creators)
	}
	if len(item.Tags) != 2 || item.Tags[1] != (domain.ZoteroTag{Tag: "Genomics", Automatic: true}) || item.Tags[0].Automatic {
		t.Errorf("Tags = %+v, want a person's tag and Zotero's automatic one", item.Tags)
	}
	if len(item.Collections) != 1 || item.Collections[0] != "Soil microbiome" {
		t.Errorf("Collections = %v", item.Collections)
	}
	if len(item.Notes) != 1 || item.Notes[0].HTML != "<p>Reading notes</p>" || item.Notes[0].Key != "K3W7QZ2D" {
		t.Errorf("Notes = %+v", item.Notes)
	}
	if len(item.Attachments) != 2 || item.Attachments[0].MD5 != "b569d6430a11d8c430d0aea959492b4f" || len(item.Attachments[1].Annotations) != 0 {
		t.Fatalf("Attachments = %+v", item.Attachments)
	}
	if got, want := item.Attachments[0].Annotations, (domain.ZoteroAnnotation{
		Key: "NAEYR9J3", Type: "highlight", Text: "highlighted datasets", Color: "#ffd400", PageLabel: "3",
		DateModified: time.Date(2026, 10, 19, 13, 52, 9, 0, time.UTC),
	}); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("Annotations = %+v, want %+v", got, want)
	}

	roundTripped, _, err := contract.FromSidecar(contract.ToSidecar(intake, "01a0e1c4-29f1-7a88-b0c4-1d5e3f7a9c26"), storedAt)
	if err != nil {
		t.Fatalf("FromSidecar(ToSidecar(...)) error = %v, want nil", err)
	}
	if !reflect.DeepEqual(roundTripped.Association.Zotero, item) {
		t.Errorf("round trip = %+v, want %+v", roundTripped.Association.Zotero, item)
	}

	before, err := decodeFixture(t, "zotero-item.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if held, _, err := contract.FromSidecar(before, storedAt); err != nil || held.Association.Zotero != nil {
		t.Errorf("a sidecar from before the field = %+v, %v, want no metadata", held.Association.Zotero, err)
	}
}

// The item's metadata alone, as a later version is held beside its capture,
// maps both ways like the sidecar's.
func TestZoteroItemMapsAlone(t *testing.T) {
	item := &domain.ZoteroItem{Version: 7, ItemType: "preprint", Notes: []domain.ZoteroNote{{Key: "N", HTML: ""}}}
	if got := contract.ZoteroFromSidecar(contract.ZoteroToSidecar(item)); !reflect.DeepEqual(got, item) {
		t.Errorf("round trip = %+v, want %+v", got, item)
	}
}

// A literature paper's sidecar names the paper by its DOI and says which
// source's record the bytes are, and a round trip keeps both.
func TestFromSidecarReadsACapturedPaper(t *testing.T) {
	sidecar, err := decodeFixture(t, "literature-paper.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	intake, runID, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}
	if intake.Source.Kind != domain.SourceKindLiterature || intake.Source.Locator != "literature/doi/10.1021/acs.jafc.6c05425" {
		t.Errorf("Source = %+v, want the paper by its DOI", intake.Source)
	}
	if intake.Artifact.Kind != "pubmed-record" || intake.Artifact.MediaType != "application/xml" {
		t.Errorf("Artifact = %+v, want PubMed's XML record", intake.Artifact)
	}
	if intake.Association.SourceURL != "https://doi.org/10.1021/acs.jafc.6c05425" || intake.Association.Citation != nil {
		t.Errorf("Association = %+v, want the DOI's resolver and no citation cappy assembled", intake.Association)
	}
	roundTripped, _, err := contract.FromSidecar(contract.ToSidecar(intake, runID), storedAt)
	if err != nil {
		t.Fatalf("FromSidecar(ToSidecar(...)) error = %v, want nil", err)
	}
	if diff := compare(roundTripped, intake); diff != "" {
		t.Errorf("round trip changed the intake: %s", diff)
	}
}

// A drive recording carries Graph's QuickXorHash beside cappy's own sha256: it
// is the only hash Graph states before the bytes are fetched, so it is what a
// later sweep recognises the recording by. The fixture is a real capture's
// sidecar with the hash Graph stated for that drive item.
func TestFromSidecarReadsARecordingsQuickXorHash(t *testing.T) {
	sidecar, err := decodeFixture(t, "onedrive-recording.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	intake, _, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}
	if intake.Artifact.QuickXorHash != "OIlJ82bZ6RHxc9Jm3jELvysT8Ko=" {
		t.Errorf("Artifact.QuickXorHash = %q, want Graph's value", intake.Artifact.QuickXorHash)
	}
	roundTripped, _, err := contract.FromSidecar(contract.ToSidecar(intake, "01a06a6e-58d6-774a-9ff5-76b9cee74839"), storedAt)
	if err != nil {
		t.Fatalf("FromSidecar(ToSidecar(...)) error = %v, want nil", err)
	}
	roundTripped.CapturedAt = intake.CapturedAt
	if diff := compare(roundTripped, intake); diff != "" {
		t.Errorf("round trip changed the intake: %s", diff)
	}

	// A capture that recorded none writes none, rather than an empty string
	// the pattern would refuse.
	intake.Artifact.QuickXorHash = ""
	if written := contract.ToSidecar(intake, "01a06a6e-58d6-774a-9ff5-76b9cee74839"); written.Artifact.QuickXorHash != nil {
		t.Errorf("ToSidecar() QuickXorHash = %q, want absent", *written.Artifact.QuickXorHash)
	}
}

// A local file asserts nothing beyond its bytes. Its sidecar must omit the
// association rather than carry an empty object, which would read as "the
// source was asked and had nothing to say".
func TestToSidecarOmitsAnEmptyAssociation(t *testing.T) {
	intake, err := domain.NewIntake(
		"019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		domain.Source{Kind: domain.SourceKindLocalFile, Locator: "./meeting.wav"},
		time.Now().UTC(),
		domain.CapturedArtifact{Ref: artifact.Ref{Kind: "audio", Location: "./meeting.wav", ContentHash: "sha256:abc", MediaType: "audio/wav"}},
		domain.Association{},
	)
	if err != nil {
		t.Fatalf("NewIntake() error = %v, want nil", err)
	}

	if got := contract.ToSidecar(intake, "019fda81-83cf-72d1-bd4a-f55b6715f8af"); got.Association != nil {
		t.Errorf("Association = %+v, want it omitted", got.Association)
	}
}

// The schema's dependentRequired states this, and the generated decoder does
// not enforce it — go-jsonschema emits required-property checks and nothing
// else. The invariant therefore has to live in the mapping, and this fixture is
// what proves it still does.
func TestFromSidecarRejectsADateWithNoEvidence(t *testing.T) {
	sidecar, err := decodeFixture(t, "invalid-date-without-evidence.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}

	if _, _, err := contract.FromSidecar(sidecar, storedAt); !errors.Is(err, domain.ErrDateWithoutSource) {
		t.Errorf("FromSidecar() error = %v, want ErrDateWithoutSource", err)
	}
}

func TestDecodeRejectsAMissingContentHash(t *testing.T) {
	if _, err := decodeFixture(t, "invalid-missing-content-hash.json"); err == nil {
		t.Error("decode error = nil, want the generated decoder to refuse a sidecar with no content hash")
	}
}

func TestFromSidecarRejectsAnUnknownSchemaVersion(t *testing.T) {
	sidecar, err := decodeFixture(t, "teams-transcript.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	sidecar.SchemaVersion = 2

	if _, _, err := contract.FromSidecar(sidecar, storedAt); err == nil {
		t.Error("FromSidecar() error = nil, want a refusal to guess at a future sidecar")
	}
}

// compare reports the first field that differs, so a failure names what broke
// rather than dumping two structs.
func compare(got, want domain.Intake) string {
	switch {
	case got.ID != want.ID:
		return "ID"
	case got.Source != want.Source:
		return "Source"
	case got.Artifact != want.Artifact:
		return "Artifact"
	case got.Association.PairKey != want.Association.PairKey:
		return "Association.PairKey"
	case got.Association.OccurrenceKey != want.Association.OccurrenceKey:
		return "Association.OccurrenceKey"
	case got.Association.SeriesKey != want.Association.SeriesKey:
		return "Association.SeriesKey"
	case got.Association.OccurredAtSource != want.Association.OccurredAtSource:
		return "Association.OccurredAtSource"
	case got.Association.OccurredAtPrecision != want.Association.OccurredAtPrecision:
		return "Association.OccurredAtPrecision"
	case got.Association.Title != want.Association.Title:
		return "Association.Title"
	case got.Association.SourceURL != want.Association.SourceURL:
		return "Association.SourceURL"
	case got.Association.Summary != want.Association.Summary:
		return "Association.Summary"
	case !bytes.Equal(got.Association.Citation, want.Association.Citation):
		return "Association.Citation"
	case !got.Association.AddedAt.Equal(want.Association.AddedAt):
		return "Association.AddedAt"
	case len(got.Association.Speakers) != len(want.Association.Speakers):
		return "Association.Speakers length"
	case len(got.Association.Participants) != len(want.Association.Participants):
		return "Association.Participants length"
	default:
		for i := range got.Association.Speakers {
			if got.Association.Speakers[i] != want.Association.Speakers[i] {
				return "Association.Speakers"
			}
		}
		for i := range got.Association.Participants {
			if got.Association.Participants[i] != want.Association.Participants[i] {
				return "Association.Participants"
			}
		}
		return ""
	}
}

// An agent session's intake sidecar, as a workstation held it before 2026-11-19
// over testdata/agentsession/claude-code: its locator is the session file.
func TestFromSidecarReadsAHeldAgentSession(t *testing.T) {
	sidecar, err := decodeFixture(t, "sessions-claude-code.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	intake, _, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}
	if intake.Source.Kind != domain.SourceKindSessions || intake.Artifact.Kind != "claude-code" {
		t.Errorf("intake = %+v, want a held session", intake)
	}
	roundTripped, _, err := contract.FromSidecar(contract.ToSidecar(intake, "01a0dc44-eb9e-77c7-b433-34aeae9c78de"), storedAt)
	if err != nil {
		t.Fatalf("FromSidecar(ToSidecar(...)) error = %v, want nil", err)
	}
	if diff := compare(roundTripped, intake); diff != "" {
		t.Errorf("round trip changed the intake: %s", diff)
	}
}

// A telemetry capture's intake sidecar, as the removed `cappy-corpus capture
// pull telemetry` wrote it, is no capture this build reads: the kind went
// with its code, and its held records are refused rather than misread.
func TestAHeldTelemetryCaptureIsRefused(t *testing.T) {
	if sidecar, err := decodeFixture(t, "telemetry-claude-code.json"); err == nil {
		if _, _, err := contract.FromSidecar(sidecar, storedAt); err == nil {
			t.Error("a telemetry capture's sidecar was read")
		}
	}
}

// A Jamie meeting's sidecar names its attendees by address, a participant
// Jamie gave none a name alone, and a round trip changes neither.
func TestFromSidecarReadsACapturedJamieMeeting(t *testing.T) {
	sidecar, err := decodeFixture(t, "jamie-meeting.json")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	intake, _, err := contract.FromSidecar(sidecar, storedAt)
	if err != nil {
		t.Fatalf("FromSidecar() error = %v, want nil", err)
	}
	if intake.Source.Kind != domain.SourceKindJamie || intake.Association.OccurrenceKey != intake.Source.Locator {
		t.Errorf("Intake = %+v, want a jamie meeting keyed by its locator", intake)
	}
	if !intake.MayRead("ada@partner.example", slackid.Directory{}) || intake.MayRead("Guest Without Address", slackid.Directory{}) {
		t.Errorf("Readers() = %v, want the addresses and no name", intake.Readers(slackid.Directory{}))
	}
	roundTripped, _, err := contract.FromSidecar(contract.ToSidecar(intake, "01a0f3c4-29f1-7a88-b0c4-1d5e3f7a9c26"), storedAt)
	if err != nil {
		t.Fatalf("FromSidecar(ToSidecar(...)) error = %v, want nil", err)
	}
	if diff := compare(roundTripped, intake); diff != "" {
		t.Errorf("round trip changed the intake: %s", diff)
	}
}
