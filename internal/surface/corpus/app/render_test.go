package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/platform/web"
)

// ofYear is what web.PrettyDate adds to a date outside today's year, so a
// fixture's fixed date reads the same in any year the tests run.
func ofYear(year int) string {
	if year == time.Now().Year() {
		return ""
	}
	return ", " + strconv.Itoa(year)
}

func TestShowRendersADocumentsMarkdownWithItsScriptStripped(t *testing.T) {
	doc := Document{Source: "slack", Title: "trial", Locator: "slack/channels/C1/messages/1", Markdown: "# Plot 4\n\nnitrogen **up**\n\n<script>alert(1)</script>\n\n<img src=x onerror=alert(2)>\n\n[click](javascript:alert(3))\n"}
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{doc}}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/show?locator="+doc.Locator, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"<h1>trial</h1>", "<strong>up</strong>", `href="/download?locator=`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q:\n%s", want, body)
		}
	}
	// The title is drawn once, as the page's heading: the markdown's own is
	// left out of the body, and kept, escaped, only in what the button copies.
	if strings.Count(body, "Plot 4") != 1 || strings.Contains(body, "<h1>Plot 4") {
		t.Errorf("the markdown's title is drawn beside the page's:\n%s", body)
	}
	_, copied, _ := strings.Cut(body, `data-copy="# Plot 4`)
	copied, drawn, _ := strings.Cut(copied, `"`)
	body = strings.Replace(body, copied, "", 1)
	if !strings.Contains(copied, "&lt;script&gt;") || !strings.Contains(drawn, "Copy as Markdown") {
		t.Errorf("the canonical markdown is not what the button copies, escaped:\n%s", copied)
	}
	for _, banned := range []string{"<script>alert", "onerror", "javascript:"} {
		if strings.Contains(body, banned) {
			t.Errorf("page carries %q:\n%s", banned, body)
		}
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "default-src 'none'; script-src 'self' https://cdnjs.cloudflare.com/ajax/libs/KaTeX/0.16.11/; style-src 'unsafe-inline' https://cdnjs.cloudflare.com/ajax/libs/KaTeX/0.16.11/; font-src https://cdnjs.cloudflare.com/ajax/libs/KaTeX/0.16.11/; form-action 'self'; connect-src 'self'; media-src 'self'; frame-src 'self'; img-src data: 'self'" {
		t.Errorf("CSP %q", got)
	}
}

func TestShowAnUnreadableLocatorIsNotFound(t *testing.T) {
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{slackDoc()}}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/show?locator=slack/channels/C2/messages/9", nil))
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "<html") {
		t.Fatalf("status %d, body %q", rec.Code, rec.Body.String())
	}
}

