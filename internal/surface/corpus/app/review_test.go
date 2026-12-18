package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"html"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// reviewAnatomy is what every Corpus write's confirmation draws, in one
// grammar: the object, its effect, what it does not change, a cancel that is
// a link, and a verb that names the write.
func reviewAnatomy(t *testing.T, write, body, cancel, verb string) {
	t.Helper()
	for _, want := range []string{
		lanesOpen, `<aside class="lane lane-aside show-side" aria-label="Under review">`,
		`<section class="card review"`, `class="metadata review-object"`,
		`<h2 class="eyebrow">What it does</h2>`, `<h2 class="eyebrow">What it does not change</h2>`,
		`<a class="control control-secondary" href="` + cancel + `">Cancel</a>`,
		`<button class="control control-primary">` + verb + `</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the %s review lacks %q:\n%s", write, want, body)
		}
	}
	if strings.Contains(strings.ToLower(body), "undo") {
		t.Errorf("the %s review offers an undo nothing can perform", write)
	}
}

// receipt is a write's outcome: the use case's own words, said once, with a
// way back to the meeting and no undo.
func receipt(t *testing.T, write, body, done, words, back string) {
	t.Helper()
	for _, want := range []string{lanesOpen, `<span class="eyebrow">` + done + `</span>`, words, `href="` + back + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the %s receipt lacks %q:\n%s", write, want, body)
		}
	}
	if strings.Contains(body, `class="card review"`) || strings.Contains(strings.ToLower(body), "undo") {
		t.Errorf("the %s receipt draws a review or an undo", write)
	}
}

// lanesOpen is the lane shell with its content lane taken: a document, a
// review, a receipt or a viewer.
const lanesOpen = `<div class="lanes lanes-beside lanes-open">`

// Every page the corpus draws is the lane shell, the review, receipt and
// viewer among them: never the standalone page they once were.
func TestEveryCorpusPageIsDrawnInTheLanes(t *testing.T) {
	page := dashboardPage(heldCustody{"intake/teams/call.vtt": held("text/vtt", "WEBVTT")}).
		WithOverrides(&recordingOverrides{}).WithTranscripts(&proposingTranscripts{}).WithHides(noHides{})
	override := url.Values{"meeting": {"sha256:aa"}, "kind": {"date"}, "anchor": {"sha256:a1"}, "date": {"2026-10-28"}, "reason": {"r"}, "confirm": {"y"}}
	confirmed := map[string]string{"meeting": "sha256:aa", "name": "call.vtt", "body": "V0VCVlRU", "key": "k", "participants": "Ada", "date": "2026-10-01", "origin": "teams"}
	for route, rec := range map[string]*httptest.ResponseRecorder{
		"GET /":                 getAs(t, page, "ada@acme.example", "/"),
		"GET /meetings":         getAs(t, page, "ada@acme.example", "/meetings"),
		"GET /feeds":            getAs(t, page, "ada@acme.example", "/feeds"),
		"GET /show":             getAs(t, page, "ada@acme.example", "/show?locator=sha256%3aaa"),
		"GET /view":             getAs(t, page, "ada@acme.example", "/view?key=intake%2fteams%2fcall.vtt"),
		"POST /transcript":      postMultipart(t, page, "/transcript", map[string]string{"meeting": "sha256:aa"}, "WEBVTT"),
		"POST /transcript/file": postMultipart(t, page, "/transcript/file", confirmed, ""),
		"POST /override":        postAs(t, page, "/override", override, nil),
		"POST /override/record": postAs(t, page, "/override/record", override, nil),
		"POST /hide":            postAs(t, page, "/hide", url.Values{"item": {"sha256:aa"}}, nil),
	} {
		body := rec.Body.String()
		if rec.Code >= 300 || !strings.Contains(body, `<div class="lanes`) || !strings.Contains(body, `<section class="lane lane-list"`) {
			t.Errorf("%s = %d, not drawn in the lanes:\n%s", route, rec.Code, body)
		}
		for _, old := range []string{`class="back chrome"`, `class="page-head"`, `Front page</a>`} {
			if strings.Contains(body, old) {
				t.Errorf("%s draws the old standalone page's %q", route, old)
			}
		}
	}
}

