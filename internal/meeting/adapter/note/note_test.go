package note_test

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/adapter/note"
	"github.com/morris-frank/cappy/internal/meeting/domain"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

const documentHash = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

func meeting() domain.Meeting {
	return domain.Meeting{
		Identities:    []string{"sha256:" + repeat('9')},
		Date:          "2026-08-04",
		OccurredAt:    time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC),
		DateSource:    domain.DateSourceProvided,
		DatePrecision: domain.DatePrecisionDateTime,
		Title:         "Soil trial interpretation — Lower Saxony block",
		Sources:       []string{"teams"},
		Participants: []domain.Participant{
			{DisplayName: "Mara Fraser", Handle: "fraser@acme.test", Role: "organizer"},
			{DisplayName: "Tess Vos", Role: "attendee"},
		},
		Parts: []domain.Part{{
			Kind:        domain.KindTranscript,
			Canonical:   true,
			IntakeID:    "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
			ContentHash: "sha256:2222222222222222222222222222222222222222222222222222222222222222",
			MediaType:   "text/vtt",
		}},
		SourceURL: "https://teams.microsoft.example/l/meetup-join/trial-review",
		SeriesKey: "meeting-trial-review-series",
		Utterances: []domain.Utterance{
			{Speaker: "Mara Fraser", Text: "The lower block responded to the inoculant.", Timed: true, Start: time.Second, End: 4 * time.Second},
			{Speaker: "Tess Vos", Text: "Only where the phosphorus was already low.", Timed: true, Start: 4 * time.Second, End: 3785 * time.Second},
		},
	}
}