// A meeting's sidebar says what kind of claim each thing is, whose summary it
// carries, who may read it, and which held captures it was assembled from.
func TestShowDrawsAMeetingsSidebarBesideTheBody(t *testing.T) {
	doc := Document{Source: "teams", Title: "standup", Locator: "sha256:m", Markdown: "---\nmarioNote: \"sha256:df1b\"\n---\n\n# Notes\n\n## Summary\n\nPlot **4** first.\n\n**Ada** · 00:00:01–00:00:05\nnitrogen\n", Metadata: &Metadata{
		Date: "2026-10-01", DateSource: "filename-parsed", DateClaim: provenance.Inferred,
		Participants: []string{"ada@acme.example", "bo@acme.example"}, Sources: []string{"teams"}, Claim: provenance.Derived,
		SummaryBy: "granular", Inputs: []string{"sha256:kept"},
	}}
	custody := heldCaptures{{Key: "intake/teams/kept.vtt", Source: "teams", Kind: "transcript", ContentHash: "sha256:kept"}, {Key: "intake/teams/other.vtt", Source: "teams", Kind: "transcript", ContentHash: "sha256:other"}, {Key: "intake/teams/call.mp4", Source: "teams", Kind: "recording", ContentHash: "sha256:call"}}
	doc.Metadata.Inputs = append(doc.Metadata.Inputs, "sha256:call")
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{doc}}, custody), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/show?locator="+doc.Locator, nil))
	body := rec.Body.String()
	article, aside := strings.Index(body, `<article class="transcript prose">`), strings.Index(body, `<aside class="lane lane-aside show-side" aria-label="Evidence">`)
	if article < 0 || aside < article || !strings.Contains(body, `<div class="lane-reader">`) {
		t.Fatalf("no sidebar beside the body:\n%s", body)
	}
	sidebar := body[aside:]
	for _, want := range []string{
		// The date alone: its claim and source are the provenance drawer's.
		`<dt>Date</dt><dd><time class="num" datetime="2026-10-01" title="2026-10-01">`,
		`<dt>Source</dt><dd><span class="source"><svg class="icon icon-teams"`, "</svg>Teams</span></dd>",
		`<dt>Participants</dt><dd><ul class="people"><li><a class="person ev-attendee"` + personColour("ada@acme.example") + ` href="meetings?participant=ada%40acme.example" title="On the attendee list"><span class="vh">On the attendee list: </span>ada@acme.example</a></li><li><a class="person ev-attendee"` + personColour("bo@acme.example") + ` href="meetings?participant=bo%40acme.example"`,
		`<aside class="lane lane-aside show-side" aria-label="Evidence">` + "\n" + `<section class="actions chrome" aria-label="Actions"><button class="action pick-open" type="button" value="sha256:m"`, `<a class="action copy-md" href="/download?locator=sha256%3am" data-copy=`, "</svg>Download markdown</a>",
	} {
		if !strings.Contains(sidebar, want) {
			t.Errorf("sidebar lacks %q:\n%s", want, sidebar)
		}
	}
	// The listing it was opened from lies beside it; the reader is its lane.
	reader := body[strings.Index(body, `<div class="lane-reader">`):]
	header := body[strings.Index(body, `<div class="lane-reader">`):article]
	for _, want := range []string{
		`<a class="lane-close chrome" href="meetings?month=2026-10" aria-label="Close" title="Close (Esc)">`,
		// The summary's writer is a source mark in the corner, as the
		// recording's is, its provenance sentence the mark's title.
		`<section class="card summary" aria-labelledby="source-summary"><div class="section-head"><h2 id="source-summary">Summary</h2><span class="summary-source" title="Written by granular, the source"><svg class="icon icon-other"`,
		`<span class="vh">Written by granular, the source</span></span></div><div class="prose"><p>Plot <strong>4</strong> first.</p>`,
		`<video id="recording" controls preload="metadata" src="media?key=intake%2fteams%2fcall.mp4"></video>`, `<div class="doc-head"><h1>standup</h1>`,
	} {
		if !strings.Contains(header, want) {
			t.Errorf("header lacks %q:\n%s", want, header)
		}
	}
	// The date, the people and the sources are the aside's alone, and the
	// record's own claim is the provenance drawer's.
	for _, gone := range []string{`class="when-line"`, `class="pills"`, " attendees</span>"} {
		if strings.Contains(header, gone) {
			t.Errorf("header still draws %q", gone)
		}
	}
	if record := between(sidebar, `<section class="card"><h2>Record</h2>`, "</section>"); strings.Contains(record, "<dt>Claim</dt>") || strings.Contains(sidebar, "<dt>Attendees</dt>") || strings.Contains(sidebar, `id="attribution"`) {
		t.Errorf("the sidebar still draws the record's claim, its attendees apart, or the matrix:\n%s", sidebar)
	}
	for _, banned := range []string{"who can read this", "none carried", "readonly", "Notes", "sha256:df1b\n", `name="query"`} {
		if strings.Contains(withoutCopied(reader), banned) {
			t.Errorf("the page draws %q:\n%s", banned, body)
		}
	}
	if strings.Index(header, "<video") > strings.Index(header, "source-summary") || strings.Contains(header, "<h2>standup") || strings.Contains(sidebar, ">Back<") {
		t.Errorf("the header keeps its h2 or the sidebar its Back link:\n%s", body)
	}
	// The captures it was assembled from are the provenance cards' in the
	// aside, each a receipt of what custody holds and no more: a time it
	// never recorded is said so.
	_, drawer, _ := strings.Cut(sidebar, provenanceOpen)
	for _, want := range []string{
		"Captures kept as received · <span class=\"num\">2</span>", `<dt>Kind</dt><dd>transcript</dd>`, `<dt>Source</dt><dd><span class="chip"><svg class="icon icon-teams"`,
		`<dt>Captured</dt><dd><span class="meta">not recorded</span></dd>`, `<span class="copy id" data-copy="sha256:kept"`,
		`<a class="action" href="view?key=intake%2fteams%2fkept.vtt&amp;locator=sha256%3am">`, `<a class="action" href="download?key=intake%2fteams%2fkept.vtt">`,
	} {
		if !strings.Contains(drawer, want) {
			t.Errorf("the drawer lacks %q:\n%s", want, drawer)
		}
	}
	if strings.Contains(drawer, "0001-01-01") {
		t.Errorf("the drawer supplies a time custody never recorded:\n%s", drawer)
	}
	if strings.Contains(body, "other.vtt") {
		t.Errorf("the sidebar keeps a capture the meeting does not cite:\n%s", body)
	}
	// A turn is styled by its markdown shape, only its speaker coloured on the server.
	if !strings.Contains(body, "<article class=\"transcript prose\">") || !strings.Contains(body, "<p><strong class=\"speaker\" style=\"color:"+string(web.SpeakerColour("Ada"))+"\">Ada</strong> · 00:00:01–00:00:05\nnitrogen</p>") || !strings.Contains(body, ".transcript p:has(> strong:first-child){white-space:pre-line;margin:0 0 14px") {
		t.Errorf("the turn is not drawn as its markdown's paragraph:\n%s", body)
	}
}

