package app_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// sidecar is the part of an intake sidecar assembly reads, decoded here rather
// than through intake's types, which this context may not import.
type sidecar struct {
	IntakeID string `json:"intakeId"`
	Source   struct {
		Kind string `json:"kind"`
	} `json:"source"`
	Artifact struct {
		ContentHash string `json:"contentHash"`
		Kind        string `json:"kind"`
		MediaType   string `json:"mediaType"`
	} `json:"artifact"`
	Association struct {
		PairKey             string    `json:"pairKey"`
		OccurrenceKey       string    `json:"occurrenceKey"`
		OccurredAt          time.Time `json:"occurredAt"`
		OccurredAtSource    string    `json:"occurredAtSource"`
		OccurredAtPrecision string    `json:"occurredAtPrecision"`
		Title               string    `json:"title"`
	} `json:"association"`
}

// realCapture reads one sidecar copied from custody: the three captures of
// "2026-09-22 Ada x Ben x Cy", the meeting the vault showed merged at
// 09:44 on the 23rd and split again at 11:05. The Teams keys are stand-ins,
// equal wherever the real ones were, because the scan reads the real ones as
// credentials; the content hashes and dates are as custody holds them.
func realCapture(t *testing.T, name string) domain.Capture {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "meeting", "same-bytes", name+".intake.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s sidecar
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return domain.Capture{
		IntakeID:            s.IntakeID,
		SourceKind:          s.Source.Kind,
		Kind:                domain.Kind(s.Artifact.Kind),
		ContentHash:         s.Artifact.ContentHash,
		MediaType:           s.Artifact.MediaType,
		PairKey:             s.Association.PairKey,
		OccurrenceKey:       s.Association.OccurrenceKey,
		OccurredAt:          s.Association.OccurredAt,
		OccurredAtSource:    domain.DateSource(s.Association.OccurredAtSource),
		OccurredAtPrecision: domain.DatePrecision(s.Association.OccurredAtPrecision),
		Title:               s.Association.Title,
	}
}

// custody is what the store holds after the passes so far.
type custody struct{ held []domain.Capture }

func (c *custody) Held(context.Context) ([]domain.Capture, error) { return c.held, nil }
func (c *custody) Words(context.Context, domain.Capture) ([]domain.Utterance, error) {
	return nil, nil
}

func (c *custody) take(captures []domain.Capture) {
	c.held = append(c.held, captures...)
}

// The regression. Teams writes a meeting's recording into the organiser's
// OneDrive, so the Teams recording and the drive copy share a sha256, and the
// Teams recording shares its keys with the transcript. Once all three are held,
// every pass assembles them into one meeting — whichever order they arrived
// in, and whichever of them the pass itself fetched. Before custody was read,
// the 11:05 pass fetched the transcript and the drive copy without the Teams
// recording and published them as two meetings over the one note.
func TestASharedContentHashIsOneMeetingOnEveryPassRegardlessOfOrder(t *testing.T) {
	transcript := realCapture(t, "teams-transcript")
	teamsRecording := realCapture(t, "teams-recording")
	driveRecording := realCapture(t, "onedrive-recording")
	if teamsRecording.ContentHash != driveRecording.ContentHash {
		t.Fatal("the fixtures no longer share a content hash, so this test proves nothing")
	}

	all := []domain.Capture{transcript, teamsRecording, driveRecording}
	berlin, err := time.LoadLocation(domain.DefaultZone)
	if err != nil {
		t.Fatal(err)
	}

	for _, order := range permutations(len(all)) {
		held := &custody{}
		for _, i := range order {
			held.take([]domain.Capture{all[i]})
		}
		for _, fetched := range subsets(all) {
			summary, err := app.New(newStore(), &fakePublisher{}, noOverrides{}, held, berlin).
				Assemble(context.Background(), fetched)
			if err != nil {
				t.Fatal(err)
			}
			if summary.Meetings() != 1 {
				t.Fatalf("custody order %v, pass fetched %d captures: %d meetings, want 1", order, len(fetched), summary.Meetings())
			}
			meeting := summary.Assembled[0].Meeting
			if len(meeting.Parts) != 3 || len(meeting.Sources) != 2 {
				t.Fatalf("custody order %v: parts %+v from %v, want all three from teams and onedrive", order, meeting.Parts, meeting.Sources)
			}
		}
	}
}

// A transcript a pass did not fetch is read from custody for its words, or the
// meeting it completes would be published without them.
func TestAHeldTranscriptAPassReachesIsReadForItsWords(t *testing.T) {
	words := []domain.Utterance{{Speaker: "Ben Example", Text: "You hear me?", Timed: true}}
	held := &wordedCustody{custody: custody{held: []domain.Capture{
		realCapture(t, "teams-transcript"), realCapture(t, "teams-recording"),
	}}, words: words}

	summary, err := app.New(newStore(), &fakePublisher{}, noOverrides{}, held, time.UTC).
		Assemble(context.Background(), []domain.Capture{realCapture(t, "onedrive-recording")})
	if err != nil {
		t.Fatal(err)
	}
	if got := summary.Assembled[0].Meeting.Utterances; len(got) != 1 {
		t.Errorf("Utterances = %+v, want the held transcript's words", got)
	}
}

