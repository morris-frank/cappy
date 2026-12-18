package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// hashed is a capture whose content hash is the shape an anchor has to match,
// so a test can name the same bytes from both sides.
func hashed(label string, opts ...func(*domain.Capture)) domain.Capture {
	return capture("", append([]func(*domain.Capture){
		func(c *domain.Capture) { c.ContentHash = anchor(label) },
	}, opts...)...)
}

func applied(meeting domain.Meeting) []string {
	out := make([]string, 0, len(meeting.Overrides))
	for _, override := range meeting.Overrides {
		out = append(out, string(override.Kind)+":"+override.Hash)
	}
	return out
}

func TestLinkJoinsTwoCapturesNoSourceJoined(t *testing.T) {
	link := override(domain.OverrideLink, anchors(anchor("aa"), anchor("bb")),
		func(o *domain.Override) { o.Hash = anchor("11") })

	captures := []domain.Capture{
		hashed("aa", func(c *domain.Capture) { c.PairKey = "pair-1" }),
		hashed("bb", recording, func(c *domain.Capture) { c.PairKey = "pair-2" }),
	}

	if apart := domain.Assemble(captures, nil, berlin); len(apart) != 2 {
		t.Fatalf("without the override: %d meetings, want 2", len(apart))
	}

	meetings := domain.Assemble(captures, []domain.Override{link}, berlin)
	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want the link to have joined them", len(meetings))
	}
	if got := applied(meetings[0]); len(got) != 1 || got[0] != "link:"+link.Hash {
		t.Fatalf("overrides %v, want the link that shaped this document", got)
	}
}

// Never matching across dates is absolute, and an override does not soften it:
// an override is not a fourth hard identifier, and an operator cannot merge
// across two days.
func TestLinkDoesNotMergeAcrossDates(t *testing.T) {
	link := override(domain.OverrideLink, anchors(anchor("aa"), anchor("bb")))
	nextDay := at(time.Date(2026, 8, 5, 9, 30, 0, 0, time.UTC), domain.DatePrecisionDateTime)

	meetings := domain.Assemble([]domain.Capture{
		hashed("aa"),
		hashed("bb", recording, nextDay),
	}, []domain.Override{link}, berlin)

	if len(meetings) != 2 {
		t.Fatalf("got %d meetings, want the two dates left apart", len(meetings))
	}
	for _, meeting := range meetings {
		if got := applied(meeting); len(got) != 0 {
			t.Errorf("%s claims overrides %v, and the link shaped nothing", meeting.Date, got)
		}
	}
}

// Two captures with no resolvable date are not two captures on the same date.
// Unknown is not a value two things can share, which is the same reason a
// dateless capture merges with nothing automatically.
func TestLinkDoesNotMergeTwoDatelessCaptures(t *testing.T) {
	link := override(domain.OverrideLink, anchors(anchor("aa"), anchor("bb")))
	undated := func(c *domain.Capture) { c.OccurredAt = time.Time{} }

	meetings := domain.Assemble([]domain.Capture{
		hashed("aa", undated),
		hashed("bb", recording, undated),
	}, []domain.Override{link}, berlin)

	if len(meetings) != 2 {
		t.Fatalf("got %d meetings, want two quarantined ones", len(meetings))
	}
}

// An override that asserts what the sources already said has shaped nothing,
// and a document naming it would be making a claim its reader cannot check.
func TestLinkThatAgreesWithTheSourcesIsNotRecorded(t *testing.T) {
	link := override(domain.OverrideLink, anchors(anchor("aa"), anchor("bb")))

	meetings := domain.Assemble([]domain.Capture{
		hashed("aa", func(c *domain.Capture) { c.PairKey = "pair-1" }),
		hashed("bb", recording, func(c *domain.Capture) { c.PairKey = "pair-1" }),
	}, []domain.Override{link}, berlin)

	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want 1", len(meetings))
	}
	if got := applied(meetings[0]); len(got) != 0 {
		t.Fatalf("overrides %v, want none — the pairKey had already merged them", got)
	}
}

func TestSeparateSplitsASourceAssertedGrouping(t *testing.T) {
	split := override(domain.OverrideSeparate, anchors(anchor("aa"), anchor("bb")),
		func(o *domain.Override) { o.Hash = anchor("22") })

	captures := []domain.Capture{
		hashed("aa", func(c *domain.Capture) { c.OccurrenceKey = "call-1" }),
		hashed("bb", recording, func(c *domain.Capture) { c.OccurrenceKey = "call-1" }),
	}

	if together := domain.Assemble(captures, nil, berlin); len(together) != 1 {
		t.Fatalf("without the override: %d meetings, want 1", len(together))
	}

	meetings := domain.Assemble(captures, []domain.Override{split}, berlin)
	if len(meetings) != 2 {
		t.Fatalf("got %d meetings, want the callId denied", len(meetings))
	}
	// Both resulting meetings exist because of it, so both name it.
	for _, meeting := range meetings {
		if got := applied(meeting); len(got) != 1 || got[0] != "separate:"+split.Hash {
			t.Errorf("overrides %v, want the separate that shaped this document", got)
		}
	}
}