// A paper's or feed entry's sidebar is its source and the link its header
// states; it carries no meeting's claim or attendees.
func TestShowDrawsALiteratureSourceAndLink(t *testing.T) {
	doc := Document{Source: "literature", Title: "Soil", Locator: "literature/doi/10.1/x", Markdown: "# Soil\n\n- **via:** literature\n- **link:** https://doi.org/10.1/x\n\nAbstract.\n"}
	body := showBody(t, doc)
	for _, want := range []string{`<dt>Source</dt><dd><span class="source"><svg class="icon icon-literature"`, "</svg>Literature</span></dd>", `<dt>Link</dt><dd><a class="clamp-1" href="https://doi.org/10.1/x" title="https://doi.org/10.1/x">doi.org/10.1/x</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q:\n%s", want, body)
		}
	}
	for _, banned := range []string{"<dt>Claim</dt>", "<dt>Attendees</dt>", "Captures kept as received", "<dt>via</dt>", "<li><strong>link:"} {
		if strings.Contains(body, banned) {
			t.Errorf("page carries %q:\n%s", banned, body)
		}
	}
}

// A document's frontmatter, title and the list of fields under it are its
// sidebar's: a DOI is drawn as the DOI itself, to copy, and a link stays one.
func TestShowDrawsADocumentsFieldsInTheSidebar(t *testing.T) {
	doc := Document{Source: "zotero", Title: "Soil", Locator: "zotero/ABC", Markdown: "---\ntitle: \"Soil\"\nauthors:\n  - \"Doe, Jo\"\n  - \"Roe, Al\"\ndoi: \"10.1/x\"\nextracted: true\n---\n\n# Soil\n\n- **link:** https://example.org/soil\n\nWords.\n"}
	body := showBody(t, doc)
	_, article, _ := strings.Cut(body, `<article class="card prose">`)
	article, aside, _ := strings.Cut(article, "</article>")
	if strings.TrimSpace(article) != "<p>Words.</p>" {
		t.Errorf("the body keeps more than its words: %q", article)
	}
	for _, want := range []string{
		"<dt>Authors</dt><dd>Doe, Jo; Roe, Al</dd>",
		`<dt>DOI</dt><dd><span class="copy" data-copy="10.1/x" title="10.1/x" role="button" tabindex="0" aria-label="Copy 10.1/x"><code>10.1/x</code>`,
		`<dt>Link</dt><dd><a class="clamp-1" href="https://example.org/soil" title="https://example.org/soil">example.org/soil</a></dd>`,
	} {
		if !strings.Contains(aside, want) {
			t.Errorf("the sidebar lacks %q:\n%s", want, aside)
		}
	}
	if strings.Contains(aside, "<dt>title</dt>") || strings.Contains(aside, "doi.org") {
		t.Errorf("the sidebar repeats the title or links the DOI:\n%s", aside)
	}
}

// A meeting with no summary and no recording draws neither, and says
// nothing of the recording: one is extra, never missing.
func TestShowDrawsNoSummaryOrPlayerAMeetingLacks(t *testing.T) {
	body := showBody(t, Document{Source: "teams", Title: "standup", Locator: "sha256:m", Markdown: "# standup\n\nNo transcript captured for this meeting yet.\n", Metadata: &Metadata{Claim: provenance.Measured, Date: "2026-10-01", DateClaim: provenance.Measured, DateSource: "graph"}})
	for _, banned := range []string{"Summary</h2>", "<video", "<audio", "none carried", `id="recording-absent"`, "recording is held"} {
		if strings.Contains(body, banned) {
			t.Errorf("the page draws %q:\n%s", banned, body)
		}
	}
	if want := `<dt>Date</dt><dd><time class="num" datetime="2026-10-01" title="2026-10-01">Oct 1` + ofYear(2026) + `</time> <span class="claim claim-measured"><span class="claim-glyph" aria-hidden="true"></span>recorded</span> <span class="meta">from graph</span></dd>`; !strings.Contains(body, want) {
		t.Errorf("the date does not carry its claim's mark and word:\n%s", body)
	}
}

func TestCutSummaryEndsAtTheFirstTurnOrTheNoteOfNone(t *testing.T) {
	for _, test := range []struct{ body, summary, rest string }{
		{"## Summary\n\nPlot **4**.\n\n**Ada** · 00:00:01–00:00:05\nhi\n", "\nPlot **4**.\n\n", "**Ada** · 00:00:01–00:00:05\nhi\n"},
		{"## Summary\n\nPlot 4.\n\n**Ada**\nhi\n", "\nPlot 4.\n\n", "**Ada**\nhi\n"},
		{"## Summary\n\nPlot 4.\n\nNo transcript captured for this meeting yet.\n", "\nPlot 4.\n\n", "No transcript captured for this meeting yet.\n"},
		{"**Ada**\nhi\n", "", "**Ada**\nhi\n"},
	} {
		if summary, rest := cutSummary(test.body); summary != test.summary || rest != test.rest {
			t.Errorf("cutSummary(%q) = %q, %q", test.body, summary, rest)
		}
	}
}

// A meeting's body opens at its title: its frontmatter is the sidebar's, and
// a block never closed is not frontmatter, so it is drawn whole.
func TestRenderMarkdownLeavesOutFrontmatter(t *testing.T) {
	for _, test := range []struct{ name, source, want, banned string }{
		{"with", "---\nmarioNote: \"sha256:df1b\"\n---\n\n# Standup\n", "<h1>Standup</h1>", "sha256"},
		{"without", "# Standup\n\n---\n\nmarioNote: kept\n", "marioNote: kept", ""},
		{"unterminated", "---\nmarioNote: kept\n\n# Standup\n", "marioNote: kept", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			rendered, err := renderMarkdown(test.source)
			if err != nil {
				t.Fatal(err)
			}
			got := string(rendered)
			if !strings.Contains(got, test.want) || (test.banned != "" && strings.Contains(got, test.banned)) {
				t.Errorf("rendered %q", got)
			}
			if test.name == "with" && !strings.HasPrefix(got, "<h1>") {
				t.Errorf("the body does not open at its title: %q", got)
			}
		})
	}
}

type heldCaptures []HeldCapture

func (h heldCaptures) Holdings(context.Context) (Holdings, error)         { return Holdings{Captures: h}, nil }
func (heldCaptures) Object(context.Context, string) ([]byte, bool, error) { return nil, false, nil }
func (h heldCaptures) Kept(_ context.Context, hashes []string) ([]HeldCapture, error) {
	var kept []HeldCapture
	for _, capture := range h {
		if slices.Contains(hashes, capture.ContentHash) {
			kept = append(kept, capture)
		}
	}
	return kept, nil
}
func (heldCaptures) Media(context.Context, string) (Media, bool, error) { return Media{}, false, nil }

// The page draws on the shared sheet branded cappy's, not the layout's legacy
// brand, its azure never written down but read as a token, its fonts the
// shared sheet's and fetched from nowhere, with no inline style or
// inline script, and each claim drawn as the shared mark, its shape and its
// word, which the page's own sheet never restyles.
func TestThePageDrawsOnCappysTokenSheet(t *testing.T) {
	sheet, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, brand := range []string{"--lime", "--obsidian", "--paper", "2998ED", "2998ed", "1a6fb0", "1A6FB0", "@import", "url(", "@font-face"} {
		if bytes.Contains(sheet, []byte(brand)) {
			t.Errorf("the page's sheet carries %s", brand)
		}
	}
	doc := Document{Source: "teams", Title: "standup", Locator: "sha256:m", Markdown: "# Notes\n", Metadata: &Metadata{Claim: provenance.Measured}}
	body := showBody(t, doc)
	if !strings.Contains(body, string(web.Shared("cappy"))) {
		t.Error("the page does not draw the shared sheet branded cappy's")
	}
	if strings.Contains(body, "style=") || inlineScript(body) {
		t.Errorf("the page carries an inline style or an inline script:\n%s", body)
	}
	for _, own := range []string{".claim", ".dot", ".dashed", ".button", "\nbutton{", "\nbutton,", ".quiet"} {
		if bytes.Contains(sheet, []byte(own)) {
			t.Errorf("the page's own sheet restyles the shared %s", own)
		}
	}
	if fonts := regexp.MustCompile(`font(?:-size)?:[^;}]*?\b(\d+)px`).FindAllSubmatch(sheet, -1); len(fonts) == 0 {
		t.Error("the page's sheet sets no font size")
	} else {
		for _, f := range fonts {
			if px, _ := strconv.Atoi(string(f[1])); px < 12 {
				t.Errorf("the page labels something at %dpx, under 12: %s", px, f[0])
			}
		}
	}
}

// alias is the token name declaration name reads, as var(--x) declares it.
func TestShowDrawsNoMeetingMetadataForADocumentWithout(t *testing.T) {
	if body := showBody(t, slackDoc()); strings.Contains(body, "<dt>Claim</dt>") || strings.Contains(body, "<dt>Link</dt>") {
		t.Errorf("a document without metadata or a link drew either:\n%s", body)
	}
}

// scriptTag is the page's one script element, page.js loaded deferred.
const scriptTag = `<script src="/page.js" defer></script>`

// inlineScript reports a script element on a page other than its one
// scriptTag, which the CSP would refuse and the page must not need.
func inlineScript(body string) bool {
	return strings.Count(body, "<script") != 1 || !strings.Contains(body, scriptTag)
}

// The page's one script is plain JavaScript served from its own listener,
// and does four things: a data-copy element copies its value when clicked,
// a turn's start time seeks the recording, and the query line's palette
// completes what is typed (TestTheQueryLineWiresItsPaletteToTheReadersDiscoveryAnswer),
// its field tokens drawn as pills (TestTheQueryLinesPillsNameExactlyTheParsersFields), and a
// filter form sends itself on change (TestEveryFilterFormSendsOnChangeAndKeepsItsButtonWithoutScript).
// A dropped transcript lands in the native input, so the script only marks
// the drop zone it is dragged over and never reads what is dropped.
func TestThePageServesItsOneScript(t *testing.T) {
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{slackDoc()}}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/page.js", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("status %d, headers %v", rec.Code, rec.Header())
	}
	for _, want := range []string{"[data-copy]", "navigator.clipboard.writeText", "[data-seek]", "player.currentTime", `event.key === "Escape"`, `drop.setAttribute("data-over", "")`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("page.js lacks %q", want)
		}
	}
	for _, gone := range []string{"dataTransfer"} {
		if strings.Contains(rec.Body.String(), gone) {
			t.Errorf("page.js reads the drop: %q", gone)
		}
	}
	if body := showBody(t, slackDoc()); inlineScript(body) || !strings.Contains(body, `<a class="action copy-md" href="/download?locator=slack%2fchannels%2fC1%2fmessages%2f1" data-copy="nitrogen on plot 4"`) {
		t.Errorf("the page does not load page.js alone, or offers nothing to copy:\n%s", body)
	}
}

// Every source the page names is drawn with its own icon from one set, and a
// source the set does not know with the neutral one.
func TestEverySourceThePageListsHasAnIcon(t *testing.T) {
	icon := func(source string) string {
		var b strings.Builder
		if err := pageTemplate.ExecuteTemplate(&b, "source-icon", source); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	other := icon("zoom")
	if !strings.Contains(other, "icon-other") {
		t.Errorf("an unknown source is not drawn neutral: %s", other)
	}
	sources := []string{"slack", "zotero", "meeting", "feed", "literature", "hubspot", "link"}
	drawn := map[string]string{}
	for _, source := range sources {
		got := icon(source)
		if !strings.Contains(got, "icon-"+source) || got == other {
			t.Errorf("%s has no icon of its own: %s", source, got)
		}
		if was, ok := drawn[got]; ok {
			t.Errorf("%s draws %s's icon", source, was)
		}
		drawn[got] = source
	}
	var docs []Document
	for _, source := range sources {
		docs = append(docs, Document{Source: source, Title: source, Locator: source + "/1", Markdown: "# " + source + "\n"})
	}
	page := NewPage(NewAnswers(&fakeCorpus{docs: docs}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	for _, source := range sources {
		if source != "meeting" && !strings.Contains(rec.Body.String(), "icon-"+source) {
			t.Errorf("the front page lists %s without its icon", source)
		}
	}
	if body := showBody(t, Document{Source: "teams", Title: "standup", Locator: "sha256:m", Markdown: "# Notes\n", Metadata: &Metadata{}}); !strings.Contains(body, "icon-meeting") {
		t.Error("/show names a meeting without its icon")
	}
}

// withoutCopied is body without the markdown the copy button carries.
func withoutCopied(body string) string {
	before, rest, ok := strings.Cut(body, `class="action copy-md"`)
	if !ok {
		return body
	}
	_, after, _ := strings.Cut(rest, `title="Copy the canonical Markdown"`)
	return before + after
}

func showBody(t *testing.T, doc Document) string {
	t.Helper()
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{doc}}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/show?locator="+doc.Locator, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	return rec.Body.String()
}

// A printed document is the PDF a reader takes away: the page's chrome stays
// on screen, and the CSP is unchanged because the rules are inline. Forms and
// chrome go however a component draws them — .search, .filters and
// .show-side .card each name a display that outranks a bare selector — so
// the rule that hides them must win over every one.
func TestShowPrintsTheDocumentWithoutThePagesChrome(t *testing.T) {
	doc := slackDoc()
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{doc}}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/show?locator="+doc.Locator, nil))
	body := rec.Body.String()
	_, rules, ok := strings.Cut(body, "@media print{")
	if !ok || !strings.Contains(body, `<section class="actions chrome"`) {
		t.Fatalf("page carries no print rules or no chrome to hide:\n%s", body)
	}
	for _, want := range []string{".shell-header,.shell-rail{display:none}", "form,.chrome,.menu{display:none!important}", "h1,h2,h3,h4{break-after:avoid", "pre,table,blockquote{break-inside:avoid"} {
		if !strings.Contains(rules, want) {
			t.Errorf("print rules lack %q", want)
		}
	}
}

// streamedCustody holds one recording and answers it only as a stream: a
// handler that reads it whole through Object fails the test.
type streamedCustody struct{ t *testing.T }

const recordingKey = "intake/teams/recording.mp4"

func (c streamedCustody) Holdings(context.Context) (Holdings, error) {
	return Holdings{Captures: []HeldCapture{{Key: recordingKey, Source: "teams", Kind: "recording"}}}, nil
}

func (c streamedCustody) Kept(context.Context, []string) ([]HeldCapture, error) { return nil, nil }

func (c streamedCustody) Object(context.Context, string) ([]byte, bool, error) {
	c.t.Error("the recording was read whole")
	return nil, false, nil
}

func (c streamedCustody) Media(_ context.Context, key string) (Media, bool, error) {
	if key != recordingKey {
		return Media{}, false, nil
	}
	blob := objectstore.Blob{ReadSeekCloser: closed{strings.NewReader("0123456789")}, Size: 10, Generation: "1", Modified: time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)}
	return Media{Blob: blob, MediaType: "video/mp4"}, true, nil
}

type closed struct{ *strings.Reader }

func (closed) Close() error { return nil }

// /media serves a recording in whatever range the browser asks, and /download
// hands the same stream over as a file.
func TestMediaServesARecordingsRanges(t *testing.T) {
	page := NewPage(NewAnswers(&fakeCorpus{}, streamedCustody{t}), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	for _, test := range []struct {
		name, target, rangeHeader string
		status                    int
		body, contentRange        string
	}{
		{name: "whole", target: "/media?key=" + recordingKey, status: http.StatusOK, body: "0123456789"},
		{name: "partial", target: "/media?key=" + recordingKey, rangeHeader: "bytes=2-5", status: http.StatusPartialContent, body: "2345", contentRange: "bytes 2-5/10"},
		{name: "open-ended", target: "/media?key=" + recordingKey, rangeHeader: "bytes=7-", status: http.StatusPartialContent, body: "789", contentRange: "bytes 7-9/10"},
		{name: "suffix", target: "/media?key=" + recordingKey, rangeHeader: "bytes=-3", status: http.StatusPartialContent, body: "789", contentRange: "bytes 7-9/10"},
		{name: "unsatisfiable", target: "/media?key=" + recordingKey, rangeHeader: "bytes=20-30", status: http.StatusRequestedRangeNotSatisfiable, contentRange: "bytes */10"},
		{name: "not held", target: "/media?key=intake/teams/other.mp4", status: http.StatusNotFound},
		{name: "download", target: "/download?key=" + recordingKey, status: http.StatusOK, body: "0123456789"},
		{name: "download resumed", target: "/download?key=" + recordingKey, rangeHeader: "bytes=8-", status: http.StatusPartialContent, body: "89", contentRange: "bytes 8-9/10"},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, test.target, nil)
			if test.rangeHeader != "" {
				req.Header.Set("Range", test.rangeHeader)
			}
			rec := httptest.NewRecorder()
			page.Handler().ServeHTTP(rec, req)
			if rec.Code != test.status {
				t.Fatalf("status = %d, want %d", rec.Code, test.status)
			}
			if got := rec.Header().Get("Content-Range"); got != test.contentRange {
				t.Errorf("Content-Range = %q, want %q", got, test.contentRange)
			}
			if test.status/100 != 2 {
				return
			}
			if rec.Body.String() != test.body {
				t.Errorf("body = %q, want %q", rec.Body.String(), test.body)
			}
			download := strings.HasPrefix(test.target, "/download")
			wantType := map[bool]string{false: "video/mp4", true: "application/octet-stream"}[download]
			if got := rec.Header().Get("Content-Type"); got != wantType {
				t.Errorf("Content-Type = %q, want %q", got, wantType)
			}
			if got := rec.Header().Get("Content-Disposition"); strings.HasPrefix(got, "attachment") != download {
				t.Errorf("Content-Disposition = %q", got)
			}
			if rec.Header().Get("ETag") != `"1"` || rec.Header().Get("Last-Modified") != "Thu, 01 Oct 2026 09:00:00 GMT" || rec.Header().Get("Accept-Ranges") != "bytes" {
				t.Errorf("headers = %v, want an ETag, Last-Modified and Accept-Ranges", rec.Header())
			}
		})
	}
}

// The page's tab is named Corpus | Cappy under cappy's mark.
func TestThePageHeadCarriesItsTitleAndFavicon(t *testing.T) {
	body := showBody(t, slackDoc())
	head, _, _ := strings.Cut(body, "</head>")
	for _, want := range []string{"<title>Corpus | Cappy</title>", `<link rel="icon" href="data:image/svg&#43;xml;base64,`} {
		if !strings.Contains(head, want) {
			t.Errorf("the page's head lacks %q:\n%s", want, head)
		}
	}
}