// The Cappy format golden. It locks the whole note, not a fragment: the format
// is a surface a human reads every day, and drift in it is exactly the sort of
// thing a per-field assertion cannot see.
func TestRenderMatchesTheGolden(t *testing.T) {
	golden := filepath.Join("..", "..", "..", "..", "testdata", "meeting", "note.golden.md")

	got := note.Render(meeting(), documentHash)

	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if got != string(want) {
		t.Errorf("note drifted from the golden.\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// The turn grammar is specific: `**speaker** · start–end` on one line, text on
// the next, a blank line between turns, and no line ending in whitespace. It is
// specific because a projection nothing parses is a projection nothing catches
// drifting.
func TestRenderUsesTheTwoLineTurnGrammar(t *testing.T) {
	rendered := note.Render(meeting(), documentHash)

	for i, line := range strings.Split(rendered, "\n") {
		if strings.TrimRight(line, " \t") != line {
			t.Errorf("line %d ends in whitespace: %q", i+1, line)
		}
	}

	if !strings.Contains(rendered, "**Mara Fraser** · 00:00:01–00:00:04\nThe lower block responded to the inoculant.\n") {
		t.Errorf("turn grammar drifted:\n%s", rendered)
	}
	// An hour-long meeting is where a two-component clock would silently wrap.
	if !strings.Contains(rendered, "**Tess Vos** · 00:00:04–01:03:05\n") {
		t.Errorf("a span past an hour did not render as hh:mm:ss:\n%s", rendered)
	}
	if !strings.Contains(rendered, "inoculant.\n\n**Tess Vos**") {
		t.Errorf("turns are not separated by a blank line:\n%s", rendered)
	}
}

func TestRenderShowsAnInferredNameAsInferred(t *testing.T) {
	m := meeting()
	m.Utterances[0].Speaker = "Speaker 0"
	m.SpeakerInferences = []domain.SpeakerInference{{Label: "Speaker 0", Name: "Mara Fraser", Rule: domain.InferredBySelfIntroduction, Evidence: []string{"turn:0"}, Confidence: 1}}
	rendered := note.Render(m, documentHash)
	if !strings.Contains(rendered, "**Mara Fraser (inferred)** · 00:00:01–00:00:04\n") {
		t.Errorf("the inferred name is not marked inferred:\n%s", rendered)
	}
	if !strings.Contains(rendered, `"Speaker 0: Mara Fraser (self-introduction, 1.00, turn:0)"`) {
		t.Errorf("the note does not say what the name was inferred from:\n%s", rendered)
	}
}

// A YAML parser reads `title: No: really` as a mapping. Obsidian would then
// show a note with no title and no obvious reason why.
func TestRenderQuotesFrontmatterValues(t *testing.T) {
	awkward := meeting()
	awkward.Title = `No: really, "the" block`

	rendered := note.Render(awkward, documentHash)

	if !strings.Contains(rendered, `title: "No: really, \"the\" block"`) {
		t.Errorf("frontmatter is not safely quoted:\n%s", rendered)
	}
}

// A meeting subject is whatever somebody typed into a calendar invitation. One
// containing a line break would otherwise end the value and continue the
// frontmatter with the rest of the title — or with whatever the rest of the
// title was written to look like.
func TestRenderEscapesALineBreakInATitle(t *testing.T) {
	injected := meeting()
	injected.Title = "Standup\ndate: 1999-01-01"

	rendered := note.Render(injected, documentHash)

	if !strings.Contains(rendered, `title: "Standup\ndate: 1999-01-01"`) {
		t.Errorf("a line break escaped the quoted value:\n%s", rendered)
	}
	if strings.Contains(rendered, "\ndate: 1999-01-01") {
		t.Errorf("the title injected a frontmatter key:\n%s", rendered)
	}
}

// Graph returns a meeting's attendees with an id and a upn but frequently no
// displayName, which rendered a real tenant's rosters as lists of empty strings.
func TestRenderNamesAParticipantWithNoDisplayNameByTheirHandle(t *testing.T) {
	anonymous := meeting()
	anonymous.Participants = []domain.Participant{
		{Handle: "vos@acme.test", Role: "attendee"},
		{Role: "attendee"},
	}

	rendered := note.Render(anonymous, documentHash)

	if !strings.Contains(rendered, `  - "vos@acme.test"`) {
		t.Errorf("a participant with only a handle was rendered nameless:\n%s", rendered)
	}
	if strings.Contains(rendered, `  - ""`) {
		t.Errorf("the roster holds an empty name:\n%s", rendered)
	}
}

func TestRenderSaysWhenThereIsNoTranscriptYet(t *testing.T) {
	silent := meeting()
	silent.Utterances = nil

	if !strings.Contains(note.Render(silent, documentHash), "No transcript captured") {
		t.Error("a recording-only meeting renders as a note nobody spoke at")
	}
}

// The turn grammar with its optional half absent, rather than the grammar
// asserting a span nobody measured. 225 of the imported legacy transcripts carry
// no timing, and 00:00:00-00:00:00 on every turn of every one of them is several
// hundred false measurements per note.
func TestRenderOmitsTheSpanOnAnUntimedTurn(t *testing.T) {
	untimed := meeting()
	untimed.Utterances = []domain.Utterance{
		{Speaker: "Unknown", Text: "The lower block responded to the inoculant."},
	}

	rendered := note.Render(untimed, documentHash)

	if !strings.Contains(rendered, "**Unknown**\nThe lower block responded to the inoculant.\n") {
		t.Errorf("an untimed turn did not render as speaker-then-text:\n%s", rendered)
	}
	if strings.Contains(rendered, "00:00:00") {
		t.Errorf("an untimed turn rendered a span nobody measured:\n%s", rendered)
	}
}

// A summary and a speaker list are the source's own claims. Both reach the note,
// and speakers sits beside participants rather than merged into it: the source
// said one of them was invited and the other spoke.
func TestRenderCarriesTheSourcesSummaryAndSpeakers(t *testing.T) {
	imported := meeting()
	imported.Summary = "The inoculant response tracks phosphorus, not the block."
	imported.Speakers = []string{"Unknown"}

	rendered := note.Render(imported, documentHash)

	if !strings.Contains(rendered, "speakers:\n  - \"Unknown\"\n") {
		t.Errorf("the speaker list did not reach the frontmatter:\n%s", rendered)
	}
	if !strings.Contains(rendered, "## Summary\n\nThe inoculant response tracks phosphorus, not the block.\n") {
		t.Errorf("the source's summary did not reach the note body:\n%s", rendered)
	}
}

// The note is named for the meeting and filed under the meetings prefix, because
// a human navigates this directory.
func TestPublishNamesTheNoteForTheMeeting(t *testing.T) {
	store := &recorder{outcome: publish.OutcomePublished}

	result, err := note.New(store).Publish(context.Background(), meeting(), documentHash, nil)
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}

	if result.Outcome != domain.OutcomePublished {
		t.Errorf("Outcome = %q, want published", result.Outcome)
	}
	want := "meetings/2026-08-04 Soil trial interpretation — Lower Saxony block.md"
	if len(store.seen.Names) == 0 || store.seen.Names[0] != want {
		t.Errorf("first candidate = %q, want %q", store.seen.Names, want)
	}
	// One alternate per identity, so a second meeting on the same date with the
	// same subject has a name of its own to take.
	if len(store.seen.Names) != 1+len(meeting().Identities) {
		t.Errorf("candidates = %q, want one plain name plus one per identity", store.seen.Names)
	}
}

// A subject with a slash in it is a subdirectory to the filesystem, and the
// publish would fail with a confusing error about a missing parent.
func TestPublishSanitizesATitleThatIsAPath(t *testing.T) {
	store := &recorder{outcome: publish.OutcomePublished}

	awkward := meeting()
	awkward.Title = "Trials/2026: Q3 review"

	if _, err := note.New(store).Publish(context.Background(), awkward, documentHash, nil); err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}

	for _, name := range store.seen.Names {
		if path.Dir(name) != "meetings" {
			t.Errorf("candidate %q is not directly under the meetings prefix", name)
		}
	}
}

// The date gate lives at the projection. A note with no date has
// nowhere to be filed and would be found by nobody — and the store never hears
// about it, because a meeting that reaches no file has no outcome the store's
// vocabulary can describe.
func TestPublishDeclinesAQuarantinedMeeting(t *testing.T) {
	store := &recorder{outcome: publish.OutcomePublished}

	quarantined := meeting()
	quarantined.Date, quarantined.OccurredAt = "", time.Time{}

	result, err := note.New(store).Publish(context.Background(), quarantined, documentHash, nil)
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}

	if result.Outcome != domain.OutcomeQuarantined {
		t.Errorf("Outcome = %q, want quarantined", result.Outcome)
	}
	if result.Path != "" {
		t.Errorf("Path = %q, want empty: no note was written", result.Path)
	}
	if store.calls != 0 {
		t.Errorf("the note store was called %d times for a quarantined meeting, want 0", store.calls)
	}
}

