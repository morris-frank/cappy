package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// recordingOverrides holds one override in force on the standup's capture and
// records every assertion it is handed.
type recordingOverrides struct{ asserted []OverrideAssertion }

func (o *recordingOverrides) InForce(context.Context) ([]OverrideRecord, error) {
	return []OverrideRecord{
		{Hash: "sha256:" + strings.Repeat("e", 64), OverrideAssertion: OverrideAssertion{Kind: "prefer", Anchors: []string{"sha256:a1"}, Reason: "the clean cut"}},
		{Hash: "sha256:" + strings.Repeat("f", 64), OverrideAssertion: OverrideAssertion{Kind: "exclude", Anchors: []string{"sha256:z9"}, Reason: "elsewhere"}},
	}, nil
}

func (o *recordingOverrides) Assert(_ context.Context, a OverrideAssertion) (string, error) {
	o.asserted = append(o.asserted, a)
	return "recorded " + a.Kind + " override", nil
}

func overridePage(o Overrides) *Page {
	corpus := rosteredCorpus{docs: []Document{{
		Source: "teams", Title: "standup", Locator: "sha256:aa", Markdown: "soil",
		Metadata: &Metadata{Participants: []string{"ada@acme.example"}, Inputs: []string{"sha256:a1", "sha256:a2"}},
	}}}
	return NewPage(NewAnswers(corpus, nil), nil).WithOverrides(o)
}

func postAs(t *testing.T, page *Page, target string, form url.Values, header http.Header) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(WithReader(t.Context(), "ada@acme.example"), http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for name, values := range header {
		req.Header[name] = values
	}
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, req)
	return rec
}

// A meeting's page lists the overrides in force on its own captures, beside
// the form; without Overrides it has none.
func TestAMeetingsPageShowsTheOverridesInForceOnItsCaptures(t *testing.T) {
	body := getAs(t, overridePage(&recordingOverrides{}), "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	for _, want := range []string{`action="/override"`, "the clean cut", `value="sha256:a2"`, `value="withdraw"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the meeting's page lacks %q", want)
		}
	}
	if strings.Contains(body, "elsewhere") {
		t.Error("the page lists an override on another meeting's capture")
	}
	// A capture is one line, its kind a tag; the form asks no reason.
	if !strings.Contains(body, `<label class="pick-capture"><input type="checkbox" name="anchor" value="sha256:a1"><span class="tag">capture</span>`) || strings.Contains(body, `name="reason" required`) {
		t.Errorf("the form draws a capture over lines, or asks a reason:\n%s", body)
	}
	page := NewPage(NewAnswers(rosteredCorpus{docs: []Document{meeting("standup", "sha256:aa", "teams", "", "ada@acme.example")}}, nil), nil)
	if body := getAs(t, page, "ada@acme.example", "/show?locator=sha256:aa").Body.String(); strings.Contains(body, `action="/override"`) {
		t.Error("a page given no Overrides draws the form")
	}
	if rec := postAs(t, page, "/override/record", url.Values{"confirm": {"y"}}, nil); rec.Code != http.StatusNotFound {
		t.Errorf("recording on a page given no Overrides = %d, want 404", rec.Code)
	}
}

// The form's post records nothing: it restates the assertion for y, and only
// the restatement posted back with y records it.
func TestAnOverrideIsRecordedOnlyAfterY(t *testing.T) {
	overrides := &recordingOverrides{}
	page := overridePage(overrides)
	form := url.Values{"meeting": {"sha256:aa"}, "kind": {"separate"}, "anchor": {"sha256:a1", "sha256:a2"}, "reason": {"two calls"}}

	review := postAs(t, page, "/override", form, nil)
	if review.Code != http.StatusOK || !strings.Contains(review.Body.String(), `action="/override/record"`) || len(overrides.asserted) != 0 {
		t.Fatalf("review = %d, asserted %v; want the confirmation and nothing recorded", review.Code, overrides.asserted)
	}
	if rec := postAs(t, page, "/override/record", form, nil); rec.Code != http.StatusBadRequest || len(overrides.asserted) != 0 {
		t.Errorf("recording without y = %d, asserted %v; want 400 and nothing", rec.Code, overrides.asserted)
	}
	form.Set("confirm", "y")
	rec := postAs(t, page, "/override/record", form, nil)
	if rec.Code != http.StatusCreated || len(overrides.asserted) != 1 || !strings.Contains(rec.Body.String(), "recorded separate override") {
		t.Fatalf("recording with y = %d, asserted %v", rec.Code, overrides.asserted)
	}
	if got := overrides.asserted[0]; got.Kind != "separate" || strings.Join(got.Anchors, ",") != "sha256:a1,sha256:a2" || got.Reason != "two calls" {
		t.Errorf("asserted %+v, want the form's separate", got)
	}
}