// A meeting's people are one Participants entry, a tag each, strongest
// evidence first: the attendee list (a link to their meetings where it holds
// a handle), a handle heard speaking, a bare name heard, the filer's naming
// alone. A Granular origin is tagged beside the source; with nobody named,
// the entry says so rather than drawing nothing.
func TestShowDrawsAMeetingsPeopleAsTagsByEvidence(t *testing.T) {
	doc := Document{Source: "local-file", Title: "standup", Locator: "sha256:m", Markdown: "# Notes\n", Metadata: &Metadata{
		Origin: OriginGranular,
		Named:  &meetingapp.FilerNamed{People: []string{"Cy", "Ada"}, Claim: meetingapp.FilerAsserted},
		Attribution: &meetingapp.AttributionMatrix{People: []meetingapp.AttributionPerson{
			{Name: "Sam", Spoke: meetingapp.MarkYes},
			{Handle: "bo@acme.example", NamedAsSpeaker: meetingapp.MarkYes},
			{Handle: "ada@acme.example", Name: "Ada", Invited: meetingapp.MarkYes, Spoke: meetingapp.MarkYes},
			{Handle: "kit@acme.example", Name: "Kit Rook", Invited: meetingapp.MarkYes, Spoke: meetingapp.MarkYes, MatchedBy: "address"},
			{Name: "Guest", Invited: meetingapp.MarkYes},
		}},
	}}
	body := showBody(t, doc)
	for _, want := range []string{
		`</svg>Local file</span> <span class="tag" title="The origin its transcript's filer recorded: a label, granting nothing">Granular</span></dd>`,
		`<dt>Participants</dt><dd><ul class="people">` +
			`<li><a class="person ev-attendee"` + personColour("Ada") + ` href="meetings?participant=ada%40acme.example" title="On the attendee list, and heard speaking"><span class="vh">On the attendee list, and heard speaking: </span>Ada</a></li>` +
			`<li><a class="person ev-attendee"` + personColour("Kit Rook") + ` href="meetings?participant=kit%40acme.example" title="On the attendee list, and heard speaking, the transcript&#39;s name matched by address"><span class="vh">On the attendee list, and heard speaking, the transcript&#39;s name matched by address: </span>Kit Rook</a></li>` +
			`<li><a class="person ev-attendee"` + personColour("Guest") + ` href="meetings?participant=Guest" title="On the attendee list"><span class="vh">On the attendee list: </span>Guest</a></li>` +
			`<li><a class="person ev-speaker"` + personColour("bo@acme.example") + ` href="meetings?participant=bo%40acme.example" title="Heard speaking, matched by handle; not on the attendee list"><span class="vh">Heard speaking, matched by handle; not on the attendee list: </span>bo@acme.example</a></li>` +
			`<li><a class="person ev-heard"` + personColour("Sam") + ` href="meetings?participant=Sam" title="A speaker&#39;s name in the transcript, matched to nobody"><span class="vh">A speaker&#39;s name in the transcript, matched to nobody: </span>Sam</a></li>` +
			`<li><a class="person ev-filer"` + personColour("Cy") + ` href="meetings?participant=Cy" title="Named by the filer alone: not an attendee, granting nothing"><span class="vh">Named by the filer alone: not an attendee, granting nothing: </span>Cy</a></li>` +
			// A name is never matched to a handle, so the filer's Ada is her own tag.
			`<li><a class="person ev-filer"` + personColour("Ada") + ` href="meetings?participant=Ada" title="Named by the filer alone: not an attendee, granting nothing"><span class="vh">Named by the filer alone: not an attendee, granting nothing: </span>Ada</a></li></ul></dd>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the record lacks %q:\n%s", want, body)
		}
	}
	for _, gone := range []string{`id="attribution"`, "Participants and speakers", `class="matrix"`, "<dt>Named by the filer</dt>"} {
		if strings.Contains(body, gone) {
			t.Errorf("the page still draws %q", gone)
		}
	}
	// A model's proposal of the names is the provenance drawer's to say, not
	// the record's.
	doc.Metadata.Named = &meetingapp.FilerNamed{People: []string{"Cy"}, Claim: meetingapp.FilerInferred, Model: "anthropic/claude-haiku-4.5"}
	body = showBody(t, doc)
	record, drawer, _ := strings.Cut(body, `id="provenance"`)
	if strings.Contains(record, "proposed by") || !strings.Contains(drawer, `<dt>Named</dt><dd><span class="claim claim-inferred">`) || !strings.Contains(drawer, "proposed by anthropic/claude-haiku-4.5, confirmed by the filer") {
		t.Errorf("the model's proposal is not the drawer's alone:\n%s", body)
	}
	// Every tag's link finds its meeting, whoever it names.
	doc.Metadata.Date = "2026-10-01"
	for _, name := range []string{"Sam", "Guest", "bo@acme.example", "Cy"} {
		if body := indexBody(t, "/meetings?month=2026-10&participant="+url.QueryEscape(name), doc); !strings.Contains(body, "open=sha256%3Am") {
			t.Errorf("/meetings?participant=%s does not list the meeting naming them:\n%s", name, body)
		}
	}
	// Speakers nobody named are counted, not drawn as people nor dropped.
	doc.Metadata = &Metadata{Attribution: &meetingapp.AttributionMatrix{Unnamed: 2}}
	if body := showBody(t, doc); !strings.Contains(body, `<span class="meta">Unknown: no list names anybody</span> <span class="meta">2 unnamed speakers</span>`) {
		t.Errorf("a meeting's unnamed speakers went uncounted:\n%s", body)
	}
	doc.Metadata = &Metadata{}
	if body := showBody(t, doc); !strings.Contains(body, `<dt>Participants</dt><dd><span class="meta">Unknown: no list names anybody</span></dd>`) || strings.Contains(body, `class="tag"`) {
		t.Errorf("a meeting naming nobody did not say so, or drew an origin it lacks:\n%s", body)
	}
}

// A publish note's page draws its document's frontmatter in the sidebar and
// its words in the body: not the keys every note carries — type, provenance
// and seal — nor its title twice, nor okf's fence.
func TestShowDrawsANotesFieldsWithoutItsPublishKeys(t *testing.T) {
	doc := Document{Source: "slack", Title: "plot 4", Locator: "slack/channels/C1/messages/1", Markdown: "---\ntype: note\ntitle: \"plot 4\"\ndate: 2026-08-04\nsourceKind: \"slack\"\nlocator: \"slack/channels/C1/messages/1\"\nparticipants:\n  - \"Ada\"\nchannel: \"#trials (C1)\"\nmarioClaim: derived\nmarioInputs:\n  - \"sha256:aa\"\nmarioNote: \"abc\"\n---\n<!-- mario:begin -->\n# plot 4\n\n## Ada, 2026-08-04 09:30:00 UTC\n\nnitrogen\n<!-- mario:end -->\n"}
	body := showBody(t, doc)
	_, article, _ := strings.Cut(body, `<div class="show-main">`)
	article, aside, _ := strings.Cut(article, "</section>")
	if strings.Contains(article, "<h1") || !strings.Contains(article, "<p>nitrogen</p>") {
		t.Errorf("the body is not the note's words alone: %q", article)
	}
	for _, want := range []string{`<dt>Date</dt><dd><time class="num" datetime="2026-08-04" title="2026-08-04">`, `<dt>Participants</dt><dd><a href="/slack?participant=Ada">Ada</a></dd>`, `<dt>Channel</dt><dd><a href="/slack?channel=C1">#trials</a></dd>`} {
		if !strings.Contains(aside, want) {
			t.Errorf("the sidebar lacks %q:\n%s", want, aside)
		}
	}
	for _, banned := range []string{"<dt>type</dt>", "<dt>mario", "sha256:aa", "<dt>sourceKind</dt>", "<dt>locator</dt>", "<dt>title</dt>"} {
		if strings.Contains(withoutCopied(aside), banned) {
			t.Errorf("the sidebar carries %q:\n%s", banned, aside)
		}
	}
}