// Recognition is keyed on the whole identity set, not on the primary token.
//
// Teams publishes a recording and its transcript at different moments, so a
// meeting is routinely assembled from the recording alone and then, on a later
// run, from both. The parts are sorted transcripts-first, so the arriving
// transcript displaces the recording and the meeting's primary identity changes
// beneath the note that is already on disk. If the publication carried only the
// primary token, cappy would read its own note as somebody else's and the vault
// would grow a second note for one meeting.
//
// This goes through domain.Assemble rather than a hand-built Meeting precisely
// because that interaction is what broke.
func TestATranscriptJoiningKeepsTheNoteRecognisable(t *testing.T) {
	recording := domain.Capture{
		SourceKind: "teams", Kind: domain.KindRecording,
		ContentHash: "sha256:" + repeat('a'), MediaType: "video/mp4",
		OccurrenceKey:       "call-trial-review-0804",
		OccurredAt:          time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC),
		OccurredAtPrecision: domain.DatePrecisionDateTime,
		Title:               "Soil trial interpretation",
	}
	transcript := recording
	transcript.Kind = domain.KindTranscript
	transcript.ContentHash = "sha256:" + repeat('0') // sorts before the recording's
	transcript.MediaType = "text/vtt"
	// A pairKey the recording never carried, which is what moves a meeting's
	// primary identity between the two assemblies.
	transcript.PairKey = "pair-arrives-with-the-transcript"
	transcript.Utterances = []domain.Utterance{{Speaker: "Mara Fraser", Text: "Held over from last week."}}

	first := domain.Assemble([]domain.Capture{recording}, nil, time.UTC)
	both := domain.Assemble([]domain.Capture{recording, transcript}, nil, time.UTC)
	if len(first) != 1 || len(both) != 1 {
		t.Fatalf("assembled %d then %d meetings, want one each", len(first), len(both))
	}

	store := &recorder{outcome: publish.OutcomePublished}
	publisher := note.New(store)

	if _, err := publisher.Publish(context.Background(), first[0], documentHash, nil); err != nil {
		t.Fatalf("first Publish() error = %v, want nil", err)
	}
	before := store.seen
	if !strings.Contains(before.Note.Body, "No transcript captured") {
		t.Fatalf("the recording-only note did not say its transcript was missing:\n%s", before.Note.Body)
	}

	store.outcome = publish.OutcomeUpdated
	if _, err := publisher.Publish(context.Background(), both[0], "sha256:"+repeat('7'), nil); err != nil {
		t.Fatalf("second Publish() error = %v, want nil", err)
	}
	after := store.seen

	// The primary token moved, which is the premise of the test rather than the
	// assertion: without it the rest proves nothing.
	if after.Identities[0] == before.Identities[0] {
		t.Fatal("the primary identity did not move when the transcript joined")
	}
	if !slices.Contains(after.Identities, before.Identities[0]) {
		t.Errorf("Identities = %q, want the token the note on disk carries (%q) still among them",
			after.Identities, before.Identities[0])
	}
	if !slices.Contains(after.Names, before.Names[0]) {
		t.Errorf("Names = %q, want the name the note was written under (%q) still among them",
			after.Names, before.Names[0])
	}
	if !strings.Contains(after.Note.Body, "Held over from last week.") {
		t.Errorf("the transcript did not reach the note:\n%s", after.Note.Body)
	}
}

