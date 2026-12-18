package app_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

type fakeStore struct {
	stored map[string][]byte
	puts   int
}

func newStore() *fakeStore { return &fakeStore{stored: map[string][]byte{}} }

func (f *fakeStore) Put(_ context.Context, document []byte) (string, bool, error) {
	f.puts++
	// Content-addressed like the real store, so "the same meeting twice writes
	// one document" is a property of the bytes here too and not of the fake.
	sum := sha256.Sum256(document)
	hash := "sha256:" + hex.EncodeToString(sum[:])
	if _, ok := f.stored[hash]; ok {
		return hash, false, nil
	}
	f.stored[hash] = document
	return hash, true, nil
}

// noOverrides is a store an operator has corrected nothing in, which is what
// every test here but the override ones is about.
type noOverrides struct{}

func (noOverrides) List(context.Context) ([]domain.Override, error) { return nil, nil }

// failingOverrides is a store that cannot be read. It is not an empty store,
// and the difference is the point: a refresh that assembled anyway would
// publish notes that silently un-do the operator's corrections.
type failingOverrides struct{ err error }

func (f failingOverrides) List(context.Context) ([]domain.Override, error) { return nil, f.err }

// noCustody holds nothing but what a pass hands it.
type noCustody struct{}

func (noCustody) Held(context.Context) ([]domain.Capture, error) { return nil, nil }
func (noCustody) Words(context.Context, domain.Capture) ([]domain.Utterance, error) {
	return nil, nil
}

type fakePublisher struct {
	published []string
	order     []string
	hashes    []string
	err       error
}

func (f *fakePublisher) Publish(_ context.Context, meeting domain.Meeting, documentHash string, _ []string) (domain.PublishOutcome, string, []string, error) {
	if f.err != nil {
		return "", "", nil, f.err
	}
	f.hashes = append(f.hashes, documentHash)
	if meeting.Quarantined() {
		f.order = append(f.order, "quarantined")
		return domain.OutcomeQuarantined, "", nil, nil
	}
	path := "/vault/meetings/" + meeting.Date + ".md"
	f.published = append(f.published, path)
	f.order = append(f.order, "published")
	return domain.OutcomePublished, path, nil, nil
}

func capture(hash string, opts ...func(*domain.Capture)) domain.Capture {
	c := domain.Capture{
		IntakeID:            "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		SourceKind:          "teams",
		Kind:                domain.KindTranscript,
		ContentHash:         "sha256:" + hash,
		MediaType:           "text/vtt",
		OccurredAt:          time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC),
		OccurredAtSource:    domain.DateSourceProvided,
		OccurredAtPrecision: domain.DatePrecisionDateTime,
		Title:               "Soil trial interpretation",
	}
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

func TestAssembleWritesADocumentAndANotePerMeeting(t *testing.T) {
	store, notes := newStore(), &fakePublisher{}

	summary, err := app.New(store, notes, noOverrides{}, noCustody{}, time.UTC).Assemble(context.Background(), []domain.Capture{
		capture("aa"),
		capture("bb", func(c *domain.Capture) {
			c.OccurredAt = time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
		}),
	})
	if err != nil {
		t.Fatalf("Assemble() error = %v, want nil", err)
	}

	if summary.Meetings() != 2 || documented(summary) != 2 {
		t.Errorf("summary = %+v, want two meetings and two documents", summary)
	}
	if len(summary.Published()) != 2 {
		t.Errorf("Published = %v, want two notes", summary.Published())
	}
	if summary.Outcomes()[domain.OutcomePublished] != 2 {
		t.Errorf("Outcomes = %v, want two published", summary.Outcomes())
	}
}

// A count says how many; a row says which. The one-off archive import writes a
// review sheet naming, per upstream record, the document that now holds it and
// the note it published — and neither of those is recoverable from a tally.
func TestAssembleReportsWhereEachMeetingLanded(t *testing.T) {
	store, notes := newStore(), &fakePublisher{}

	summary, err := app.New(store, notes, noOverrides{}, noCustody{}, time.UTC).Assemble(context.Background(),
		[]domain.Capture{capture("aa")})
	if err != nil {
		t.Fatalf("Assemble() error = %v, want nil", err)
	}

	if len(summary.Assembled) != 1 {
		t.Fatalf("rows = %d, want one per meeting", len(summary.Assembled))
	}
	row := summary.Assembled[0]
	if _, ok := store.stored[row.Document]; !ok {
		t.Errorf("row names document %q, which the store does not hold", row.Document)
	}
	if !row.Created {
		t.Error("Created = false on the run that wrote the document")
	}
	if row.Outcome != domain.OutcomePublished || row.Path == "" {
		t.Errorf("Outcome/Path = %q/%q, want the published note's path", row.Outcome, row.Path)
	}
	// The captures are what a caller recognizes the meeting by: nothing else
	// ties a row back to the record it was assembled from.
	if len(row.Meeting.Parts) != 1 || row.Meeting.Parts[0].ContentHash != "sha256:aa" {
		t.Errorf("Meeting.Parts = %+v, want the capture that made it", row.Meeting.Parts)
	}
}

