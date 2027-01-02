package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// provenanceOpen is how a meeting's provenance cards begin in its aside.
const provenanceOpen = `<section class="card" id="provenance">`

// showMeeting renders doc's page over custody, and returns the page and its
// provenance cards, the aside from them on.
func showMeeting(t *testing.T, doc Document, custody Custody) (body, drawer string) {
	t.Helper()
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{doc}}, custody), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/show?locator="+doc.Locator, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body = rec.Body.String()
	_, drawer, ok := strings.Cut(body, provenanceOpen)
	if !ok {
		t.Fatalf("the meeting draws no provenance cards:\n%s", body)
	}
	drawer, _, _ = strings.Cut(drawer, "</aside>")
	return body, drawer
}

// keepsTheRecord fails where provenance took the place of what a reader came
// for: the record's heading and its words stay in the content lane, and the
// provenance follows them in the aside.
func keepsTheRecord(t *testing.T, body string) {
	t.Helper()
	words, rail := strings.Index(body, `<article class="transcript prose">`), strings.Index(body, `<aside class="lane lane-aside show-side" aria-label="Evidence">`)
	if !strings.Contains(body, "<h1>standup</h1>") || words < 0 || rail < words || strings.Index(body, provenanceOpen) < rail {
		t.Errorf("the provenance is not in the aside after the record:\n%s", body)
	}
}

func standup(meta *Metadata) Document {
	return Document{Source: "teams", Title: "standup", Locator: "sha256:m", Markdown: "# Notes\n\nnitrogen\n", Metadata: meta}
}

// A meeting's provenance is cards in its aside, each section one: no drawer
// to open, nothing claiming a dialog, the record beside it readable.
func TestTheProvenanceIsCardsInTheAside(t *testing.T) {
	body, drawer := showMeeting(t, standup(&Metadata{Claim: provenance.Derived, Inputs: []string{"sha256:kept"}}),
		heldCaptures{{Key: "intake/teams/kept.vtt", Source: "teams", Kind: "transcript", ContentHash: "sha256:kept"}})
	keepsTheRecord(t, body)
	if !strings.HasPrefix(drawer, `<h2>Provenance</h2>`) || !strings.Contains(drawer, `<section class="card" id="kept"><h2>Captures kept as received · <span class="num">1</span></h2>`) {
		t.Errorf("the provenance is not its own cards:\n%s", drawer)
	}
	for _, banned := range []string{`class="drawer`, "Provenance, evidence and corrections", `role="dialog"`, "aria-modal", "inert", "onclick"} {
		if strings.Contains(body, banned) {
			t.Errorf("the page carries %q:\n%s", banned, body)
		}
	}
}

// A receipt binds what custody holds of a capture and nothing else: a long
// hash drawn as its id chip, its last eight characters, copied whole, never
// printed whole in the drawer, and a source, kind or
// time custody never recorded said so, none supplied.
func TestAReceiptBindsOnlyWhatCustodyHolds(t *testing.T) {
	long := "sha256:" + strings.Repeat("0123456789abcdef", 16)
	at := time.Date(2026, 10, 28, 15, 2, 0, 0, time.UTC)
	body, drawer := showMeeting(t, standup(&Metadata{Claim: provenance.Measured, Inputs: []string{long, "sha256:bare"}}), heldCaptures{
		{Key: "intake/teams/long.vtt", Source: "teams", Kind: "transcript", CapturedAt: at, ContentHash: long},
		{Key: "intake/unknown/bare", ContentHash: "sha256:bare"},
	})
	keepsTheRecord(t, body)
	whole, bare, ok := strings.Cut(drawer, `href="download?key=intake%2fteams%2flong.vtt">`)
	if !ok {
		t.Fatalf("the drawer keeps no receipt with its links:\n%s", drawer)
	}
	for _, want := range []string{
		`<dt>Kind</dt><dd>transcript</dd>`, `<dt>Captured</dt><dd><time class="num" datetime="2026-10-28T15:02:00Z" title="2026-10-28 15:02 UTC">`,
		`data-copy="` + long + `"`, `<code>89abcdef</code>`, `<a class="action" href="view?key=intake%2fteams%2flong.vtt&amp;locator=sha256%3am"><svg class="icon"`,
	} {
		if !strings.Contains(whole, want) {
			t.Errorf("the whole receipt lacks %q:\n%s", want, whole)
		}
	}
	for _, want := range []string{
		`<dt>Kind</dt><dd><span class="meta">not recorded</span></dd>`, `<dt>Source</dt><dd><span class="meta">not recorded</span></dd>`,
		`<dt>Captured</dt><dd><span class="meta">not recorded</span></dd>`, `data-copy="sha256:bare"`,
	} {
		if !strings.Contains(bare, want) {
			t.Errorf("the bare receipt lacks %q:\n%s", want, bare)
		}
	}
	if strings.Contains(drawer, "0001-01-01") || strings.Contains(bare, `<span class="chip">`) {
		t.Errorf("the bare receipt supplies a time or a source custody never recorded:\n%s", bare)
	}
	if !strings.Contains(body, ".receipt .copy code,.corrections .copy code{white-space:normal;overflow-wrap:anywhere;text-overflow:clip}") {
		t.Error("a long hash in a receipt is cut short rather than wrapped")
	}
}