// A write's round trip stays in the lanes: the review and its receipt are
// drawn beside the meetings with the meeting's row current, a post one path
// deeper climbs back to where the lanes' links start, and the receipt's way
// back is the meeting opened in its lane.
func TestAWritesRoundTripKeepsTheMeetingsLane(t *testing.T) {
	page := dashboardPage(nil).WithOverrides(&recordingOverrides{})
	form := url.Values{"meeting": {"sha256:aa"}, "kind": {"date"}, "anchor": {"sha256:a1"}, "date": {"2026-10-28"}, "reason": {"r"}}
	review := postAs(t, page, "/override", form, nil).Body.String()
	form.Set("confirm", "y")
	done := postAs(t, page, "/override/record", form, nil).Body.String()
	for name, body := range map[string]string{"review": review, "receipt": done} {
		if !strings.Contains(body, `<h1 id="lane-title">Meetings</h1>`) || !strings.Contains(body, `open=sha256%3Aaa" aria-current="true"`) {
			t.Errorf("the override %s is not beside the meetings with its meeting current:\n%s", name, body)
		}
	}
	if strings.Contains(review, "<base") || !strings.Contains(done, `<base href="../">`) {
		t.Error("only the post one path deeper climbs to the lanes' base")
	}
	if !strings.Contains(done, `href="/show?locator=sha256%3aaa">Back to the meeting</a>`) {
		t.Errorf("the receipt's way back is not the meeting:\n%s", done)
	}
	if rec := getAs(t, page, "ada@acme.example", "/show?locator=sha256%3aaa"); !strings.Contains(rec.Body.String(), `open=sha256%3Aaa" aria-current="true"`) {
		t.Error("the way back does not open the meeting in its lane")
	}
}

// refusingOverrides refuses every assertion with refusal, recording none.
type refusingOverrides struct {
	recordingOverrides
	refusal error
}

func (o *refusingOverrides) Assert(context.Context, OverrideAssertion) (string, error) {
	return "", o.refusal
}

// An override keeps its friction through every path: reviewed in the one
// anatomy, written only on a lowercase y, a missing or other y and a stale
// record redrawing the review with every input kept, and GET writing nothing.
func TestAnOverrideReviewKeepsItsFrictionOnEveryPath(t *testing.T) {
	overrides := &recordingOverrides{}
	page := overridePage(overrides)
	form := url.Values{"meeting": {"sha256:aa"}, "kind": {"date"}, "anchor": {"sha256:a1"}, "date": {"2026-10-28"}, "reason": {"the day we met"}}

	review := postAs(t, page, "/override", form, nil)
	if review.Code != http.StatusOK || len(overrides.asserted) != 0 {
		t.Fatalf("review = %d, asserted %v; want 200 and nothing", review.Code, overrides.asserted)
	}
	reviewAnatomy(t, "override", review.Body.String(), "/show?locator=sha256%3aaa#provenance", "Record override")
	if !strings.Contains(review.Body.String(), `pattern="y"`) {
		t.Error("the override review does not ask for a lowercase y")
	}

	for _, typed := range []string{"", "Y", "yes"} {
		form.Set("confirm", typed)
		rec := postAs(t, page, "/override/record", form, nil)
		body := rec.Body.String()
		if rec.Code != http.StatusBadRequest || len(overrides.asserted) != 0 {
			t.Fatalf("recording with %q = %d, asserted %v; want 400 and nothing", typed, rec.Code, overrides.asserted)
		}
		for _, kept := range []string{`role="alert"`, "type y", `name="anchor" value="sha256:a1"`, `name="date" value="2026-10-28"`, `name="reason" value="the day we met"`} {
			if !strings.Contains(body, kept) {
				t.Errorf("recording with %q redraws no %q", typed, kept)
			}
		}
		reviewAnatomy(t, "refused override", body, "/show?locator=sha256%3aaa#provenance", "Record override")
	}

	if rec := getAs(t, page, "ada@acme.example", "/override/record?"+form.Encode()+"&confirm=y"); rec.Code != http.StatusMethodNotAllowed || len(overrides.asserted) != 0 {
		t.Errorf("GET /override/record = %d, asserted %v; want 405 and nothing", rec.Code, overrides.asserted)
	}
	if rec := getAs(t, page, "ada@acme.example", "/show?locator=sha256%3aaa"); rec.Code != http.StatusOK || len(overrides.asserted) != 0 {
		t.Errorf("cancelling to the meeting = %d, asserted %v; want 200 and nothing", rec.Code, overrides.asserted)
	}

	form.Set("confirm", "y")
	done := postAs(t, page, "/override/record", form, nil)
	if done.Code != http.StatusCreated || len(overrides.asserted) != 1 {
		t.Fatalf("recording with y = %d, asserted %v", done.Code, overrides.asserted)
	}
	receipt(t, "override", done.Body.String(), "Receipt", "recorded date override", "/show?locator=sha256%3aaa")

	stale := &refusingOverrides{refusal: Refuse(ErrOverrideConflict, "that override is already revoked")}
	rec := postAs(t, overridePage(stale), "/override/record", form, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "already revoked") || !strings.Contains(rec.Body.String(), `name="reason" value="the day we met"`) {
		t.Errorf("a stale override = %d, want 409 redrawing the review with its reason:\n%s", rec.Code, rec.Body)
	}
}