// The note carries the document's hash, so a note published before its document
// exists points at nothing — and the note is what a human finds, which makes it
// the worse of the two to have dangling.
func TestAssembleWritesTheDocumentBeforeTheNote(t *testing.T) {
	store, notes := newStore(), &fakePublisher{}

	if _, err := app.New(store, notes, noOverrides{}, noCustody{}, time.UTC).Assemble(context.Background(), []domain.Capture{capture("aa")}); err != nil {
		t.Fatalf("Assemble() error = %v, want nil", err)
	}

	if store.puts != 1 {
		t.Fatalf("store.puts = %d, want 1", store.puts)
	}
	if len(notes.hashes) != 1 || notes.hashes[0] == "" {
		t.Errorf("the note was published with hash %v, want the stored document's", notes.hashes)
	}
	if _, ok := store.stored[notes.hashes[0]]; !ok {
		t.Errorf("the note points at %q, which the store does not hold", notes.hashes[0])
	}
}

// A quarantined meeting still gets a canonical document — the bytes were
// captured and the meeting is real. Only its note is withheld, which is what
// makes the date gate a gate rather than a discard.
func TestAssembleDocumentsAQuarantinedMeetingButPublishesNoNote(t *testing.T) {
	store, notes := newStore(), &fakePublisher{}

	summary, err := app.New(store, notes, noOverrides{}, noCustody{}, time.UTC).Assemble(context.Background(),
		[]domain.Capture{capture("aa", func(c *domain.Capture) { c.OccurredAt = time.Time{} })})
	if err != nil {
		t.Fatalf("Assemble() error = %v, want nil", err)
	}

	if documented(summary) != 1 {
		t.Errorf("Documents = %d, want the meeting documented anyway", documented(summary))
	}
	if len(summary.Published()) != 0 {
		t.Errorf("Published = %v, want no note for a dateless meeting", summary.Published())
	}
	if summary.Outcomes()[domain.OutcomeQuarantined] != 1 {
		t.Errorf("Outcomes = %v, want the quarantine counted rather than silently skipped", summary.Outcomes())
	}
}

// documented is how many canonical documents a run actually wrote.
func documented(s app.Summary) int {
	written := 0
	for _, row := range s.Assembled {
		if row.Created {
			written++
		}
	}
	return written
}

// The whole point of the daily refresh: assembling the same captures twice
// writes one document and reports the second run as having written nothing.
func TestAssembleTwiceWritesOneDocument(t *testing.T) {
	store := newStore()
	captures := []domain.Capture{capture("aa")}

	assembler := app.New(store, &fakePublisher{}, noOverrides{}, noCustody{}, time.UTC)
	if _, err := assembler.Assemble(context.Background(), captures); err != nil {
		t.Fatalf("first Assemble() error = %v, want nil", err)
	}
	second, err := assembler.Assemble(context.Background(), captures)
	if err != nil {
		t.Fatalf("second Assemble() error = %v, want nil", err)
	}

	if documented(second) != 0 {
		t.Errorf("Documents = %d on the second run, want 0", documented(second))
	}
	if len(store.stored) != 1 {
		t.Errorf("store holds %d documents, want 1", len(store.stored))
	}
}

// The document is the canonical record and the note is a projection of it, so
// what the store holds has to be the schema's own shape.
func TestAssembleStoresTheCanonicalDocument(t *testing.T) {
	store := newStore()

	if _, err := app.New(store, &fakePublisher{}, noOverrides{}, noCustody{}, time.UTC).Assemble(context.Background(),
		[]domain.Capture{capture("aa", func(c *domain.Capture) {
			c.Utterances = []domain.Utterance{{Speaker: "Mara Fraser", Text: "The block responded.", End: 4 * time.Second}}
		})}); err != nil {
		t.Fatalf("Assemble() error = %v, want nil", err)
	}

	var document map[string]any
	for _, raw := range store.stored {
		if err := json.Unmarshal(raw, &document); err != nil {
			t.Fatalf("stored document does not decode: %v", err)
		}
	}

	if document["schemaVersion"] != float64(2) {
		t.Errorf("schemaVersion = %v, want 2", document["schemaVersion"])
	}
	if document["date"] != "2026-08-04" {
		t.Errorf("date = %v, want 2026-08-04", document["date"])
	}
	utterances, _ := document["utterances"].([]any)
	if len(utterances) != 1 {
		t.Errorf("utterances = %v, want the transcript embedded, not referenced", document["utterances"])
	}
}