// Publish's five outcomes are two contexts' vocabularies, and the mapping
// between them is written out. An outcome with no meeting word is an error
// rather than a guess about whether a note was written.
func TestPublishTranslatesEveryOutcomeTheStoreCanReport(t *testing.T) {
	for _, outcome := range publish.Outcomes() {
		store := &recorder{outcome: outcome}

		result, err := note.New(store).Publish(context.Background(), meeting(), documentHash, nil)
		if err != nil {
			t.Errorf("Publish() with outcome %q: error = %v, want nil", outcome, err)
			continue
		}
		if result.Outcome == "" {
			t.Errorf("Publish() with outcome %q gave no meeting outcome", outcome)
		}
	}
}

func TestPublishRefusesAnOutcomeItHasNoWordFor(t *testing.T) {
	store := &recorder{outcome: publish.Outcome("invented")}

	if _, err := note.New(store).Publish(context.Background(), meeting(), documentHash, nil); err == nil {
		t.Error("Publish() error = nil, want an error for an outcome with no meeting word")
	}
}

// An error from the store reaches the caller. A publication that failed reported
// as an outcome would say a note is on disk that is not.
func TestPublishCarriesTheStoresError(t *testing.T) {
	failing := &recorder{err: errors.New("bucket unreachable")}

	if _, err := note.New(failing).Publish(context.Background(), meeting(), documentHash, nil); err == nil {
		t.Error("Publish() error = nil, want the store's error")
	}
}

// recorder stands in for the note store, and keeps the publication it was handed
// so the projection can be asserted on directly. What the store does with one is
// internal/publish/adapter/vault's own tests' business.
type recorder struct {
	outcome publish.Outcome
	err     error

	calls int
	seen  publish.Publication
}

func (r *recorder) Publish(_ context.Context, publication publish.Publication) (publish.Result, error) {
	r.calls++
	r.seen = publication
	if r.err != nil {
		return publish.Result{}, r.err
	}
	return publish.Result{Outcome: r.outcome, Path: "/vault/" + publication.Names[0]}, nil
}

func repeat(c byte) string {
	out := make([]byte, 64)
	for i := range out {
		out[i] = c
	}
	return string(out)
}