// A capture the reader may not read is absent from the drawer as it is from
// every listing, neither counted nor named; what custody says, or that it
// was not asked, is said in words, and the record stays whole.
func TestAMissingCaptureLeavesTheRecordWhole(t *testing.T) {
	for name, tc := range map[string]struct {
		inputs  []string
		custody Custody
		want    string
	}{
		"none readable": {[]string{"sha256:unreadable"}, heldCaptures{{Key: "intake/teams/other.vtt", ContentHash: "sha256:other"}}, `<p class="row-state row-empty">No capture you may read is held for this record.</p>`},
		"not asked":     {[]string{"sha256:unreadable"}, nil, `<p class="row-state row-error" role="status"><span class="row-word">Not read</span><span>Which captures are held was not read here.</span>`},
		"none named":    {nil, heldCaptures{}, `<p class="row-state row-empty">This record names no capture it was assembled from.</p>`},
	} {
		t.Run(name, func(t *testing.T) {
			body, drawer := showMeeting(t, standup(&Metadata{Claim: provenance.Measured, Inputs: tc.inputs}), tc.custody)
			keepsTheRecord(t, body)
			if !strings.Contains(drawer, `Captures kept as received</h2>`+"\n"+tc.want) {
				t.Errorf("the drawer does not say %q:\n%s", tc.want, drawer)
			}
			if strings.Contains(body, "sha256:unreadable") || strings.Contains(body, "other.vtt") || strings.Contains(drawer, `<ol class="receipts">`) {
				t.Errorf("the drawer names or counts a capture not the reader's:\n%s", drawer)
			}
		})
	}
}

// A claim the record does not state is said as unknown, beside a date's
// source likewise, and a transcript yet to arrive is pending, a state and
// never a claim; each is drawn in the drawer and the record stays whole.
func TestAnUnknownClaimAndAPendingTranscriptStayReadable(t *testing.T) {
	body, drawer := showMeeting(t, standup(&Metadata{Claim: "", Date: "2026-10-28", DateClaim: "guessed", NeedsTranscript: true}), nil)
	keepsTheRecord(t, body)
	for _, want := range []string{
		`<dt>Claim</dt><dd><span class="meta">claim unknown</span></dd>`,
		`<dt>Date</dt><dd><time class="num" datetime="2026-10-28" title="2026-10-28">Oct 28` + ofYear(2026) + `</time> <span class="meta">claim unknown</span> <span class="meta">source not recorded</span></dd>`,
		`<dt>Transcript</dt><dd><span class="state-pending">Pending</span>`,
	} {
		if !strings.Contains(drawer, want) {
			t.Errorf("the drawer lacks %q:\n%s", want, drawer)
		}
	}
	if side := between(body, `<section class="card"><h2>Record</h2>`, "</section>"); strings.Contains(side, `<dt>Claim</dt>`) || !strings.Contains(side, `<dt>State</dt><dd><span class="state-pending">Needs transcript</span></dd>`) {
		t.Errorf("the record card draws the record's claim, or not its pending transcript:\n%s", body)
	}
	if strings.Contains(body, `class="claim claim-"`) || strings.Contains(body, "claim-guessed") {
		t.Errorf("an unknown claim is drawn as a mark:\n%s", body)
	}
}

