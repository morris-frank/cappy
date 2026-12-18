package domain_test

import (
	"slices"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
)

func capture(key string, opts ...func(*domain.Intake)) domain.StoredCapture {
	intake := domain.Intake{
		ID:         domain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715f8ae"),
		Source:     domain.Source{Kind: domain.SourceKindSlack, Locator: "slack/channels/C0TRIALS/messages/" + key},
		CapturedAt: time.Date(2026, 8, 4, 10, 0, 0, 0, time.UTC),
		Artifact: domain.CapturedArtifact{
			Ref: artifact.Ref{Kind: "message", Location: "/data/intake/slack/" + key, ContentHash: "sha256:abc", MediaType: "application/json"},
		},
		Association: domain.Association{
			SeriesKey:           "C0TRIALS",
			OccurredAt:          time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC),
			OccurredAtSource:    domain.DateSourceProvided,
			OccurredAtPrecision: domain.DatePrecisionDateTime,
			Participants:        []domain.Participant{{DisplayName: "Ada Lovelace", Handle: "ada"}},
		},
	}
	for _, opt := range opts {
		opt(&intake)
	}
	return domain.StoredCapture{Key: key, Intake: intake}
}

// Newest first, which is how a conversation corpus is read.
func TestCorpusOrdersNewestFirst(t *testing.T) {
	older := capture("older")
	newer := capture("newer", func(i *domain.Intake) {
		i.Association.OccurredAt = i.Association.OccurredAt.Add(time.Hour)
	})

	rows := domain.Corpus([]domain.StoredCapture{older, newer})
	if len(rows) != 2 || rows[0].Key != "newer" {
		t.Fatalf("order = %v, want the later capture first", []string{rows[0].Key, rows[1].Key})
	}
}

// A capture the source stated no instant for is ordered on when cappy took
// custody, which is the only instant left.
func TestACaptureWithNoStatedInstantIsOrderedOnCustody(t *testing.T) {
	undated := capture("undated", func(i *domain.Intake) {
		i.Association.OccurredAt = time.Time{}
		i.Association.OccurredAtSource = ""
		i.Association.OccurredAtPrecision = ""
		i.CapturedAt = time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	})

	rows := domain.Corpus([]domain.StoredCapture{capture("dated"), undated})
	if rows[0].Key != "undated" {
		t.Errorf("order = %q first, want the capture custody dates later", rows[0].Key)
	}
	// And it says so by carrying no date, rather than passing custody off as
	// the moment it happened.
	if got := rows[0].Label; got != "slack/channels/C0TRIALS/messages/undated" {
		t.Errorf("label = %q, want the locator alone", got)
	}
}

// A message has no title and never will, so the locator stands in — cappy does
// not invent one from the bytes.
func TestLabelFallsBackToTheLocatorRatherThanInventingATitle(t *testing.T) {
	rows := domain.Corpus([]domain.StoredCapture{capture("one")})
	if got, want := rows[0].Label, "2026-08-04 09:30 slack/channels/C0TRIALS/messages/one"; got != want {
		t.Errorf("Label() = %q, want %q", got, want)
	}

	titled := domain.Corpus([]domain.StoredCapture{capture("two", func(i *domain.Intake) {
		i.Association.Title = "Trial  review"
	})})
	if got, want := titled[0].Label, "2026-08-04 09:30 Trial review"; got != want {
		t.Errorf("Label() = %q, want %q", got, want)
	}
}

// Which captures are a conversation is the corpus's own rule, and the meeting
// kinds are deliberately not in it: they are assembled into documents another
// browser already reads.
func TestConversationKindsAreTheOnesNothingElseProjects(t *testing.T) {
	kinds := map[domain.SourceKind]bool{}
	for _, kind := range domain.ConversationKinds() {
		kinds[kind] = true
	}
	for _, want := range []domain.SourceKind{domain.SourceKindHubSpot, domain.SourceKindSlack} {
		if !kinds[want] {
			t.Errorf("ConversationKinds() omits %q", want)
		}
	}
	for _, unwanted := range []domain.SourceKind{domain.SourceKindTeams, domain.SourceKindOneDrive, domain.SourceKindLocalFile} {
		if kinds[unwanted] {
			t.Errorf("ConversationKinds() holds %q, which is assembled into a meeting", unwanted)
		}
	}
}

// Every kind cappy captures is read by exactly one projection, so a new kind
// fails here until somebody says which. Meetings read Teams and OneDrive as
// assembled meetings, and the session projector agent sessions; a local file
// a meeting cites is the meeting's too, which the documents
// projection leaves out (intake/app's test).
func TestEveryKindHasOneProjection(t *testing.T) {
	elsewhere := map[domain.SourceKind]string{
		domain.SourceKindTeams:    "meetings",
		domain.SourceKindOneDrive: "meetings",
		domain.SourceKindJamie:    "meetings",
	}
	tabs := map[domain.SourceKind][]string{}
	for _, kind := range domain.ConversationKinds() {
		tabs[kind] = append(tabs[kind], "conversations")
	}
	for _, kind := range domain.DocumentKinds() {
		tabs[kind] = append(tabs[kind], "documents")
	}
	for kind, tab := range elsewhere {
		tabs[kind] = append(tabs[kind], tab)
	}
	for _, kind := range domain.SourceKinds() {
		if len(tabs[kind]) != 1 {
			t.Errorf("%q is shown by %v, want exactly one tab", kind, tabs[kind])
		}
	}
}

// A document is found by when cappy took it, not by a date its source stated.
func TestDocumentsAreNewestCustodyFirst(t *testing.T) {
	older := capture("older", func(i *domain.Intake) {
		i.CapturedAt = time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
		i.Association.OccurredAt = time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	})
	newer := capture("newer", func(i *domain.Intake) {
		i.CapturedAt = time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC)
		i.Association.OccurredAt = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	})
	rows := domain.Documents([]domain.StoredCapture{older, newer})
	if rows[0].Key != "newer" || rows[1].Key != "older" {
		t.Errorf("order = %s, %s; want newer, older", rows[0].Key, rows[1].Key)
	}
}

// The hosted sweep captures feeds and literature, a desk uploads its
// agent sessions, and fetch, search and serve walk only what SourceKinds
// lists, so each must be in it to leave the bucket.
func TestSourceKindsHoldsTheHostedAndPublicKinds(t *testing.T) {
	for _, kind := range []domain.SourceKind{domain.SourceKindFeed, domain.SourceKindLiterature, domain.SourceKindSessions} {
		if !slices.Contains(domain.SourceKinds(), kind) {
			t.Errorf("SourceKinds() = %v, lacks %s", domain.SourceKinds(), kind)
		}
	}
}

// A copy onto a workstation takes every source serve gives the reader,
// private ones included, unless [fetch] sources narrows it; narrowing to a
// name that is no source is refused.
func TestACopyTakesEverySourceUnlessNarrowed(t *testing.T) {
	on, err := domain.CopiedSources(nil)
	if err != nil || !slices.Equal(on, domain.SourceKinds()) {
		t.Errorf("unnarrowed: on = %v, err = %v, want every source", on, err)
	}
	if on, err := domain.CopiedSources([]string{"hubspot", "teams"}); err != nil || !slices.Equal(on, []domain.SourceKind{domain.SourceKindTeams, domain.SourceKindHubSpot}) {
		t.Errorf("narrowed to hubspot and teams: on = %v, err = %v", on, err)
	}
	// telemetry is a source cappy no longer has, not one it forgives.
	for _, name := range []string{"fireflies", "telemetry"} {
		if _, err := domain.CopiedSources([]string{name}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
