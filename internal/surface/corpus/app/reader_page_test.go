package app

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"

	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// The reader is one column of a source's words and an evidence rail beside
// it, which a phone stacks after the words. A desktop and a phone get the same
// HTML, so each width is the order the markup gives and the rules its sheet
// carries: the rail after the words in the document, a two-column grid that
// one width rule collapses, reading text bound to the shared 16px and 17px,
// and a matrix a phone stacks into labelled marks rather than thin columns.
func TestTheReaderDrawsAMeetingAPaperAndASlackRecordAtEitherWidth(t *testing.T) {
	meeting := Document{
		Source: "teams", Title: "trial readout", Locator: "sha256:m",
		Markdown: "# trial readout\n\n## Summary\n\nPlot 4 first.\n\n**ada@acme.example** · 00:00:01–00:00:05\nnitrogen on plot 4\n",
		Metadata: &Metadata{
			Date: "2026-10-28", DateClaim: provenance.Measured, DateSource: "graph", Claim: provenance.Derived,
			Participants: []string{"ada@acme.example"}, Sources: []string{"teams"}, Inputs: []string{"sha256:transcript"},
			Attribution: &meetingapp.AttributionMatrix{
				Invited:        meetingapp.AttributionColumn{SourceKind: "teams", IntakeID: "c1"},
				NamedAsSpeaker: meetingapp.AttributionColumn{SourceKind: "teams", IntakeID: "c1"},
				Spoke:          meetingapp.AttributionColumn{SourceKind: "teams", IntakeID: "c1"},
				People: []meetingapp.AttributionPerson{
					{Handle: "ada@acme.example", Invited: meetingapp.MarkYes, NamedAsSpeaker: meetingapp.MarkYes, Spoke: meetingapp.MarkYes},
					{Name: "Sam", Invited: meetingapp.MarkUnmatched, NamedAsSpeaker: meetingapp.MarkYes, Spoke: meetingapp.MarkNo},
				},
			},
		},
	}
	paper := Document{Source: "literature", Title: "Soil", Locator: "literature/doi/10.1/x", Markdown: "# Soil\n\n- **via:** literature\n- **link:** https://doi.org/10.1/x\n\nAn abstract, exactly as written.\n"}
	slack := Document{Source: "slack", Title: "plot 4", Locator: "slack/channels/C1/messages/1", Markdown: "# plot 4\n\n## Ada, 2026-08-04 09:30:00 UTC\n\nnitrogen & plot 4\n"}
	custody := heldCaptures{{Key: "intake/teams/t.vtt", Source: "teams", Kind: "transcript", ContentHash: "sha256:transcript"}}

	for _, test := range []struct {
		doc   Document
		words string
	}{
		{meeting, "nitrogen on plot 4"},
		{paper, "<p>An abstract, exactly as written.</p>"},
		{slack, "<p>nitrogen &amp; plot 4</p>"},
	} {
		page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{test.doc}}, custody), slog.New(slog.DiscardHandler))
		rec := getAs(t, page, "", "/show?locator="+test.doc.Locator)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", test.doc.Source, rec.Code)
		}
		body := rec.Body.String()
		words, rail := strings.Index(withoutCopied(body), test.words), strings.Index(withoutCopied(body), `<aside class="lane lane-aside show-side" aria-label="Evidence">`)
		if words < 0 || rail < words {
			t.Errorf("%s: its words are not drawn whole before the evidence rail:\n%s", test.doc.Source, body)
		}
		if !strings.Contains(body, `class="transcript prose"`) && !strings.Contains(body, `<article class="card prose">`) && !strings.Contains(body, `<li class="turn turn-person" id="picked">`) {
			t.Errorf("%s: its words are not reading text:\n%s", test.doc.Source, body)
		}
		for _, rule := range []string{
			".lane-reader{display:grid;grid-template-columns:minmax(0,1fr) 340px",
			"@media (max-width:80rem){.lane-reader{grid-template-columns:minmax(0,1fr)",
			// A word wider than a phone (a URL, a hash) breaks, never widening the page.
			".prose{font-size:var(--reading);line-height:1.65;max-width:72ch;overflow-wrap:anywhere}",
			"@media (min-width:1280px){.prose{font-size:var(--reading-wide)}}",
			// A session's turns and a library item's notes read a size under it.
			".conversation .prose,.notes .prose{font-size:14px}",
		} {
			if !strings.Contains(body, rule) {
				t.Errorf("%s: the sheet lacks %q", test.doc.Source, rule)
			}
		}
		if test.doc.Metadata == nil {
			for _, banned := range []string{`id="attribution"`, `id="recording`, "Summary</h2>"} {
				if strings.Contains(body, banned) {
					t.Errorf("%s: a document that is no meeting draws %q", test.doc.Source, banned)
				}
			}
			if !strings.Contains(body[strings.Index(body, `aria-label="Evidence"`):], "<dt>Source</dt>") {
				t.Errorf("%s: the rail does not carry its source facts:\n%s", test.doc.Source, body)
			}
			continue
		}
		summary, transcript := strings.Index(body, `id="source-summary"`), strings.Index(body, `<article class="transcript prose">`)
		if summary < 0 || transcript < summary {
			t.Errorf("the source's summary is not drawn before the transcript:\n%s", body)
		}
		for _, want := range []string{
			// No capture names the summary's writer: attributed to the source
			// without inventing which.
			`<span class="summary-source" title="Written by the source, which this record does not name"><svg class="icon icon-other"`,
			// A bare name is its own tag, never folded into a handle, and
			// links to the meetings naming it.
			`<li><a class="person ev-heard"` + personColour("Sam") + ` href="meetings?participant=Sam" title="A speaker&#39;s name in the transcript, matched to nobody"><span class="vh">A speaker&#39;s name in the transcript, matched to nobody: </span>Sam</a></li>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the meeting lacks %q:\n%s", want, body)
			}
		}
		// A recording is extra: none held draws no player and says nothing.
		if strings.Contains(body, "<audio") || strings.Contains(body, "<video") || strings.Contains(body, `id="recording-absent"`) {
			t.Errorf("a meeting with no recording drew a player or its absence:\n%s", body)
		}
		if seeks := strings.Contains(body, `src="/page.js"`); !seeks {
			t.Errorf("the transcript loses the script that seeks and copies")
		}
	}
}

// A name the matrix shows grants nothing: a reader the meeting names only as
// a bare name gets the same 404 as a locator nobody holds, and no word of it.
func TestABareNameInTheMatrixGrantsNoRead(t *testing.T) {
	doc := meeting("readout", "sha256:r", "teams", "2026-10-28", "ada@acme.example")
	doc.Metadata.Attribution = &meetingapp.AttributionMatrix{People: []meetingapp.AttributionPerson{{Name: "sam@acme.example", Spoke: meetingapp.MarkYes}}}
	page := NewPage(NewAnswers(rosteredCorpus{docs: []Document{doc}}, nil), slog.New(slog.DiscardHandler))
	named, absent := getAs(t, page, "sam@acme.example", "/show?locator=sha256:r"), getAs(t, page, "sam@acme.example", "/show?locator=sha256:none")
	if named.Code != http.StatusNotFound || named.Body.String() != absent.Body.String() {
		t.Errorf("a bare name read the meeting: %d %q, absent %q", named.Code, named.Body.String(), absent.Body.String())
	}
}

// A meeting is linked with another by the correction form's link kind, or
// from the merge review's pairs: its page draws no guided link of its own.
func TestAMeetingPageDrawsNoGuidedLink(t *testing.T) {
	meeting := Document{Source: "teams", Title: "trial", Locator: "sha256:m", Markdown: "# trial\n", Metadata: &Metadata{Date: "2026-10-28"}}
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{meeting}}, nil), slog.New(slog.DiscardHandler))
	if body := getAs(t, page, "ada@acme.example", "/show?locator=sha256:m").Body.String(); strings.Contains(body, "Link with another meeting") || strings.Contains(body, "/merge-review/link") {
		t.Errorf("a meeting's page offers the guided link:\n%s", body)
	}
}