// The store refuses a separate over identical anchors, and grouping refuses it
// from the other side too: identical bytes are one object, and no operator
// assertion reaches into that.
func TestSeparateCannotSplitCapturesSharingAContentHash(t *testing.T) {
	// Two intakes of the same bytes — the same artifact reached cappy through
	// two organizers' drives.
	captures := []domain.Capture{
		hashed("aa"),
		hashed("aa", func(c *domain.Capture) { c.IntakeID = "019fda81-83cf-72d1-bd4a-f55b6715f8af" }),
	}
	split := override(domain.OverrideSeparate, anchors(anchor("aa"), anchor("bb")))

	meetings := domain.Assemble(captures, []domain.Override{split}, berlin)
	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want identical bytes left as one", len(meetings))
	}
}

// A separate is about two captures, not about the group they are in. Where a
// third capture chains them together anyway — sharing a pairKey with one and a
// callId with the other — they stay one meeting, and the override shaped
// nothing. The operator said these two are not the same call; they did not say
// nothing else in the group is.
func TestSeparateLeavesCapturesAThirdOneStillChains(t *testing.T) {
	split := override(domain.OverrideSeparate, anchors(anchor("aa"), anchor("bb")))

	meetings := domain.Assemble([]domain.Capture{
		hashed("aa", func(c *domain.Capture) { c.PairKey = "pair-1" }),
		hashed("bb", recording, func(c *domain.Capture) { c.OccurrenceKey = "call-1" }),
		hashed("cc", recording, func(c *domain.Capture) { c.PairKey, c.OccurrenceKey = "pair-1", "call-1" }),
	}, []domain.Override{split}, berlin)

	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want the third capture to have held them together", len(meetings))
	}
	if got := applied(meetings[0]); len(got) != 0 {
		t.Fatalf("overrides %v, want none — the split did not happen", got)
	}
}

// The ordinary case where two keys agree: a separate denies both, because both
// are the same two sources' claim about the same pair of artifacts.
func TestSeparateDeniesEverySourceAssertedKeyBetweenTwoCaptures(t *testing.T) {
	split := override(domain.OverrideSeparate, anchors(anchor("aa"), anchor("bb")))

	meetings := domain.Assemble([]domain.Capture{
		hashed("aa", func(c *domain.Capture) { c.PairKey, c.OccurrenceKey = "pair-1", "call-1" }),
		hashed("bb", recording, func(c *domain.Capture) { c.PairKey, c.OccurrenceKey = "pair-1", "call-1" }),
	}, []domain.Override{split}, berlin)

	if len(meetings) != 2 {
		t.Fatalf("got %d meetings, want both keys denied", len(meetings))
	}
}

func TestPreferChoosesTheCanonicalPart(t *testing.T) {
	// Two transcripts of one call. The bytes order them bb after aa, so aa is
	// canonical and its words are the meeting's until an operator says
	// otherwise.
	captures := []domain.Capture{
		hashed("aa", withText("the automatic choice")),
		hashed("bb", withText("the operator's choice"),
			func(c *domain.Capture) { c.OccurrenceKey = "call-1" }),
		hashed("cc", recording, func(c *domain.Capture) { c.OccurrenceKey = "call-1" }),
	}
	captures[0].OccurrenceKey = "call-1"

	automatic := domain.Assemble(captures, nil, berlin)
	if len(automatic) != 1 || automatic[0].Utterances[0].Text != "the automatic choice" {
		t.Fatalf("without the override: %d meetings, first turn %q", len(automatic), firstTurn(automatic))
	}

	prefer := override(domain.OverridePrefer, anchors(anchor("bb")),
		func(o *domain.Override) { o.Hash = anchor("33") })
	meetings := domain.Assemble(captures, []domain.Override{prefer}, berlin)

	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want 1", len(meetings))
	}
	if got := meetings[0].Utterances[0].Text; got != "the operator's choice" {
		t.Errorf("canonical transcript says %q, want the preferred one", got)
	}
	if got := applied(meetings[0]); len(got) != 1 || got[0] != "prefer:"+prefer.Hash {
		t.Errorf("overrides %v, want the prefer that shaped this document", got)
	}

	// The recording is a different kind and is untouched: prefer chooses
	// within a kind, not across the meeting.
	if !canonical(meetings[0], domain.KindRecording, anchor("cc")) {
		t.Error("the recording stopped being canonical, and no override said so")
	}
}

