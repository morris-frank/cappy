package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// rosteredCorpus answers each document only to the readers its roster names,
// as MayRead does: the reader comes from the context and nowhere else.
type rosteredCorpus struct{ docs []Document }

func (c rosteredCorpus) readable(ctx context.Context) []Document {
	reader, _ := ReaderFrom(ctx)
	var out []Document
	for _, doc := range c.docs {
		if doc.Metadata != nil && slices.Contains(doc.Metadata.Participants, reader) {
			out = append(out, doc)
		}
	}
	return out
}

func (c rosteredCorpus) Search(ctx context.Context, query string, in SearchIn) ([]Hit, error) {
	var hits []Hit
	for _, doc := range c.readable(ctx) {
		if strings.Contains(doc.Markdown, query) {
			hits = append(hits, Hit{Source: doc.Source, Title: doc.Title, Locator: doc.Locator, Line: query, Marks: []Mark{{0, len(query)}}})
		}
	}
	return hits, nil
}

func (c rosteredCorpus) Fetch(ctx context.Context, locator string) (Document, bool, error) {
	for _, doc := range c.readable(ctx) {
		if doc.Locator == locator {
			return doc, true, nil
		}
	}
	return Document{}, false, nil
}

func (c rosteredCorpus) List(ctx context.Context) ([]Entry, error) {
	var entries []Entry
	for _, doc := range c.readable(ctx) {
		entries = append(entries, doc.Entry())
	}
	return entries, nil
}

func meeting(title, locator, source, date string, participants ...string) Document {
	return Document{Source: source, Title: title, Locator: locator, Markdown: "soil " + title, Metadata: &Metadata{Date: date, Participants: participants}}
}

// dashboard is three meetings: ada and bo's standup and review, and a board
// meeting only cy attended, from a source nobody else's meetings name.
var dashboard = rosteredCorpus{docs: []Document{
	meeting("standup", "sha256:aa", "teams", "2026-10-01", "ada@acme.example", "bo@acme.example"),
	meeting("review", "sha256:bb", "onedrive", "2026-09-14", "ada@acme.example"),
	meeting("board", "sha256:cc", "zoom", "2026-10-02", "cy@acme.example"),
}}

func getAs(t *testing.T, page *Page, reader, target string) *httptest.ResponseRecorder {
	t.Helper()
	ctx := t.Context()
	if reader != "" {
		ctx = WithReader(ctx, reader)
	}
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil))
	return rec
}