// A post another site's page sent is refused before anything is read.
func TestAnOverrideFromAnotherOriginIsRefused(t *testing.T) {
	overrides := &recordingOverrides{}
	form := url.Values{"kind": {"exclude"}, "anchor": {"sha256:a1"}, "reason": {"x"}, "confirm": {"y"}}
	rec := postAs(t, overridePage(overrides), "/override/record", form, http.Header{"Sec-Fetch-Site": {"cross-site"}})
	if rec.Code != http.StatusForbidden || len(overrides.asserted) != 0 {
		t.Errorf("a cross-origin record = %d, asserted %v; want 403 and nothing", rec.Code, overrides.asserted)
	}
}

// Each post keeps its own cross-origin protection: the transcripts' trusts
// granular, and the overrides trust no extension at all.
func TestEachPostKeepsItsOwnCrossOriginProtection(t *testing.T) {
	granular := http.Header{"Sec-Fetch-Site": {"same-site"}, "Origin": {granularOrigins[0]}}
	other := http.Header{"Sec-Fetch-Site": {"same-site"}, "Origin": {"chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}
	override := url.Values{"anchors": {"sha256:a1"}, "kind": {"exclude"}}

	filing := overridePage(&recordingOverrides{}).WithTranscripts(noTranscripts{})
	if rec := postAs(t, filing, "/transcript", url.Values{}, other); rec.Code != http.StatusForbidden {
		t.Fatalf("a transcript from another extension = %d, want 403", rec.Code)
	}
	for _, target := range []string{"/override", "/override/record"} {
		if rec := postAs(t, filing, target, override, granular); rec.Code != http.StatusForbidden {
			t.Fatalf("%s from granular = %d, want 403", target, rec.Code)
		}
	}
}

// fileInto is a day's two meetings, the day before's, and one no source dated.
func fileIntoPage(o Overrides) *Page {
	doc := func(title, locator, date, input string) Document {
		return Document{
			Source: "teams", Title: title, Locator: locator, Markdown: "soil",
			Metadata: &Metadata{Date: date, Participants: []string{"ada@acme.example"}, Inputs: []string{input}},
		}
	}
	corpus := rosteredCorpus{docs: []Document{
		doc("standup", "sha256:aa", "2026-12-02", "sha256:a1"),
		doc("review", "sha256:bb", "2026-12-02", "sha256:b1"),
		doc("board", "sha256:cc", "2026-12-01", "sha256:c1"),
		doc("", "sha256:dd", "", "sha256:d1"),
	}}
	return NewPage(NewAnswers(corpus, nil), nil).WithOverrides(o)
}

// A link names the meeting to file under, not a capture's hash: a dated
// meeting offers its own day's others, an undated one every meeting, by date.
func TestALinkOffersTheMeetingsToFileUnder(t *testing.T) {
	page := fileIntoPage(&recordingOverrides{})
	body := getAs(t, page, "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	if !strings.Contains(body, `<option value="sha256:bb">`) || strings.Contains(body, `<option value="sha256:cc">`) || strings.Contains(body, `<option value="sha256:dd">`) || strings.Contains(body, `name="other"`) {
		t.Errorf("a dated meeting's form does not offer its own day's others alone:\n%s", body)
	}
	body = getAs(t, page, "ada@acme.example", "/show?locator=sha256:dd").Body.String()
	aa, bb, cc := strings.Index(body, `<option value="sha256:aa">`), strings.Index(body, `<option value="sha256:bb">`), strings.Index(body, `<option value="sha256:cc">`)
	if aa < 0 || bb < 0 || cc < 0 || cc < aa || cc < bb {
		t.Errorf("an undated meeting's form does not offer every meeting, newest first:\n%s", body)
	}
}

// The meeting chosen is resolved to one of its captures for review, so the
// record links captures as the verb's does.
func TestALinkFilesUnderTheChosenMeeting(t *testing.T) {
	form := url.Values{"meeting": {"sha256:dd"}, "kind": {"link"}, "anchor": {"sha256:d1"}, "into": {"sha256:bb"}}
	body := postAs(t, fileIntoPage(&recordingOverrides{}), "/override", form, nil).Body.String()
	if !strings.Contains(body, `<input type="hidden" name="anchor" value="sha256:d1"><input type="hidden" name="anchor" value="sha256:b1">`) {
		t.Errorf("the review does not link the capture with the chosen meeting's:\n%s", body)
	}
}