type wordedCustody struct {
	custody
	words []domain.Utterance
}

func (w *wordedCustody) Words(context.Context, domain.Capture) ([]domain.Utterance, error) {
	return w.words, nil
}

func permutations(n int) [][]int {
	if n == 0 {
		return [][]int{{}}
	}
	var out [][]int
	for _, rest := range permutations(n - 1) {
		for at := 0; at <= len(rest); at++ {
			order := append(append(append([]int{}, rest[:at]...), n-1), rest[at:]...)
			out = append(out, order)
		}
	}
	return out
}

func subsets(captures []domain.Capture) [][]domain.Capture {
	var out [][]domain.Capture
	for mask := 1; mask < 1<<len(captures); mask++ {
		var subset []domain.Capture
		for i, capture := range captures {
			if mask&(1<<i) != 0 {
				subset = append(subset, capture)
			}
		}
		out = append(out, subset)
	}
	return out
}

// readBack is the assembly fake read back as the document store it wrote, so a
// later pass sees what an earlier one assembled.
type readBack struct{ *fakeStore }

func (r readBack) List(context.Context) ([]string, error) {
	hashes := make([]string, 0, len(r.stored))
	for hash := range r.stored {
		hashes = append(hashes, hash)
	}
	return hashes, nil
}

func (r readBack) Read(_ context.Context, hash string) ([]byte, error) { return r.stored[hash], nil }

// The regression. A refresh on 2026-11-02 took custody of a Teams transcript
// and recording and stopped before assembling them; every later pass fetched
// other meetings, reached nothing on these keys, and the call never became a
// meeting. A pass now assembles every held capture no stored document holds —
// once: a pass after that finds them assembled and leaves them.
func TestAHeldCaptureNoDocumentHoldsIsAssembledByTheNextPass(t *testing.T) {
	words := []domain.Utterance{{Speaker: "Ben Example", Text: "You hear me?", Timed: true}}
	held := &wordedCustody{custody: custody{held: []domain.Capture{
		realCapture(t, "teams-transcript"), realCapture(t, "teams-recording"),
	}}, words: words}
	store := newStore()

	summary, err := app.New(store, &fakePublisher{}, noOverrides{}, held, time.UTC).
		Recovering(readBack{store}).Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Meetings() != 1 || len(summary.Assembled[0].Meeting.Parts) != 2 {
		t.Fatalf("assembled %+v, want the one held meeting with both parts", summary.Assembled)
	}
	if got := summary.Assembled[0].Meeting.Utterances; len(got) != 1 {
		t.Errorf("Utterances = %+v, want the held transcript's words", got)
	}

	again, err := app.New(store, &fakePublisher{}, noOverrides{}, held, time.UTC).
		Recovering(readBack{store}).Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.Meetings() != 0 {
		t.Errorf("a second pass assembled %d meetings, want none: the captures are already held by a document", again.Meetings())
	}
}

// The regression. Two stored assemblies of one meeting share a captured
// artifact and neither holds every capture the other does, so neither
// supersedes the other: both stay index rows, and render wrote both into the
// one note they claim, in turn, on every pass. A pass now re-assembles every
// capture of such rows, and the whole assembly supersedes both.
func TestRowsSharingAnArtifactAreReassembledIntoOneMeeting(t *testing.T) {
	transcript, recording := realCapture(t, "teams-transcript"), realCapture(t, "teams-recording")
	retaken := transcript
	retaken.IntakeID, retaken.ContentHash = "01a0c9cf-beac-7a0e-a08b-000000000001", "sha256:"+strings.Repeat("e", 64)
	store := newStore()
	for _, pass := range [][]domain.Capture{{transcript, recording}, {recording, retaken}} {
		if _, err := app.New(store, &fakePublisher{}, noOverrides{}, noCustody{}, time.UTC).Assemble(context.Background(), pass); err != nil {
			t.Fatal(err)
		}
	}
	held := &custody{held: []domain.Capture{transcript, recording, retaken}}

	summary, err := app.New(store, &fakePublisher{}, noOverrides{}, held, time.UTC).
		Recovering(readBack{store}).Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Meetings() != 1 || len(summary.Assembled[0].Meeting.Parts) != 3 {
		t.Fatalf("assembled %+v, want one meeting holding all three captures", summary.Assembled)
	}

	again, err := app.New(store, &fakePublisher{}, noOverrides{}, held, time.UTC).
		Recovering(readBack{store}).Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.Meetings() != 0 {
		t.Errorf("a second pass assembled %d meetings, want none: the whole assembly supersedes both", again.Meetings())
	}
}