func dashboardPage(custody Custody) *Page {
	return NewPage(NewAnswers(dashboard, custody), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
}

// A reader never sees a document MayRead denies them, nor a participant or a
// source only such a document names, on any view or filter.
func TestNoViewDrawsADocumentMayReadDenies(t *testing.T) {
	page := dashboardPage(nil)
	for _, target := range []string{
		"/", "/?query=soil", "/?query=soil&view=meetings", "/?participant=cy@acme.example",
		"/?source=zoom", "/?query=soil&participant=cy@acme.example",
		"/?month=2026-10", "/?month=2026-10&participant=cy@acme.example",
		"/meetings", "/meetings?month=2026-10&participant=cy@acme.example", "/meetings?week=2026-10-02&source=zoom",
		"/show?locator=sha256:cc", "/download?locator=sha256:cc",
		// Every listing, each source's own among them: a meeting is never one.
		"/undated", "/zoom", "/teams", "/literature", "/inbox",
	} {
		rec := getAs(t, page, "ada@acme.example", target)
		// A chip echoes the value its URL carried, the reader's own, never one
		// read off a record.
		body := regexp.MustCompile(`<ul class="filter-chips".*?</ul>`).ReplaceAllString(rec.Body.String(), "")
		for _, denied := range []string{">board<", "sha256:cc", "sha256%3acc", ">cy@acme.example<", ">zoom<"} {
			if strings.Contains(body, denied) {
				t.Errorf("%s draws %q, which only a meeting ada did not attend carries", target, denied)
			}
		}
	}
	if rec := getAs(t, page, "ada@acme.example", "/show?locator=sha256:cc"); rec.Code != http.StatusNotFound {
		t.Errorf("a denied meeting's page = %d, want 404", rec.Code)
	}
	if rec := getAs(t, page, "ada@acme.example", "/zoom"); rec.Code != http.StatusNotFound {
		t.Errorf("a source only a denied meeting names = %d, want 404 as an absent one", rec.Code)
	}
}

func drawn(body string, titles ...string) []string {
	var got []string
	for _, title := range titles {
		if strings.Contains(body, ">"+title+"<") {
			got = append(got, title)
		}
	}
	return got
}

// Each filter narrows the index and a search to the documents it keeps, and
// the form offers no option read off a record: its line is all there is.
func TestTheIndexAndASearchFilterByParticipantAndSource(t *testing.T) {
	page := dashboardPage(nil)
	for target, want := range map[string][]string{
		"/":                             {"standup", "review"},
		"/?participant=bo@acme.example": {"standup"},
		"/?source=onedrive":             {"review"},
		"/?source=onedrive&participant=bo@acme.example": nil,
		"/?query=soil": {"standup", "review"},
		"/?query=soil&participant=bo@acme.example": {"standup"},
		"/?query=soil&source=onedrive":             {"review"},
	} {
		rec := getAs(t, page, "ada@acme.example", target)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d", target, rec.Code)
		}
		if got := drawn(rec.Body.String(), "standup", "review"); !slices.Equal(got, want) {
			t.Errorf("%s draws %v, want %v", target, got, want)
		}
	}
	body := getAs(t, page, "ada@acme.example", "/?participant=bo@acme.example").Body.String()
	if strings.Contains(body, "<option") {
		t.Errorf("the search offers options read off the records:\n%s", body)
	}
}