// slotOrder is the one layout every listing row fills, in reading order:
// page.html's comment at "slots" says what each holds.
var slotOrder = []string{"when", "source", "title", "label", "meta"}

var slotAt = regexp.MustCompile(`<(\w+) class="(?:[^"]* )?slot-(when|source|title|label|meta)\b[^"]*"`)

// slotsOf is each slot row fills, in the order drawn, with its inner HTML.
func slotsOf(t *testing.T, row string) (names []string, inner map[string]string) {
	t.Helper()
	inner = map[string]string{}
	for at := 0; ; {
		m := slotAt.FindStringSubmatchIndex(row[at:])
		if m == nil {
			return names, inner
		}
		tag, name := row[at+m[2]:at+m[3]], row[at+m[4]:at+m[5]]
		open := at + m[0]
		body := open + strings.Index(row[open:], ">") + 1
		depth, end := 1, body
		for depth > 0 {
			next := strings.Index(row[end:], "<"+tag)
			closing := strings.Index(row[end:], "</"+tag+">")
			if closing < 0 {
				t.Fatalf("slot %s is never closed:\n%s", name, row)
			}
			if next >= 0 && next < closing {
				depth, end = depth+1, end+next+len(tag)+1
				continue
			}
			depth, end = depth-1, end+closing+len(tag)+3
		}
		names = append(names, name)
		inner[name] = row[body : end-len(tag)-3]
		at = end
	}
}