// An operator agreeing with the bytes has changed nothing, and the document
// says so by not naming the override at all.
func TestPreferThatAgreesWithTheAutomaticOrderIsNotRecorded(t *testing.T) {
	prefer := override(domain.OverridePrefer, anchors(anchor("aa")))

	meetings := domain.Assemble([]domain.Capture{
		hashed("aa", func(c *domain.Capture) { c.OccurrenceKey = "call-1" }),
		hashed("bb", func(c *domain.Capture) { c.OccurrenceKey = "call-1" }),
	}, []domain.Override{prefer}, berlin)

	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want 1", len(meetings))
	}
	if got := applied(meetings[0]); len(got) != 0 {
		t.Fatalf("overrides %v, want none — aa was canonical already", got)
	}
}

// A revoked override is not applied. The store is append-only, so this is the
// only way a correction is ever taken back.
func TestARevokedOverrideDoesNotShapeAssembly(t *testing.T) {
	link := override(domain.OverrideLink, anchors(anchor("aa"), anchor("bb")),
		func(o *domain.Override) { o.Hash = anchor("11") })
	revocation := override(domain.OverrideSeparate, anchors(anchor("aa"), anchor("cc")),
		func(o *domain.Override) { o.Hash, o.Revokes = anchor("22"), anchor("11") })

	meetings := domain.Assemble([]domain.Capture{
		hashed("aa"),
		hashed("bb", recording),
	}, []domain.Override{link, revocation}, berlin)

	if len(meetings) != 2 {
		t.Fatalf("got %d meetings, want the revoked link not to have joined them", len(meetings))
	}
}

// An override about captures this run did not see belongs to some other
// meeting, and appears in no document.
func TestAnOverrideNamingUnseenCapturesShapesNothing(t *testing.T) {
	link := override(domain.OverrideLink, anchors(anchor("ee"), anchor("ff")))

	meetings := domain.Assemble([]domain.Capture{hashed("aa")}, []domain.Override{link}, berlin)
	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want 1", len(meetings))
	}
	if got := applied(meetings[0]); len(got) != 0 {
		t.Fatalf("overrides %v, want none", got)
	}
}

// The document is addressed by its own content hash, so the order overrides
// are recorded in must not reach it: two runs reading the same store in a
// different order would otherwise republish an unchanged meeting.
func TestAppliedOverridesAreOrderedByHash(t *testing.T) {
	second := override(domain.OverrideLink, anchors(anchor("aa"), anchor("bb")),
		func(o *domain.Override) { o.Hash = anchor("22") })
	first := override(domain.OverrideLink, anchors(anchor("bb"), anchor("cc")),
		func(o *domain.Override) { o.Hash = anchor("11") })

	captures := []domain.Capture{hashed("aa"), hashed("bb", recording), hashed("cc", recording)}

	forward := domain.Assemble(captures, []domain.Override{first, second}, berlin)
	backward := domain.Assemble(captures, []domain.Override{second, first}, berlin)

	if len(forward) != 1 || len(backward) != 1 {
		t.Fatalf("assembled %d then %d meetings, want one each", len(forward), len(backward))
	}
	want := []string{"link:" + first.Hash, "link:" + second.Hash}
	for _, got := range [][]string{applied(forward[0]), applied(backward[0])} {
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
			t.Errorf("overrides %v, want %v", got, want)
		}
	}
}

func withText(text string) func(*domain.Capture) {
	return func(c *domain.Capture) {
		c.Utterances = []domain.Utterance{{Speaker: "Mara Fraser", Text: text}}
	}
}

func firstTurn(meetings []domain.Meeting) string {
	if len(meetings) == 0 || len(meetings[0].Utterances) == 0 {
		return ""
	}
	return meetings[0].Utterances[0].Text
}

func canonical(meeting domain.Meeting, kind domain.Kind, hash string) bool {
	for _, part := range meeting.Parts {
		if part.Kind == kind && part.Canonical {
			return part.ContentHash == hash
		}
	}
	return false
}

// A withdrawn prefer is dropped exactly as a revoked one is, and the withdraw
// itself shapes nothing: the automatic choice stands and no override is named.
func TestAWithdrawnOverrideDoesNotShapeAssembly(t *testing.T) {
	captures := []domain.Capture{
		hashed("aa", withText("the automatic choice"), func(c *domain.Capture) { c.OccurrenceKey = "call-1" }),
		hashed("bb", withText("the operator's choice"), func(c *domain.Capture) { c.OccurrenceKey = "call-1" }),
	}
	prefer := override(domain.OverridePrefer, anchors(anchor("bb")),
		func(o *domain.Override) { o.Hash = anchor("33") })
	withdraw := override(domain.OverrideWithdraw, anchors(),
		func(o *domain.Override) { o.Hash, o.Revokes = anchor("44"), prefer.Hash })

	meetings := domain.Assemble(captures, []domain.Override{prefer, withdraw}, berlin)

	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want 1", len(meetings))
	}
	if got := firstTurn(meetings); got != "the automatic choice" {
		t.Errorf("canonical transcript says %q, want the automatic one", got)
	}
	if got := applied(meetings[0]); len(got) != 0 {
		t.Errorf("overrides %v, want none — the prefer was withdrawn", got)
	}
}