// The index's calendar places each dated meeting on its day, opens on the
// newest month, quarantines what it cannot place, and keeps the filter across
// months; /calendar, its former page, is gone.
func TestTheCalendarPlacesEachDocumentOnItsDate(t *testing.T) {
	corpus := rosteredCorpus{docs: append(slices.Clone(dashboard.docs),
		meeting("undated", "sha256:dd", "teams", "", "ada@acme.example"))}
	page := NewPage(NewAnswers(corpus, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

	body := getAs(t, page, "ada@acme.example", "/meetings?month=2026-10").Body.String()
	if !strings.Contains(body, "October 2026") {
		t.Fatalf("the calendar did not open on the newest month:\n%s", body)
	}
	if !inOrder(body, `<h2><time datetime="2026-10-01">Thu, Oct 1</time></h2><ul class="list"><li><a class="row" href="meetings?month=2026-10&amp;open=sha256%3Aaa"><span class="row-title">standup</span>`) {
		t.Errorf("standup is not under the 1st's date:\n%s", body)
	}
	if want := `<span class="day-num num">1</span></div><div class="day-events"><a class="event slots event-untimed" href="meetings?calendar=grid&amp;month=2026-10&amp;open=sha256%3Aaa"><span class="when slot-when">date only</span><span class="event-title slot-title">standup</span>`; !strings.Contains(getAs(t, page, "ada@acme.example", "/meetings?month=2026-10&calendar=grid").Body.String(), want) {
		t.Error("standup is not on the grid's 1st")
	}
	if got := drawn(body, "standup", "review"); !slices.Equal(got, []string{"standup"}) {
		t.Errorf("October draws %v, want standup alone", got)
	}
	if !strings.Contains(body, `<h3>Quarantined · <span class="num">1</span></h3><span>No date could be established, so these are never placed on one.</span><div><a href="meetings?month=2026-10&amp;open=sha256%3Add">undated<span class="row-count" title="1 attendee"><svg class="icon"`) || !strings.Contains(body, `</svg><span class="num">1</span></span></a></div>`) {
		t.Errorf("the undated meeting is not quarantined:\n%s", body)
	}
	if !strings.Contains(body, `href="meetings?month=2026-09"`) || !strings.Contains(body, `href="meetings?month=2026-11"`) {
		t.Error("the calendar links neither neighbouring month")
	}

	september := getAs(t, page, "ada@acme.example", "/meetings?month=2026-09&source=onedrive").Body.String()
	if got := drawn(september, "standup", "review"); !slices.Equal(got, []string{"review"}) {
		t.Errorf("September under onedrive draws %v, want review", got)
	}
	if !strings.Contains(september, `href="meetings?month=2026-10&amp;source=onedrive"`) {
		t.Errorf("the next month drops the filter:\n%s", september)
	}
	if rec := getAs(t, page, "ada@acme.example", "/meetings?month=October"); rec.Code != http.StatusBadRequest {
		t.Errorf("a malformed month = %d, want 400", rec.Code)
	}
	if rec := getAs(t, page, "ada@acme.example", "/calendar?month=2026-09"); rec.Code != http.StatusNotFound {
		t.Errorf("/calendar = %d, want 404: its release of grace is spent", rec.Code)
	}
}

// A month's grid runs Monday to Sunday, padded with its neighbours' days.
func TestACalendarMonthIsWholeWeeks(t *testing.T) {
	cal := newCalendar("./", nil, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), filter{}, agenda)
	first, last := cal.Weeks[0][0], cal.Weeks[len(cal.Weeks)-1][6]
	if first.Day != 28 || first.InMonth || last.Day != 1 || last.InMonth || len(cal.Weeks) != 5 {
		t.Errorf("October 2026 runs %d..%d over %d weeks, want 28 September to 1 November over 5", first.Day, last.Day, len(cal.Weeks))
	}
}

// A week runs Monday to Sunday around the day asked, placing each dated
// meeting on its day, quarantining the undated, stepping a week at a time,
// and switching to the month its Thursday falls in; a month switches to its
// first whole week.
func TestTheCalendarShowsAWeek(t *testing.T) {
	corpus := rosteredCorpus{docs: append(slices.Clone(dashboard.docs),
		meeting("undated", "sha256:dd", "teams", "", "ada@acme.example"))}
	page := NewPage(NewAnswers(corpus, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

	if body := getAs(t, page, "ada@acme.example", "/meetings?month=2026-10").Body.String(); !strings.Contains(body, `<a class="step" href="meetings?week=2026-10-05" aria-label="week view" title="week view">`) {
		t.Errorf("October does not switch to its first whole week:\n%s", body)
	}
	body := getAs(t, page, "ada@acme.example", "/meetings?week=2026-10-03&source=teams").Body.String()
	if !strings.Contains(body, weekLabel(time.Date(2026, 9, 28, 0, 0, 0, 0, time.UTC), time.Now())) {
		t.Fatalf("the week is not the one holding the 3rd:\n%s", body)
	}
	if got := drawn(body, "standup", "review"); !slices.Equal(got, []string{"standup"}) {
		t.Errorf("the week draws %v, want standup", got)
	}
	if !strings.Contains(body, `href="meetings?source=teams&amp;week=2026-10-03&amp;open=sha256%3Add">undated<span class="row-count" title="1 attendee"><svg class="icon"`) {
		t.Errorf("the week does not quarantine the undated meeting:\n%s", body)
	}
	for _, want := range []string{`href="meetings?source=teams&amp;week=2026-09-21"`, `href="meetings?source=teams&amp;week=2026-10-05"`, `<a class="step" href="meetings?month=2026-10&amp;source=teams" aria-label="month view" title="month view">`} {
		if !strings.Contains(body, want) {
			t.Errorf("the week lacks %s", want)
		}
	}
	if rec := getAs(t, page, "ada@acme.example", "/meetings?week=2026-W40"); rec.Code != http.StatusBadRequest {
		t.Errorf("a malformed week = %d, want 400", rec.Code)
	}
}

// A week buckets each meeting on its own day, across a month's edge.
func TestAWeekBucketsEachMeetingOnItsDay(t *testing.T) {
	entries := []Entry{{Locator: "a", Title: "a", Date: "2026-09-28"}, {Locator: "b", Title: "b", Date: "2026-10-04"}, {Locator: "c", Title: "c", Date: "2026-10-05"}, {Locator: "d", Title: "d"}}
	cal := newWeekCalendar("./", entries, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), filter{}, agenda)
	week := cal.Weeks[0]
	if len(cal.Weeks) != 1 || len(week) != 7 || week[0].Day != 28 || week[6].Day != 4 {
		t.Fatalf("the week is %v, want 28 September to 4 October", cal.Weeks)
	}
	if len(week[0].Events) != 1 || week[0].Events[0].Locator != "a" || len(week[6].Events) != 1 || week[6].Events[0].Locator != "b" {
		t.Errorf("Monday holds %v and Sunday %v, want a and b", week[0].Events, week[6].Events)
	}
	if len(cal.Quarantined) != 1 || cal.Quarantined[0].Locator != "d" {
		t.Errorf("quarantined %v, want d alone", cal.Quarantined)
	}
}

// A day lists its meetings earliest first, those with no time after them.
func TestADayListsItsMeetingsEarliestFirst(t *testing.T) {
	entries := []Entry{{Locator: "late", Date: "2026-10-01", Time: "16:00"}, {Locator: "untimed", Date: "2026-10-01"}, {Locator: "early", Date: "2026-10-01", Time: "09:30"}}
	day := newWeekCalendar("./", entries, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), filter{}, agenda).Weeks[0][3]
	var order []string
	for _, e := range day.Events {
		order = append(order, e.Locator)
	}
	if !slices.Equal(order, []string{"early", "late", "untimed"}) {
		t.Errorf("the day lists %v, want early, late, untimed", order)
	}
}

// heldCustody holds captures by key, each with its media type, readable only
// by ada.
type heldCustody map[string]Media

func (c heldCustody) Holdings(context.Context) (Holdings, error)            { return Holdings{}, nil }
func (c heldCustody) Kept(context.Context, []string) ([]HeldCapture, error) { return nil, nil }
func (c heldCustody) Object(context.Context, string) ([]byte, bool, error) {
	return nil, false, nil
}

func (c heldCustody) Media(ctx context.Context, key string) (Media, bool, error) {
	reader, _ := ReaderFrom(ctx)
	media, held := c[key]
	if !held || reader != "ada@acme.example" {
		return Media{}, false, nil
	}
	return media, true, nil
}

func held(mediaType, body string) Media {
	return Media{Blob: objectstore.Blob{ReadSeekCloser: closed{strings.NewReader(body)}, Size: int64(len(body))}, MediaType: mediaType}
}

// Each kind a capture can be is drawn by the viewer its media type names,
// and a reader the custody refuses gets 404, as for a key nothing holds.
func TestTheViewerDrawsEachCaptureByItsMediaType(t *testing.T) {
	custody := heldCustody{
		"intake/teams/call.vtt":  held("text/vtt", "WEBVTT\n\n00:01 <b>ada</b>: soil"),
		"intake/link/paper.pdf":  held("application/pdf", "%PDF-1.7"),
		"intake/link/notes.md":   held("text/markdown; charset=utf-8", "# Plot 4\n\n<script>alert(1)</script>"),
		"intake/teams/call.m4a":  held("audio/mp4", "...."),
		"intake/teams/call.mp4":  held("video/mp4", "...."),
		"intake/link/sheet.xlsx": held("application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "PK"),
	}
	page := dashboardPage(custody)
	for key, want := range map[string]string{
		"intake/teams/call.vtt":  "<pre>WEBVTT\n\n00:01 &lt;b&gt;ada&lt;/b&gt;: soil</pre>",
		"intake/link/paper.pdf":  `<iframe src="media?key=intake%2flink%2fpaper.pdf"`,
		"intake/link/notes.md":   `<article class="card"><h1>Plot 4</h1>`,
		"intake/teams/call.m4a":  `<audio controls preload="metadata" src="media?key=intake%2fteams%2fcall.m4a">`,
		"intake/teams/call.mp4":  `<video controls preload="metadata" src="media?key=intake%2fteams%2fcall.mp4">`,
		"intake/link/sheet.xlsx": "No viewer for application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	} {
		rec := getAs(t, page, "ada@acme.example", "/view?key="+key)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("/view?key=%s = %d, lacking %s:\n%s", key, rec.Code, want, body)
		}
		if strings.Contains(body, "<script>alert") {
			t.Errorf("/view?key=%s carries the capture's script", key)
		}
		if !strings.Contains(body, `href="download?key=`) {
			t.Errorf("/view?key=%s offers no download", key)
		}
		if rec := getAs(t, page, "bo@acme.example", "/view?key="+key); rec.Code != http.StatusNotFound {
			t.Errorf("a reader the custody refuses %s = %d, want 404", key, rec.Code)
		}
	}
}

// /media opens in place only what a viewer plays or the browser's PDF viewer
// reads; a captured page's HTML is handed over as bytes, never run here.
func TestMediaOpensOnlyPlayableTypesInPlace(t *testing.T) {
	for mediaType, want := range map[string]string{
		"application/pdf": "application/pdf",
		"audio/mp4":       "audio/mp4",
		"text/html":       "application/octet-stream",
		"image/svg+xml":   "application/octet-stream",
	} {
		page := dashboardPage(heldCustody{"intake/link/x": held(mediaType, "<script>alert(1)</script>")})
		if got := getAs(t, page, "ada@acme.example", "/media?key=intake/link/x").Header().Get("Content-Type"); got != want {
			t.Errorf("/media of %s is served as %q, want %q", mediaType, got, want)
		}
	}
}

// An exact search draws each hit as a row of the listing — its source, its
// title opening it beside the hits, the line with each query word marked —
// and never a table.
func TestAnExactSearchDrawsRowsWithTheMatchMarked(t *testing.T) {
	body := getAs(t, dashboardPage(nil), "ada@acme.example", "/?query=soil").Body.String()
	for _, want := range []string{`<ol class="list hits" aria-label="Hits for soil">`, `<a class="row" href="./?query=soil&amp;open=sha256%3Aaa"><span class="row-lead" title="Teams">`, `<mark>soil</mark>`} {
		if !strings.Contains(body, want) {
			t.Errorf("an exact search lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<th>Line</th>") {
		t.Errorf("an exact search still draws a table:\n%s", body)
	}
}

func TestPiecesCutTheLineAtItsMarks(t *testing.T) {
	hit := Hit{Line: "the seed treatment", Marks: []Mark{{4, 8}, {9, 18}, {2, 30}}}
	want := []Piece{{Text: "the "}, {Text: "seed", Marked: true}, {Text: " "}, {Text: "treatment", Marked: true}}
	if got := hit.Pieces(); !slices.Equal(got, want) {
		t.Errorf("Pieces() = %v, want %v", got, want)
	}
}

// The front page wears cappy's tokens in the shared frame, drawn by animated
// cappy and naming no reader (tagline_test.go), its rail's menu its listings and no switcher —
// told no worker, it would hold only the page being read — its sections in a main column beside a sidebar that
// says, needing no script, what the reader can see and how to read the labels.
// With no summary to show there is no sidebar (front_test.go).
func TestTheFrontPageIsCappysMainColumnAndSidebar(t *testing.T) {
	body := getAs(t, dashboardPage(nil), "ada@acme.example", "/").Body.String()
	for _, want := range []string{
		"--brand:#2998ED", `<b class="shell-identity"><a class="shell-home" href="./" aria-label="Mario corpus home"><span class="cappy-animated"><img class="character" src="data:image/gif;base64,`, `</svg></span><span class="wordmark">Cappy</span></a></b>`,
		`<ul class="shell-streams"><li><a href="meetings" title="`, `<span class="shell-glyph"><svg class="icon`, `<span class="shell-label">Meetings<span class="shell-meta">`,
		`<div class="lanes`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the front page lacks %q", want)
		}
	}
	if inlineScript(body) || strings.Contains(body, "#2D5B8C") {
		t.Error("the front page draws an inline script or the retired neutral accent")
	}
	if _, rail, _ := strings.Cut(body, `<div class="shell-rail">`); strings.Contains(rail, `<ul class="shell-switcher"`) || strings.Contains(rail, ">Corpus</a>") {
		t.Errorf("the front page draws a switcher holding only itself:\n%s", rail)
	}
}

// The header wordmark is set lowercase in the ink mono, larger than the
// eyebrow it no longer shares a rule with; the eyebrow keeps its small caps.
func TestTheHeaderWordmarkIsLowercaseMono(t *testing.T) {
	body := getAs(t, dashboardPage(nil), "ada@acme.example", "/").Body.String()
	for _, want := range []string{
		".shell-identity .wordmark{font:405 27px/1.4 var(--mono);letter-spacing:.04em;text-transform:lowercase;color:var(--ink)}",
		".eyebrow{font:400 12px/1.4 var(--mono);letter-spacing:.14em;text-transform:uppercase;color:var(--muted)}",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page style lacks %q", want)
		}
	}
	if strings.Contains(body, ".wordmark,.eyebrow") {
		t.Error("the wordmark still shares the eyebrow's rule")
	}
}

// noTranscripts offers the transcript form and files nothing.
type noTranscripts struct{}

func (noTranscripts) Propose(context.Context, string, string, []byte) (TranscriptProposal, error) {
	return TranscriptProposal{}, nil
}

func (noTranscripts) File(context.Context, string, []byte, TranscriptProposal) (string, error) {
	return "", nil
}

// The front page's structure needs no script: the search mode one toggle
// button, the summary a fixed lane beside the listing from the first byte, and no held
// captures. The transcript form, an "Add missing meeting" card, itself the drop
// zone around the native file input, is the Meetings page's alone.
func TestTheFrontPagesStructureNeedsNoScript(t *testing.T) {
	custody := heldCaptures{{Key: "intake/teams/call.mp4", Source: "teams", Kind: "recording"}}
	page := NewPage(NewAnswers(dashboard, custody), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))).WithTranscripts(noTranscripts{})
	body := getAs(t, page, "ada@acme.example", "/?month=2026-10").Body.String()
	for _, want := range []string{
		`<button class="mode-toggle" name="mode"`,
		".lanes-beside{grid-template-columns:22rem minmax(0,1fr)}",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the front page lacks %q:\n%s", want, body)
		}
	}
	for _, gone := range []string{`id="captures"`, "Held captures", "call.mp4", "not held yet", "Add missing meeting"} {
		if strings.Contains(body, gone) {
			t.Errorf("the front page still draws %q", gone)
		}
	}
	if inlineScript(body) {
		t.Error("the front page draws an inline script")
	}
	meetings := getAs(t, page, "ada@acme.example", "/meetings").Body.String()
	for _, want := range []string{
		// A section of its own after the agenda, the whole card its drop
		// zone, its input the plain native one named for assistive
		// technology and captioned by nothing.
		`<section class="card-apart drop"><h2>Add missing meeting</h2>`,
		`<form action="/transcript" method="post" enctype="multipart/form-data" class="fields"><input type="file" name="transcript" aria-label="A transcript to read: drop it here or choose it" required>`,
	} {
		if !strings.Contains(meetings, want) {
			t.Errorf("the Meetings page lacks %q:\n%s", want, meetings)
		}
	}
	for _, gone := range []string{"Drop a transcript here, or choose one", "Read first; filing is confirmed separately."} {
		if strings.Contains(meetings, gone) {
			t.Errorf("the Meetings page still says %q", gone)
		}
	}
}