// fillsSlots fails unless row, a calendar's meeting, fills exactly the slots in want, in the one
// layout's order, each holding every part listed for it.
func fillsSlots(t *testing.T, what, row string, want map[string][]string) map[string]string {
	t.Helper()
	names, inner := slotsOf(t, row)
	var expected []string
	for _, name := range slotOrder {
		if _, ok := want[name]; ok {
			expected = append(expected, name)
		}
	}
	if !slices.Equal(names, expected) {
		t.Errorf("%s fills slots %v, want %v:\n%s", what, names, expected, row)
	}
	for name, parts := range want {
		for _, part := range parts {
			if !strings.Contains(inner[name], part) {
				t.Errorf("%s's %s slot lacks %q: %s", what, name, part, inner[name])
			}
		}
	}
	return inner
}

// An aside heads each field in words, the markdown keeping its key.
func TestAFieldIsLabelledInWords(t *testing.T) {
	for name, want := range map[string]string{
		"occurredAt": "Date", "sourceUrl": "Link", "itemType": "Type", "doi": "DOI",
		"date": "Date", "tags": "Tags", "dateAdded": "Date added", "sourceURL": "Source URL", "notes": "Notes",
	} {
		if got := (field{Name: name}).Label(); got != want {
			t.Errorf("%s is labelled %q, want %q", name, got, want)
		}
	}
}