func TestAssembleStopsOnAPublishFailure(t *testing.T) {
	notes := &fakePublisher{err: errors.New("vault is read-only")}

	_, err := app.New(newStore(), notes, noOverrides{}, noCustody{}, time.UTC).Assemble(context.Background(), []domain.Capture{capture("aa")})
	if err == nil {
		t.Error("Assemble() error = nil, want the publish failure surfaced")
	}
}

func TestAssembleHonoursACanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := app.New(newStore(), &fakePublisher{}, noOverrides{}, noCustody{}, time.UTC).Assemble(ctx, []domain.Capture{capture("aa")})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Assemble() error = %v, want context.Canceled", err)
	}
}

// An unreadable override store fails the refresh before anything is written.
// Assembling as though the operator had corrected nothing would republish every
// meeting they had corrected, silently and with a note to match — the same rule
// the status board obeys: a source that was not consulted is not a source that
// found nothing.
func TestAssembleStopsWhenTheOverrideStoreCannotBeRead(t *testing.T) {
	store, notes := newStore(), &fakePublisher{}
	unreadable := errors.New("bucket returned 503")

	_, err := app.New(store, notes, failingOverrides{err: unreadable}, noCustody{}, time.UTC).
		Assemble(context.Background(), []domain.Capture{capture("aa")})

	if !errors.Is(err, unreadable) {
		t.Fatalf("Assemble() error = %v, want the store's own failure", err)
	}
	if store.puts != 0 {
		t.Errorf("wrote %d documents, want none before the overrides are known", store.puts)
	}
	if len(notes.order) != 0 {
		t.Errorf("published %v, want nothing", notes.order)
	}
}

// A note left beside the one a meeting was published to is reported as its own
// outcome and named, so publish's --json envelope carries both.
func TestADuplicateNoteIsCountedAndNamed(t *testing.T) {
	summary := app.Summary{Assembled: []app.Assembled{
		{Outcome: domain.OutcomeUpdated, Path: "/vault/a.md", Duplicates: []string{"/vault/a 0c4265bb.md"}},
		{Outcome: domain.OutcomeUnchanged, Path: "/vault/b.md"},
	}}

	if got := summary.Outcomes()[domain.OutcomeDuplicate]; got != 1 {
		t.Errorf("Outcomes() = %v, want one duplicate", summary.Outcomes())
	}
	if got := summary.Duplicates(); len(got) != 1 || got[0] != "/vault/a 0c4265bb.md" {
		t.Errorf("Duplicates() = %v, want the suffixed note", got)
	}
}

// failingCustody cannot answer the question it is asked: held is its failure
// to list, words its failure to read a transcript it did list.
type failingCustody struct {
	held  []domain.Capture
	list  error
	words error
}

func (f failingCustody) Held(context.Context) ([]domain.Capture, error) { return f.held, f.list }
func (f failingCustody) Words(context.Context, domain.Capture) ([]domain.Utterance, error) {
	return nil, f.words
}

// unlistable is a document store whose listing fails.
type unlistable struct{ err error }

func (u unlistable) List(context.Context) ([]string, error)     { return nil, u.err }
func (unlistable) Read(context.Context, string) ([]byte, error) { return nil, nil }

// unwritable is a document store that refuses every write.
type unwritable struct{ err error }

func (u unwritable) Put(context.Context, []byte) (string, bool, error) { return "", false, u.err }

// Every source Assemble reads, and the store it writes, stops the pass with its
// own failure and publishes nothing: a source not consulted is not one that
// found nothing.
func TestAssembleStopsWhenASourceOrTheStoreFails(t *testing.T) {
	cause := errors.New("bucket returned 503")
	held := capture("bb", func(c *domain.Capture) { c.IntakeID = "019fda81-83cf-72d1-bd4a-f55b6715f8af" })
	for _, tt := range []struct {
		name      string
		documents app.DocumentStore
		custody   app.Custody
		stored    app.DocumentReader
	}{
		{"custody", newStore(), failingCustody{list: cause}, nil},
		{"stored documents", newStore(), noCustody{}, unlistable{err: cause}},
		{"held transcript", newStore(), failingCustody{held: []domain.Capture{held}, words: cause}, readBack{newStore()}},
		{"document store", unwritable{err: cause}, noCustody{}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			notes := &fakePublisher{}
			assembler := app.New(tt.documents, notes, noOverrides{}, tt.custody, time.UTC)
			if tt.stored != nil {
				assembler = assembler.Recovering(tt.stored)
			}

			_, err := assembler.Assemble(context.Background(), []domain.Capture{capture("aa")})

			if !errors.Is(err, cause) {
				t.Fatalf("Assemble() error = %v, want the failure surfaced", err)
			}
			if len(notes.order) != 0 {
				t.Errorf("published %v, want nothing", notes.order)
			}
		})
	}
}