// An operator's correction is an assertion, drawn apart from the record's
// own measured, derived and inferred claims, its long hash whole, and the
// drawer offers no edit or undo of custody: a change of mind is a later
// record, through the form's review.
func TestACorrectionIsAnAssertionApartFromTheRecordsClaims(t *testing.T) {
	body := getAs(t, overridePage(&recordingOverrides{}), "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	_, drawer, ok := strings.Cut(body, provenanceOpen)
	if !ok {
		t.Fatalf("no provenance:\n%s", body)
	}
	record, rest, _ := strings.Cut(drawer, `<section class="card" id="overrides">`)
	corrections, rest, _ := strings.Cut(rest, `<section class="card" id="kept">`)
	if strings.Contains(record, "operator assertion") || !strings.Contains(record, `<span class="meta">claim unknown</span>`) {
		t.Errorf("the record's claims carry an assertion:\n%s", record)
	}
	for _, want := range []string{`<span class="pill pill-warn"><span class="num">1</span> in force</span>`, "operator assertion</span> <b>prefer</b>", `<code>` + strings.Repeat("e", 8) + `</code>`, "Reason: the clean cut"} {
		if !strings.Contains(drawer, want) {
			t.Errorf("the drawer lacks %q:\n%s", want, drawer)
		}
	}
	if !strings.Contains(corrections, "operator assertion") || !strings.Contains(rest, `<section class="card chrome" id="override-form"><h2>Record a correction</h2>`+"\n"+`<form action="/override" method="post"`) {
		t.Errorf("the corrections and their form are not their own sections:\n%s", drawer)
	}
	for _, banned := range []string{"Undo", "Edit", ">Delete"} {
		if strings.Contains(drawer, banned) {
			t.Errorf("the drawer offers %q on immutable custody:\n%s", banned, drawer)
		}
	}
}

// An override review's Cancel comes back to the meeting at #provenance, its
// provenance card in the aside, by a GET that writes nothing.
func TestAnOverrideReviewReturnsToTheProvenanceWritingNothing(t *testing.T) {
	overrides := &recordingOverrides{}
	page := overridePage(overrides)
	form := url.Values{"meeting": {"sha256:aa"}, "kind": {"date"}, "anchor": {"sha256:a1"}, "date": {"2026-10-28"}, "reason": {"the day we met"}}
	review := postAs(t, page, "/override", form, nil).Body.String()
	if !strings.Contains(review, `href="/show?locator=sha256%3aaa#provenance">Cancel</a>`) {
		t.Errorf("the override review's Cancel does not come back to the provenance:\n%s", review)
	}
	if rec := getAs(t, page, "ada@acme.example", "/show?locator=sha256%3aaa"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), provenanceOpen) || len(overrides.asserted) != 0 {
		t.Errorf("going back = %d, asserted %v; want the meeting's provenance and nothing written", rec.Code, overrides.asserted)
	}
}

// The page draws no bare header: tokens.css
// paints every header Obsidian, under which the head's muted lines read at
// 1.56:1.
func TestThePageDrawsNoBareHeader(t *testing.T) {
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(source), "<header") {
		t.Error("page.html draws a bare header, which tokens.css paints Obsidian")
	}
}

// lookedUp is custody that answers a shown meeting's captures only by their
// hashes, failing the test where the page lists every holding instead.
type lookedUp struct {
	heldCaptures
	t     *testing.T
	asked *[]string
}

func (l lookedUp) Holdings(context.Context) (Holdings, error) {
	l.t.Error("the page listed every holding to show one meeting")
	return Holdings{}, nil
}

func (l lookedUp) Kept(ctx context.Context, hashes []string) ([]HeldCapture, error) {
	*l.asked = append(*l.asked, hashes...)
	return l.heldCaptures.Kept(ctx, hashes)
}

// A shown meeting looks its inputs up by hash rather than listing custody.
func TestAShownMeetingLooksItsCapturesUpByHash(t *testing.T) {
	var asked []string
	inputs := []string{"sha256:kept", "sha256:bare"}
	_, drawer := showMeeting(t, standup(&Metadata{Claim: provenance.Derived, Inputs: inputs}),
		lookedUp{heldCaptures{{Key: "intake/teams/kept.vtt", Source: "teams", Kind: "transcript", ContentHash: "sha256:kept"}}, t, &asked})
	if !slices.Equal(asked, inputs) || !strings.Contains(drawer, "view?key=intake%2fteams%2fkept.vtt") {
		t.Errorf("asked custody for %v and drew:\n%s", asked, drawer)
	}
}

// The provenance card opens on its receipt, no paragraph describing it, and
// a date a source stated reads as recorded from source, not as the
// contract's words.
func TestTheProvenanceCardReadsShort(t *testing.T) {
	_, drawer := showMeeting(t, standup(&Metadata{Claim: provenance.Derived, Date: "2026-11-23", Time: "15:59", DateClaim: provenance.Measured, DateSource: "source-provided"}), heldCaptures{})
	if !strings.HasPrefix(drawer, `<h2>Provenance</h2><dl class="receipt">`) {
		t.Errorf("the card still describes itself:\n%s", drawer)
	}
	if want := `aria-hidden="true"></span>recorded</span> <span class="meta">from source</span></dd>`; !strings.Contains(drawer, want) {
		t.Errorf("the date line lacks %q:\n%s", want, drawer)
	}
	for _, gone := range []string{"What this record rests on", "measured from", ">measured<", "source-provided"} {
		if strings.Contains(drawer, gone) {
			t.Errorf("the card still says %q:\n%s", gone, drawer)
		}
	}
}