// calendarSection is the meetings region of a page, from its heading to the
// key beneath it.
// gridSection is the content lane's calendar grid.
func gridSection(t *testing.T, body string) string {
	t.Helper()
	_, grid, ok := strings.Cut(body, `<section class="lane lane-content"><div class="card cal`)
	if !ok {
		t.Fatalf("no grid in the content lane:\n%s", body)
	}
	grid, _, _ = strings.Cut(grid, "</section>")
	return `<div class="card cal` + grid
}

func calendarSection(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, `<section class="lane lane-list"`)
	end := strings.Index(body, `</main>`)
	if reader := strings.Index(body, `<div class="lane-reader">`); reader > start {
		end = reader
	}
	if start < 0 || end < start {
		t.Fatalf("no calendar on the page:\n%s", body)
	}
	// The listing carries no legend of its marks: each mark says itself.
	if strings.Contains(body, `class="key"`) {
		t.Errorf("the meetings still draw their key legend")
	}
	return body[start:end]
}

// A month opens as its agenda: each day of its own holding a meeting, newest
// first, a one-line date over its rows in the one list (so j/k walks them),
// a date-only meeting said so and a timed one its time, each title the record's. Its grid is a link away, under
// calendar=grid, and every month, week, today and toggle link carries the
// presentation and the filter, relative so it holds under a mounted prefix,
// with no script: each is a plain href the server answers.
func TestAMonthIsAnAgendaUnlessItsGridIsAsked(t *testing.T) {
	listed := []Entry{
		{Source: "teams", Title: "2026-10-01 standup", Locator: "sha256:aa", Date: "2026-10-01", Time: "09:30", DateClaim: "measured", Participants: []string{"ada@acme.example"}},
		{Source: "teams", Title: "Partner sync — north sites", Locator: "sha256:bb", Date: "2026-10-01", DateClaim: "derived", Participants: []string{"ada@acme.example"}},
		{Source: "teams", Title: "review", Locator: "sha256:cc", Date: "2026-10-20", DateClaim: "measured", NeedsTranscript: true, Participants: []string{"ada@acme.example"}},
	}
	page := NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

	agendaView := calendarSection(t, getAs(t, page, "", "/meetings?month=2026-10&participant=ada@acme.example").Body.String())
	for _, want := range []string{
		`<div class="cal-agenda"><div class="agenda-day"><h2><time datetime="2026-10-20">Tue, Oct 20</time></h2><ul class="list">`,
		`<div class="agenda-day"><h2><time datetime="2026-10-01">Thu, Oct 1</time></h2><ul class="list"><li><a class="row event-measured" href="meetings?month=2026-10&amp;participant=ada%40acme.example&amp;open=sha256%3Aaa">`,
		`<span class="row-title">standup</span><span class="row-meta row-count" title="1 attendee">`, `</svg><span class="num">1</span></span><span class="row-date">09:30</span></a><input class="pick"`,
		`<span class="row-title">Partner sync — north sites</span><span class="claim claim-derived"><span class="claim-glyph" aria-hidden="true"></span>computed</span><span class="row-meta row-count" title="1 attendee">`,
		`<span class="row-title">review</span><span class="state-pending">Needs transcript</span><span class="row-meta row-count" title="1 attendee">`,
		`href="meetings?month=2026-09&amp;participant=ada%40acme.example" aria-label="Previous month"`,
		`href="meetings?month=2026-11&amp;participant=ada%40acme.example" aria-label="Next month"`,
		`<a class="step" href="meetings?participant=ada%40acme.example&amp;week=2026-10-05" aria-label="week view" title="week view">`,
		`<a class="step" href="meetings?calendar=grid&amp;month=2026-10&amp;participant=ada%40acme.example" aria-label="grid" title="grid">`,
	} {
		if !strings.Contains(agendaView, want) {
			t.Errorf("the agenda lacks %s:\n%s", want, agendaView)
		}
	}
	if strings.Contains(agendaView, "cal-grid") || strings.Count(agendaView, `class="agenda-day`) != 2 {
		t.Errorf("the agenda draws a grid or a day with no meeting:\n%s", agendaView)
	}

	// The grid, asked, lies beside the agenda in the content lane.
	gridBody := getAs(t, page, "", "/meetings?month=2026-10&calendar=grid&source=teams").Body.String()
	gridView := calendarSection(t, gridBody) + gridSection(t, gridBody)
	for _, want := range []string{
		`<div class="card cal cal-month"><div class="cal-grid">`,
		`href="meetings?calendar=grid&amp;month=2026-09&amp;source=teams" aria-label="Previous month"`,
		`href="meetings?calendar=grid&amp;month=2026-11&amp;source=teams" aria-label="Next month"`,
		`<a class="step" href="meetings?calendar=grid&amp;source=teams&amp;week=2026-10-05" aria-label="week view" title="week view">`,
		`<a class="step" href="meetings?month=2026-10&amp;source=teams" aria-label="agenda" title="agenda">`,
	} {
		if !strings.Contains(gridView, want) {
			t.Errorf("the grid lacks %s:\n%s", want, gridView)
		}
	}
	if !inOrder(gridBody, `class="cal-agenda"`, `<section class="lane lane-content"><div class="card cal cal-month">`) || !regexp.MustCompile(`class="step" href="meetings\?calendar=grid&amp;month=\d{4}-\d{2}&amp;source=teams" aria-label="Today"`).MatchString(gridView) {
		t.Errorf("the grid is not beside the agenda, or its Today drops the grid:\n%s", gridView)
	}

	weekBody := getAs(t, page, "", "/meetings?week=2026-10-01&calendar=grid").Body.String()
	weekView := calendarSection(t, weekBody) + gridSection(t, weekBody)
	for _, want := range []string{
		`<div class="card cal"><div class="cal-grid">`,
		`href="meetings?calendar=grid&amp;week=2026-10-05" aria-label="Next week"`,
		`<a class="step" href="meetings?calendar=grid&amp;month=2026-10" aria-label="month view" title="month view">`,
	} {
		if !strings.Contains(weekView, want) {
			t.Errorf("the week lacks %s:\n%s", want, weekView)
		}
	}
	if strings.Contains(weekView, ">Grid</a>") || strings.Contains(weekView, ">Agenda</a>") {
		t.Errorf("a week offers a presentation it does not draw:\n%s", weekView)
	}

	for _, view := range []string{agendaView, gridView, weekView} {
		for _, href := range regexp.MustCompile(`href="([^"]*)"`).FindAllStringSubmatch(view, -1) {
			if !strings.HasPrefix(href[1], "meetings?") && !strings.HasPrefix(href[1], "show?") {
				t.Errorf("%q leaves a mounted prefix", href[1])
			}
		}
	}

	if rec := getAs(t, page, "", "/meetings?calendar=list"); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown presentation = %d, want 400", rec.Code)
	}
}