// proposingTranscripts proposes a key and files only what it is told to,
// refusing with refusal where one is set.
type proposingTranscripts struct {
	refusal error
	filed   [][]byte
}

func (proposingTranscripts) Propose(context.Context, string, string, []byte) (TranscriptProposal, error) {
	return TranscriptProposal{Key: "standup-key", Participants: []string{"Ada", "Bo"}, Date: "2026-10-01", Origin: "teams", Detected: "A WebVTT transcript"}, nil
}

func (s *proposingTranscripts) File(_ context.Context, _ string, body []byte, _ TranscriptProposal) (string, error) {
	if s.refusal != nil {
		return "", s.refusal
	}
	s.filed = append(s.filed, body)
	return "filed call.vtt under standup-key", nil
}

func postMultipart(t *testing.T, page *Page, target string, fields map[string]string, file string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	parts := multipart.NewWriter(&body)
	for name, value := range fields {
		_ = parts.WriteField(name, value)
	}
	if file != "" {
		w, _ := parts.CreateFormFile("transcript", "call.vtt")
		_, _ = w.Write([]byte(file))
	}
	_ = parts.Close()
	req := httptest.NewRequestWithContext(WithReader(t.Context(), "ada@acme.example"), http.MethodPost, target, &body)
	req.Header.Set("Content-Type", parts.FormDataContentType())
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, req)
	return rec
}

// A transcript is read, reviewed and filed only on its confirmed post, its
// bytes riding the review verbatim; an invalid filing redraws the review with
// what was typed, a held or unattended one is a refusal in words, and GET
// files nothing.
func TestATranscriptReviewKeepsItsFrictionOnEveryPath(t *testing.T) {
	transcripts := &proposingTranscripts{}
	page := NewPage(NewAnswers(dashboard, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))).WithTranscripts(transcripts)
	original := "WEBVTT\r\n\r\n00:00.000 --> 00:01.000\r\n<v Ada>the north field\r\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(original))

	review := postMultipart(t, page, "/transcript", map[string]string{"meeting": "sha256:aa"}, original)
	if review.Code != http.StatusOK || len(transcripts.filed) != 0 {
		t.Fatalf("review = %d, filed %d; want 200 and nothing", review.Code, len(transcripts.filed))
	}
	reviewAnatomy(t, "transcript", review.Body.String(), "/show?locator=sha256%3aaa", "File transcript")
	if !strings.Contains(html.UnescapeString(review.Body.String()), `name="body" type="hidden" value="`+encoded+`"`) {
		t.Error("the review does not carry the transcript's bytes verbatim")
	}

	if rec := getAs(t, page, "ada@acme.example", "/transcript/file"); rec.Code != http.StatusMethodNotAllowed || len(transcripts.filed) != 0 {
		t.Errorf("GET /transcript/file = %d, filed %d; want 405 and nothing", rec.Code, len(transcripts.filed))
	}

	confirmed := map[string]string{"meeting": "sha256:aa", "name": "call.vtt", "body": encoded, "key": "standup-key", "participants": "Ada, Bo, Cy", "date": "2026-10-01", "origin": "teams"}
	invalid := &proposingTranscripts{refusal: Refuse(ErrNotTranscript, "no date to file it under")}
	rec := postMultipart(t, NewPage(NewAnswers(dashboard, nil), nil).WithTranscripts(invalid), "/transcript/file", confirmed, "")
	if rec.Code != http.StatusBadRequest || len(invalid.filed) != 0 {
		t.Fatalf("an invalid filing = %d, filed %d; want 400 and nothing", rec.Code, len(invalid.filed))
	}
	for _, kept := range []string{`role="alert"`, "no date to file it under", `name="participants" value="Ada, Bo, Cy"`, `name="body" type="hidden" value="` + encoded + `"`} {
		if !strings.Contains(html.UnescapeString(rec.Body.String()), kept) {
			t.Errorf("an invalid filing redraws no %q:\n%s", kept, rec.Body)
		}
	}
	reviewAnatomy(t, "refused transcript", rec.Body.String(), "/show?locator=sha256%3aaa", "File transcript")

	for _, refused := range []struct {
		name   string
		err    error
		status int
	}{
		{"stale", Refuse(ErrHeld, "custody already holds it; nothing was overwritten"), http.StatusConflict},
		{"denied", Refuse(ErrNotAttended, "not a meeting you attended"), http.StatusForbidden},
		{"unavailable", Refuse(ErrUnavailable, "who attended it cannot be read just now; nothing was filed"), http.StatusServiceUnavailable},
	} {
		rec := postMultipart(t, NewPage(NewAnswers(dashboard, nil), nil).WithTranscripts(&proposingTranscripts{refusal: refused.err}), "/transcript/file", confirmed, "")
		if rec.Code != refused.status {
			t.Errorf("a %s filing = %d, want %d", refused.name, rec.Code, refused.status)
		}
		receipt(t, refused.name+" transcript", rec.Body.String(), "Not done", refused.err.Error(), "/show?locator=sha256%3aaa")
	}

	done := postMultipart(t, page, "/transcript/file", confirmed, "")
	if done.Code != http.StatusCreated || len(transcripts.filed) != 1 || string(transcripts.filed[0]) != original {
		t.Fatalf("filing = %d, filed %q; want the original bytes", done.Code, transcripts.filed)
	}
	receipt(t, "transcript", done.Body.String(), "Receipt", "filed call.vtt under standup-key", "/show?locator=sha256%3aaa")
}