// A captured message's heading keeps its instant in the markdown, the
// record, and is drawn as every date is: "Nov 23, 2024, 16:23", the whole
// instant in its title.
func TestAStampedHeadingDrawsItsInstantAsADate(t *testing.T) {
	got, err := convert("## Ada Lovelace, 2024-11-23 16:23:43 UTC\n\nThe offer stands.\n\n## Plot 4, 2024-11-23\n\n## info@example.org, 2024-11-23 15:31:30 UTC\n")
	if err != nil {
		t.Fatal(err)
	}
	want := `<h2>Ada Lovelace, <time class="num" datetime="2024-11-23T16:23:43Z" title="2024-11-23 16:23 UTC">Nov 23, 2024, 16:23</time></h2>`
	// A sender that is an address is linked, and its instant drawn all the same (E2).
	if strings.Contains(visible(string(got)), "15:31:30") {
		t.Errorf("convert() draws an address sender's instant as ISO: %s", got)
	}
	if !strings.Contains(string(got), want) || !strings.Contains(string(got), "<h2>Plot 4, 2024-11-23</h2>") {
		t.Errorf("convert() = %s, want %s and a heading without an instant untouched", got, want)
	}
}

// A HubSpot note lists a sender once per message; its Participants draw each
// person once, in the order first listed.
func TestShowDrawsANotesParticipantsOnceEach(t *testing.T) {
	note := "---\ntitle: \"Shared\"\noccurredAt: 2026-11-23T15:24:02Z\nsourceKind: \"hubspot\"\nparticipants:\n  - \"Claude\"\n  - \"Claude\"\n  - \"Bo Strand\"\n  - \"Claude\"\n---\n# Shared\n\nWords.\n"
	body := showBody(t, Document{Source: "hubspot", Title: "Shared", Locator: "conversations/threads/1/messages/2", Markdown: note})
	dd := between(body, "<dt>Participants</dt><dd>", "</dd>")
	if got := regexp.MustCompile(`>([^<>]+)</a>`).FindAllStringSubmatch(dd, -1); len(got) != 2 || got[0][1] != "Claude" || got[1][1] != "Bo Strand" {
		t.Fatalf("participants = %q", dd)
	}
}