// A month with no meeting dated in it says so in its agenda, never as proof
// none was held, and still steps, switches and toggles.
func TestAnEmptyMonthsAgendaSaysSo(t *testing.T) {
	view := calendarSection(t, getAs(t, dashboardPage(nil), "ada@acme.example", "/meetings?month=2026-08").Body.String())
	for _, want := range []string{
		`<p class="row-state row-empty">No meeting you may read is dated in August 2026. That is not proof none was held.</p>`,
		`href="meetings?month=2026-07" aria-label="Previous month"`, `href="meetings?month=2026-09" aria-label="Next month"`,
		`<a class="step" href="meetings?calendar=grid&amp;month=2026-08" aria-label="grid" title="grid">`,
	} {
		if !strings.Contains(view, want) {
			t.Errorf("the empty month lacks %s:\n%s", want, view)
		}
	}
	if strings.Contains(view, `class="agenda-day`) {
		t.Errorf("the empty month draws a day:\n%s", view)
	}
}

// A week's head is drawn as every date is, never as an ISO or long date.
func TestAWeekIsLabelledAsDatesAreDrawn(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	for monday, want := range map[time.Time]string{
		time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC): "Nov 23 – 29",
		time.Date(2026, 9, 28, 0, 0, 0, 0, time.UTC):  "Sep 28 – Oct 4",
		time.Date(2025, 11, 24, 0, 0, 0, 0, time.UTC): "Nov 24 – 30, 2025",
		time.Date(2025, 12, 29, 0, 0, 0, 0, time.UTC): "Dec 29, 2025 – Jan 4",
	} {
		if got := weekLabel(monday, now); got != want {
			t.Errorf("weekLabel(%s) = %q, want %q", monday.Format(time.DateOnly), got, want)
		}
	}
}