// TestPublishDoesNotDateANoteTwice is 208 of the vault's 410 meeting notes.
// The legacy import names a meeting after its own date, and prefixing again produced
// "2026-05-27 2026-05-27 V3 Bio-Asset Selection.md".
func TestPublishDoesNotDateANoteTwice(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		title string
		want  string
	}{{
		name:  "the title carries the same date",
		title: "2026-08-04 V3 Bio-Asset Selection",
		want:  "meetings/2026-08-04 V3 Bio-Asset Selection.md",
	}, {
		// The title wins, and this is the real case: assembly resolved this one
		// to 2026-05-16 and the meeting happened in March, which the person who
		// titled it knew and the derivation did not.
		name:  "the title carries a different date",
		title: "2026-03-23 Field Trial Readout Feedback",
		want:  "meetings/2026-03-23 Field Trial Readout Feedback.md",
	}, {
		// It still sorts by date, which is what the prefix was for.
		name:  "the title is a timestamp",
		title: "2026-08-04T14:01:00.000+02:00",
		want:  "meetings/2026-08-04T14 01 00.000+02 00.md",
	}, {
		name:  "a date the archive typed wrong is not a date",
		title: "20z26-07-14 Pipeline Reliability",
		want:  "meetings/2026-08-04 20z26-07-14 Pipeline Reliability.md",
	}, {
		name:  "a title that names no date still gets one",
		title: "Leadership Cockpit Demo",
		want:  "meetings/2026-08-04 Leadership Cockpit Demo.md",
	}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			store := &recorder{outcome: publish.OutcomePublished}
			dated := meeting()
			dated.Title = tc.title

			if _, err := note.New(store).Publish(context.Background(), dated, documentHash, nil); err != nil {
				t.Fatalf("Publish() error = %v, want nil", err)
			}
			if len(store.seen.Names) == 0 || store.seen.Names[0] != tc.want {
				t.Errorf("first candidate = %q, want %q", store.seen.Names, tc.want)
			}
		})
	}
}

// A name the transcript garbled is written as the attendee list spells it, and
// the note says an inference shaped it; the stored meeting keeps what was heard.
func TestRenderResolvesAGarbledAttendeeName(t *testing.T) {
	heard := meeting()
	heard.Utterances[0].Text = "Thanks, Mara Frazer, for the samples."

	rendered := note.Render(heard, documentHash)

	if !strings.Contains(rendered, "Thanks, Mara Fraser, for the samples.") {
		t.Errorf("the garbled name was not resolved:\n%s", rendered)
	}
	if !strings.Contains(rendered, "marioClaim: inferred") || !strings.Contains(rendered, `marioModel: "`+domain.NameRule+`"`) {
		t.Errorf("the note does not say name resolution shaped it:\n%s", rendered)
	}
	if heard.Utterances[0].Text != "Thanks, Mara Frazer, for the samples." {
		t.Error("rendering changed the meeting")
	}
	if strings.Contains(note.Render(meeting(), documentHash), "marioClaim: inferred") {
		t.Error("a note nothing was resolved in claims an inference")
	}
}

func TestPublishResolvesAgainstTheTeamLexicon(t *testing.T) {
	heard := meeting()
	heard.Utterances[1].Text = "Only where Silvantix applied phosphorus."
	store := &recorder{outcome: publish.OutcomePublished}
	lexicon := []domain.LexiconEntry{{ID: "org:sylvantix", Canonical: "Sylvantix", Kind: domain.LexiconOrganisation}}

	if _, err := note.New(store).WithLexicon(lexicon).Publish(context.Background(), heard, documentHash, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(store.seen.Note.Body, "Only where Sylvantix applied phosphorus.") {
		t.Errorf("the team lexicon was not applied:\n%s", store.seen.Note.Body)
	}
}

// Turns reads back what Render wrote, timed and untimed, and nothing outside
// the fence: a rendered note is what history can be scored from.
func TestTurnsReadsBackTheRenderedTurns(t *testing.T) {
	m := meeting()
	m.Summary = "**Not** a turn."
	m.Utterances = append(m.Utterances, domain.Utterance{Speaker: "Speaker 2", Text: "Untimed."})
	got := note.Turns(note.Render(m, documentHash) + "\n**Outside** · 00:00:01–00:00:02\nnot cappy's\n")
	if !slices.Equal(got, m.Utterances) {
		t.Fatalf("Turns = %+v\nwant %+v", got, m.Utterances)
	}
}
