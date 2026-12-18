package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// The whole of what publication is: a note per meeting, rendered from the
// document already in custody, with nothing fetched and nothing stored.
func TestRepublishWritesANotePerStoredMeeting(t *testing.T) {
	documents := newDocuments()
	storedDocument(t, documents, assembled(t, capture(hex64("aa"))))
	storedDocument(t, documents, assembled(t, capture(hex64("bb"), func(c *domain.Capture) {
		c.OccurredAt = c.OccurredAt.AddDate(0, 0, 1)
	})))
	notes := &fakePublisher{}

	summary, err := app.NewRepublisher(documents, noOverrides{}, notes).Republish(context.Background())
	if err != nil {
		t.Fatalf("Republish() error = %v", err)
	}

	if summary.Documents != 2 || len(summary.Assembled) != 2 {
		t.Errorf("summary = %+v, want two documents and two meetings", summary)
	}
	if len(summary.Published()) != 2 {
		t.Errorf("Published() = %v, want both notes", summary.Published())
	}
	if summary.Outcomes()[domain.OutcomePublished] != 2 {
		t.Errorf("Outcomes() = %v, want two published", summary.Outcomes())
	}
}

// The note carries the document's hash, and the hash it carries has to be the
// one the vault can be handed back to the store with. A publication that
// rendered the meeting but named some other document would put a note in the
// vault citing something nobody can look up.
func TestRepublishNamesTheDocumentEachNoteWasRenderedFrom(t *testing.T) {
	documents := newDocuments()
	stored := storedDocument(t, documents, assembled(t, capture(hex64("aa"))))
	notes := &fakePublisher{}

	summary, err := app.NewRepublisher(documents, noOverrides{}, notes).Republish(context.Background())
	if err != nil {
		t.Fatalf("Republish() error = %v", err)
	}

	if len(notes.hashes) != 1 || notes.hashes[0] != stored {
		t.Errorf("published from %v, want %s", notes.hashes, stored)
	}
	if summary.Assembled[0].Document != stored {
		t.Errorf("Assembled[0].Document = %s, want %s", summary.Assembled[0].Document, stored)
	}
}

// The reason this goes through domain.Index rather than over the raw list. The
// store keeps every assembly, so publishing all of them would write the note
// for a meeting from a version a later assembly replaced — here, the one with
// no transcript in it — and which of the two won would come down to store order.
func TestRepublishSkipsTheAssemblyALaterOneReplaced(t *testing.T) {
	documents := newDocuments()
	recordingOnly := capture(hex64("aa"), func(c *domain.Capture) {
		c.Kind, c.MediaType, c.PairKey = domain.KindRecording, "video/mp4", "pair-1"
	})
	transcript := capture(hex64("bb"), func(c *domain.Capture) { c.PairKey = "pair-1" })

	storedDocument(t, documents, assembled(t, recordingOnly))
	current := storedDocument(t, documents, assembled(t, recordingOnly, transcript))
	notes := &fakePublisher{}

	summary, err := app.NewRepublisher(documents, noOverrides{}, notes).Republish(context.Background())
	if err != nil {
		t.Fatalf("Republish() error = %v", err)
	}

	if summary.Documents != 2 || len(summary.Assembled) != 1 {
		t.Errorf("summary = %+v, want two documents and one meeting", summary)
	}
	if len(notes.hashes) != 1 || notes.hashes[0] != current {
		t.Errorf("published from %v, want only %s", notes.hashes, current)
	}
}

// A document that reads and does not decode is the document's own problem and
// is reported as one. The pass continues: one unreadable document is not a
// reason for every other meeting to go unpublished.
func TestRepublishNamesTheDocumentsItCouldNotRead(t *testing.T) {
	documents := newDocuments()
	storedDocument(t, documents, assembled(t, capture(hex64("aa"))))
	bad := documents.put([]byte(`{"schemaVersion":99}`))
	notes := &fakePublisher{}

	summary, err := app.NewRepublisher(documents, noOverrides{}, notes).Republish(context.Background())
	if err != nil {
		t.Fatalf("Republish() error = %v, want the readable document published anyway", err)
	}

	if len(summary.Assembled) != 1 {
		t.Errorf("Assembled = %+v, want the one readable document", summary.Assembled)
	}
	if len(summary.Unreadable) != 1 || summary.Unreadable[0].Hash != bad {
		t.Fatalf("Unreadable = %+v, want %s", summary.Unreadable, bad)
	}
	if summary.Unreadable[0].Reason == "" {
		t.Error("Unreadable[0].Reason is empty, and the reason is the whole report")
	}
}

// A read that fails is the store failing, and the pass stops. A vault missing
// notes because a bucket refused a request would otherwise look exactly like a
// vault of a store that does not hold them.
func TestRepublishStopsWhenTheStoreCannotBeRead(t *testing.T) {
	documents := newDocuments()
	storedDocument(t, documents, assembled(t, capture(hex64("aa"))))
	documents.readErr = errors.New("bucket unavailable")

	if _, err := app.NewRepublisher(documents, noOverrides{}, &fakePublisher{}).Republish(context.Background()); err == nil {
		t.Fatal("Republish() error = nil, want the store's failure")
	}
}

// A meeting with no date has nowhere to be filed, and the projection is where
// that gate lives. It is reported rather than dropped: a quarantined meeting
// that produced no note and no line is indistinguishable from one cappy never
// held.
func TestRepublishReportsAQuarantinedMeeting(t *testing.T) {
	documents := newDocuments()
	storedDocument(t, documents, assembled(t, capture(hex64("aa"), func(c *domain.Capture) {
		c.OccurredAt, c.OccurredAtSource = time.Time{}, ""
	})))
	notes := &fakePublisher{}

	summary, err := app.NewRepublisher(documents, noOverrides{}, notes).Republish(context.Background())
	if err != nil {
		t.Fatalf("Republish() error = %v", err)
	}

	if summary.Outcomes()[domain.OutcomeQuarantined] != 1 {
		t.Errorf("Outcomes() = %v, want one quarantined", summary.Outcomes())
	}
	if len(summary.Published()) != 0 {
		t.Errorf("Published() = %v, want no note for a meeting with no date", summary.Published())
	}
}

func TestRepublishStopsOnACancelledContext(t *testing.T) {
	documents := newDocuments()
	storedDocument(t, documents, assembled(t, capture(hex64("aa"))))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := app.NewRepublisher(documents, noOverrides{}, &fakePublisher{}).Republish(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Republish() error = %v, want context.Canceled", err)
	}
}