// An attendee a meeting knows only by address is drawn by the name another
// meeting the reader may read pairs with that address, a derived match the
// tag says it is, its link still the address; an address nobody names stays
// as held.
func TestAnAttendeeKnownOnlyByAddressIsDrawnByTheNameAnotherMeetingGives(t *testing.T) {
	alone := Document{Source: "teams", Title: "standup", Locator: "sha256:alone", Markdown: "# Notes\n", Metadata: &Metadata{
		Participants: []string{"lucien@acme.example", "nobody@example.com"},
	}}
	named := Document{Source: "teams", Title: "trial review", Locator: "sha256:named", Markdown: "# Notes\n", Metadata: &Metadata{
		Participants: []string{"lucien@acme.example"},
		Attribution: &meetingapp.AttributionMatrix{People: []meetingapp.AttributionPerson{
			{Handle: "lucien@acme.example", Name: "Lucien Wobble", Invited: meetingapp.MarkYes, Spoke: meetingapp.MarkYes, MatchedBy: "address"},
		}},
	}}
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{alone, named}}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/show?locator="+alone.Locator, nil))
	body := rec.Body.String()
	for _, want := range []string{
		`<li><a class="person ev-attendee"` + personColour("Lucien Wobble") + ` href="meetings?participant=lucien%40acme.example" title="On the attendee list as lucien@acme.example; the name is matched by address from 1 other meeting"><span class="vh">On the attendee list as lucien@acme.example; the name is matched by address from 1 other meeting: </span>Lucien Wobble</a></li>`,
		`<span class="vh">On the attendee list: </span>nobody@example.com</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the attendees lack %q:\n%s", want, body)
		}
	}
}
