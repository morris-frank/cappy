package app

import (
	"net/url"
	"strings"
	"testing"
)

// asserted is the shared mark naming an operator's assertion.
const asserted = `<span class="claim claim-asserted"><span class="claim-glyph" aria-hidden="true"></span>operator assertion</span>`

// An override is drawn as what it is, an operator's assertion named in words,
// never on an inference's ground, on the meeting's page and on its review;
// each form's act is a shared control, and the meeting's corrections section
// under its shared head.
func TestAnOverrideIsDrawnAsAnOperatorAssertionWithTheSharedControls(t *testing.T) {
	page := overridePage(&recordingOverrides{})
	body := getAs(t, page, "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	for _, want := range []string{
		`<li>` + asserted + ` <b>`,
		`<button class="control control-primary">Review</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the meeting's page lacks %q:\n%s", want, body)
		}
	}
	if front := getAs(t, page, "ada@acme.example", "/").Body.String(); !strings.Contains(front, `<button class="mode-toggle" name="mode" value="meaning" aria-pressed="false"`) {
		t.Errorf("the front page's search has no mode toggle:\n%s", front)
	}
	form := url.Values{"meeting": {"sha256:aa"}, "kind": {"separate"}, "anchor": {"sha256:a1", "sha256:a2"}, "reason": {"two calls"}}
	review := postAs(t, page, "/override", form, nil).Body.String()
	for _, want := range []string{
		`<p class="assertion">` + asserted + ` An override is your assertion, never an inference`,
		`<button class="control control-primary">Record override</button>`,
	} {
		if !strings.Contains(review, want) {
			t.Errorf("the override's review lacks %q:\n%s", want, review)
		}
	}
	if strings.Contains(review, `class="banner"`) {
		t.Errorf("the review draws an assertion on the inferred banner's ground:\n%s", review)
	}
}

// A meeting awaiting its transcript is pending, a state drawn without a
// claim's mark, and the meeting's date keeps its own claim beside it.
func TestAMeetingAwaitingItsTranscriptIsPendingAndNotAClaim(t *testing.T) {
	doc := meeting("standup", "sha256:aa", "teams", "", "ada@acme.example")
	doc.Metadata.NeedsTranscript, doc.Metadata.Date, doc.Metadata.DateClaim = true, "2026-10-01", "measured"
	page := NewPage(NewAnswers(rosteredCorpus{docs: []Document{doc}}, nil), nil)
	body := getAs(t, page, "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	for _, want := range []string{
		`<span class="state-pending">Needs transcript</span>`,
		`<span class="claim claim-measured"><span class="claim-glyph" aria-hidden="true"></span>recorded</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the meeting's page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "claim-pending") {
		t.Errorf("pending was drawn as a claim:\n%s", body)
	}
}