// keptMedia is custody holding a meeting's captures as heldCaptures does and
// their bytes as heldCustody does.
type keptMedia struct {
	heldCaptures
	bytes heldCustody
}

func (k keptMedia) Media(ctx context.Context, key string) (Media, bool, error) {
	return k.bytes.Media(ctx, key)
}

// A held capture opened from its meeting's drawer is drawn beside that
// meeting's listing, its row current, headed by the meeting and what the
// capture is there, its title without the day its row drops and its source
// named as every aside names it; a key whose locator names no meeting citing
// it keeps the stored name and the front's lane.
func TestAViewedCaptureIsBesideItsMeeting(t *testing.T) {
	standup := meeting("2026-10-01 standup", "sha256:aa", "teams", "2026-10-01", "ada@acme.example")
	standup.Metadata.Inputs = []string{"sha256:rec"}
	key := "intake/teams/ktVizl.mp4"
	custody := keptMedia{
		heldCaptures{{Key: key, Source: "teams", Kind: "recording", CapturedAt: time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC), ContentHash: "sha256:rec"}},
		heldCustody{key: held("video/mp4", "....")},
	}
	page := NewPage(NewAnswers(rosteredCorpus{docs: []Document{standup}}, custody), slog.New(slog.DiscardHandler))
	body := getAs(t, page, "ada@acme.example", "/view?key="+url.QueryEscape(key)+"&locator=sha256%3aaa").Body.String()
	for _, want := range []string{
		`<h1 id="lane-title">Meetings</h1>`, `open=sha256%3Aaa" aria-current="true"`,
		`<h1 id="review-title">standup — recording</h1>`,
		`<section class="card"><h2>Record</h2><dl class="metadata"><dt>Source</dt><dd><span class="source">`, `Teams</span></dd><dt>Captured</dt>`,
		`<dt>Captured</dt><dd><time class="num" datetime="2026-10-01T09:00:00Z"`,
		`<dt>Kind</dt><dd>recording</dd><dt>Size</dt><dd><span class="num">4 B</span></dd><dt>Key</dt><dd><span class="copy id" data-copy="` + key + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the viewer beside its meeting lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `<h1 id="review-title">ktVizl.mp4</h1>`) || strings.Contains(body, `review-title">2026-10-01`) || strings.Contains(body, ">teams</span>") {
		t.Error("the viewer is headed by the stored name or the day, or names its source by its key")
	}
	for _, locator := range []string{"", "&locator=sha256%3abb"} {
		alone := getAs(t, page, "ada@acme.example", "/view?key="+url.QueryEscape(key)+locator).Body.String()
		if !strings.Contains(alone, `<h1 id="review-title">ktVizl.mp4</h1>`) || !strings.Contains(alone, `<h1 id="lane-title" class="vh">Everything</h1>`) || strings.Contains(alone, "<dt>Source</dt>") {
			t.Errorf("a key no readable meeting cites (%q) is drawn as one:\n%s", locator, alone)
		}
	}
}
