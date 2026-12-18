package app_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/contract"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// fakeDocuments is a document store that can be read back, which the assembly
// fake cannot: it holds bytes under their own hash and hands them out again.
type fakeDocuments struct {
	stored  map[string][]byte
	readErr error
	reads   int
}

func newDocuments() *fakeDocuments { return &fakeDocuments{stored: map[string][]byte{}} }

func (f *fakeDocuments) put(document []byte) string {
	sum := sha256.Sum256(document)
	hash := "sha256:" + hex.EncodeToString(sum[:])
	f.stored[hash] = document
	return hash
}

func (f *fakeDocuments) List(context.Context) ([]string, error) {
	hashes := make([]string, 0, len(f.stored))
	for hash := range f.stored {
		hashes = append(hashes, hash)
	}
	sort.Strings(hashes)
	return hashes, nil
}

func (f *fakeDocuments) Read(_ context.Context, hash string) ([]byte, error) {
	f.reads++
	if f.readErr != nil {
		return nil, f.readErr
	}
	return f.stored[hash], nil
}

// hex64 renders a short label as the 64 hex characters a content hash is, so a
// document written by these tests is one the reader will accept.
func hex64(label string) string { return strings.Repeat(label, 64/len(label)) }

// assembled runs the real assembly, so a test document is one cappy could have
// written rather than one hand-built to suit the reader.
func assembled(t *testing.T, captures ...domain.Capture) domain.Meeting {
	t.Helper()
	meetings := domain.Assemble(captures, nil, time.UTC)
	if len(meetings) != 1 {
		t.Fatalf("assembled %d meetings, want exactly one", len(meetings))
	}
	return meetings[0]
}

func storedDocument(t *testing.T, documents *fakeDocuments, meeting domain.Meeting) string {
	t.Helper()
	document, err := json.Marshal(contract.ToDocument(meeting))
	if err != nil {
		t.Fatalf("marshal document: %v", err)
	}
	return documents.put(document)
}

func TestProjectYieldsARowPerMeeting(t *testing.T) {
	documents := newDocuments()
	storedDocument(t, documents, assembled(t, capture(hex64("aa"))))
	storedDocument(t, documents, assembled(t, capture(hex64("bb"), func(c *domain.Capture) {
		c.OccurredAt = c.OccurredAt.AddDate(0, 0, 1)
	})))

	projection, err := app.NewProjector(documents, noOverrides{}).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}

	if projection.Documents != 2 || len(projection.Rows) != 2 {
		t.Errorf("projection = %d rows from %d documents, want two of each", len(projection.Rows), projection.Documents)
	}
	for _, row := range projection.Rows {
		if row.Meeting.Status() != domain.StatusReady {
			t.Errorf("%s is %s, want ready", row.MeetingHash, row.Meeting.Status())
		}
	}
}

func TestProjectStopsOnACancelledContext(t *testing.T) {
	documents := newDocuments()
	storedDocument(t, documents, assembled(t, capture(hex64("aa"))))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := app.NewProjector(documents, noOverrides{}).Project(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Project() error = %v, want context.Canceled", err)
	}
}

// One meeting, assembled twice, is one row — and the count says which document
// went missing and why.
func TestProjectLeavesOutTheAssemblyALaterOneReplaced(t *testing.T) {
	documents := newDocuments()
	recordingOnly := capture(hex64("aa"), func(c *domain.Capture) {
		c.Kind, c.MediaType, c.PairKey = domain.KindRecording, "video/mp4", "pair-1"
	})
	transcript := capture(hex64("bb"), func(c *domain.Capture) { c.PairKey = "pair-1" })

	storedDocument(t, documents, assembled(t, recordingOnly))
	current := storedDocument(t, documents, assembled(t, recordingOnly, transcript))

	projection, err := app.NewProjector(documents, noOverrides{}).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}

	if projection.Documents != 2 || len(projection.Rows) != 1 || projection.Rows[0].MeetingHash != current {
		t.Errorf("projection = %+v, want two documents and the one row %s", projection, current)
	}
}

// An operator prefers a transcript, then withdraws it, and the meeting is
// assembled again. The store holds both documents, and the projection shows the
// rebuilt one: the withdrawn prefer no longer makes the first the current one.
func TestProjectShowsTheMeetingRebuiltAfterAPreferIsWithdrawn(t *testing.T) {
	ctx := context.Background()
	call := func(c *domain.Capture) { c.OccurrenceKey = "call-1" }
	captures := []domain.Capture{capture(hex64("aa"), call), capture(hex64("bb"), call)}
	ledger := &memoryLedger{}
	overrides := app.NewOverrides(ledger)
	at := time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)

	prefer, err := overrides.Assert(ctx, app.Assertion{
		Kind: domain.OverridePrefer, Anchors: []string{"sha256:" + hex64("bb")},
		Reason: "the second transcript is the cleaner one", RunID: "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
	}, at)
	if err != nil {
		t.Fatalf("Assert(prefer) error = %v", err)
	}
	documents := newDocuments()
	held, _ := ledger.List(ctx)
	stale := storedDocument(t, documents, domain.Assemble(captures, held, time.UTC)[0])

	if _, err := overrides.Assert(ctx, app.Assertion{
		Kind: domain.OverrideWithdraw, Revokes: prefer.Override.Hash,
		Reason: "preferred the wrong one", RunID: "019fda81-83cf-72d1-bd4a-f55b6715f8af",
	}, at.Add(time.Hour)); err != nil {
		t.Fatalf("Assert(withdraw) error = %v", err)
	}
	held, _ = ledger.List(ctx)
	rebuilt := storedDocument(t, documents, domain.Assemble(captures, held, time.UTC)[0])

	projection, err := app.NewProjector(documents, ledger).Project(ctx)
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}

	if len(projection.Rows) != 1 || projection.Rows[0].MeetingHash != rebuilt {
		t.Errorf("rows = %+v, want only the rebuilt %s, not %s", projection.Rows, rebuilt, stale)
	}
}

// An override store that cannot be read is not one with nothing withdrawn: a
// projection built anyway could show an assembly the operator took back.
func TestProjectStopsWhenTheOverridesCannotBeRead(t *testing.T) {
	documents := newDocuments()
	storedDocument(t, documents, assembled(t, capture(hex64("aa"))))

	if _, err := app.NewProjector(documents, failingOverrides{errors.New("unreadable")}).Project(context.Background()); err == nil {
		t.Error("Project() error = nil, want the override read failure")
	}
}
