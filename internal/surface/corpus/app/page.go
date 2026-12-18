package app

import (
	"cmp"
	"context"
	"embed"
	"errors"
	"html/template"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/steptrace"
	"github.com/morris-frank/cappy/internal/platform/web"
)

// Page is the corpus for a person with a browser: search, list, preview
// and download, server-rendered from the same Corpus
// and Custody the REST rows read. It is a rendering of those rows and not a
// row of its own — a binding is not a capability — so it reads only through
// the context's reader, decides nothing about access, and answers GET only:
// a write is the mux's 405, save the one Transcripts offers where it is
// given — two POSTs, each refused cross-origin, see transcript.go — and the
// two Overrides offers, override.go's.
//
// The routes sit outside Prefix because they are not the versioned contract:
// `/` draws every section at once, the meetings by date at `?month=` or `?week=`,
// a month as its agenda or, at `calendar=grid`, its grid, or
// searches, each section bounded to its newest; `/meetings` draws the same
// calendar alone; `/literature`, `/feeds`,
// `/library`, `/inbox` and `/undated` list one whole, under the index's
// filter and their own GET form's — `server=`, `feed=` and `order=`,
// `source=` and `channel=` (listing, choices.go); `/show?locator=` previews
// one document, and
// `/download?locator=` or `/download?key=` hands over a document's markdown
// or a held capture's bytes, `/media?key=` plays a capture's, and `/view?key=`
// draws one in the browser; `/page.js` is the page's one script;
// `/icon?host=` is a publishing site's icon where Icons is given, the one
// route that answers no row and asks List nothing (feeds.go's icon argues
// why). The index filters by participant and source, as
// parameters or as the line's field tokens with kind and a date range
// (filter), each drawn as a chip linking to the page without it, the line
// being the page's only search control, and a search by those and a section, its exact words at `mode=exact`, or by
// meaning at `mode=meaning`, the default where a semantic index answers. No state is the page's: all of it is in
// the URL. Anything the reader may not read is 404, exactly
// as an absent one is, and nothing is drawn that List or Search did not
// answer.
//
// The one thing it draws that no row answers is the reader's own summary,
// through Summaries: inferred, not custody, so not a document any row hands
// over, and drawn as inferred beside the documents it cites.
type Page struct {
	answers     *Answers
	summaries   Summaries
	transcripts Transcripts
	overrides   Overrides
	hides       Hides
	refetches   JamieRefetches
	shares      Shares
	icons       Icons
	topics      Topics
	topicList   []Topic
	// proposals, where given, draws a shown meeting's proposed issues, each
	// linked to linearTeam's new-issue form (WithProposals).
	proposals  Proposals
	linearTeam string
	logger     *slog.Logger
}

// Summaries answers the context's reader their own summary, and false where
// none may be shown to them. It reads the reader from the context, as Corpus
// does, and has no method that takes one.
type Summaries interface {
	Summary(ctx context.Context) (Summary, bool, error)
}

// Summary is a reader's summary as the page draws it: the model's text, when
// it was generated, and the documents it cites.
type Summary struct {
	Text        string
	GeneratedAt time.Time
	Inputs      []Entry
}

// NewPage binds the page to the answers both other surfaces give.
func NewPage(answers *Answers, logger *slog.Logger) *Page {
	if logger == nil {
		logger = slog.Default()
	}
	return &Page{answers: answers, logger: logger}
}

// WithSummaries draws each reader's summary on the index.
func (p *Page) WithSummaries(summaries Summaries) *Page {
	p.summaries = summaries
	return p
}

// shell is the corpus's frame for view: the Corpus, linked relatively as
// each of its listings is so a prefix the page is mounted under keeps them,
// the page itself on the front page and a section elsewhere, and beneath it
// Meetings first, then the listings, the one being read current — a shown
// meeting's Meetings.
func (p *Page) shell(view pageView) web.Shell {
	current := web.CurrentSection
	if view.Here == "front" {
		current = web.CurrentPage
	}
	return web.Nav{Corpus: "./"}.Shell(web.Corpus, current, navOf(view.listed, view.listedOK, view.Here, time.Now())...)
}

// granularOrigins are the granular extension, whose finished-call posts Chrome
// marks same-site; its manifest key pins the ID, so no other extension shares it.
// The first is the managed-install ID, signed with the granular-crx-signing-key
// secret; the second is the unpacked bundles' ID, kept until the team has moved
// onto the managed install.
var granularOrigins = []string{
	"chrome-extension://mnhbhcpncgjjkohoaehfbfiaihhnfgpm",
	"chrome-extension://edigbaalhkdddcnipmhemebakhoechon",
}

// Handler routes the page.
func (p *Page) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", p.index)
	for section, title := range listings {
		mux.HandleFunc("GET /"+section, p.listing(section, title))
	}
	mux.HandleFunc("GET /meetings", p.meetings)
	// Any method, so a post to a route this listener lacks stays 404, not 405.
	mux.HandleFunc("/{source}", p.sourceListing)
	mux.HandleFunc("GET /show", p.show)
	mux.HandleFunc("GET /download", p.download)
	mux.HandleFunc("GET /pack", p.pack)
	mux.HandleFunc("GET /media", p.media)
	mux.HandleFunc("GET /view", p.viewCapture)
	mux.HandleFunc("GET /prompt", p.prompt)
	mux.HandleFunc("GET /page.js", serveScript)
	mux.HandleFunc("GET /icon", p.icon)
	// A browser's post carries IAP's cookie wherever it was sent from, and
	// reaches loopback from any page, so a form on another site would file
	// or upload as this reader.
	post := func(origin *http.CrossOriginProtection, pattern string, handler http.HandlerFunc) {
		mux.Handle("POST "+pattern, origin.Handler(handler))
	}
	// The upload shares the transcripts' protection, granular's trust with it.
	filing := http.NewCrossOriginProtection()
	if p.transcripts != nil {
		for _, origin := range granularOrigins {
			if err := filing.AddTrustedOrigin(origin); err != nil {
				panic(err)
			}
		}
		post(filing, "/transcript", p.readTranscript)
		post(filing, "/transcript/file", p.fileTranscript)
	}
	if p.overrides != nil {
		overriding := http.NewCrossOriginProtection()
		post(overriding, "/override", p.reviewOverride)
		post(overriding, "/override/record", p.recordOverride)
	}
	if p.hides != nil {
		post(http.NewCrossOriginProtection(), "/hide", p.hide)
	}
	if p.refetches != nil {
		post(http.NewCrossOriginProtection(), "/jamie/refetch", p.refetchJamie)
	}
	if p.shares != nil {
		post(http.NewCrossOriginProtection(), "/share", p.share)
	}
	return mux
}

type pageView struct {
	Shell web.Shell
	// Here is the section the streams' nav marks current: "front",
	// "meetings" or a listing's.
	Here string
	// listed is everything List returned, which the nav counts; listedOK is
	// false where no handler listed, and render lists once for the nav.
	listed   []Entry
	listedOK bool
	Tokens   template.CSS
	Favicon  template.URL
	// Query is the search box's line as typed, and Terms its free text, what
	// a search asks: "" is no search, whatever field tokens the line holds,
	// which narrow through Filter.
	Reader, Scope, Query string
	Terms                string
	// Mode is how a query is searched: "exact" words, or by "meaning".
	Mode string
	// View narrows a search to one section's classification, its kind; ""
	// is every one.
	View  string
	Hits  []Hit
	Front front
	// FrontPage is the index with no query: its search drawn first in the
	// main column, above the reader's summary, the meetings and the streams,
	// rather than above every other view.
	FrontPage bool
	// Listing is one section whole, nil on any other view.
	Listing *listing
	// Meaning is a search by meaning's answer, nil on any other view; Models
	// are the embedding models its passages name.
	Meaning *SemanticResult
	Models  []string
	// SearchFailed is a search, of either mode, that was asked and did not
	// answer.
	SearchFailed bool
	// Filter narrows the index and a search, as the line and a deep link's
	// parameters say; Facets are the Filter menu, Display the Display menu,
	// nil where a listing has nothing to order or group, and Chips each
	// narrowing, the view's among them (menus.go).
	Filter  filter
	Facets  []filterFacet
	Display *display
	Chips   []chip
	// Publication is a shown feed entry's, nil for anything else.
	Publication *publication
	Viewer      *viewer
	// Kept are the held captures a shown document was assembled from.
	Kept     []HeldCapture
	Document *Document
	// People are a shown meeting's, an attendee it knows only by address
	// named as the listed meetings name them (withNames).
	People []Person
	// Properties are the shown document's Record aside: what it says about
	// itself beside its words, in every kind's one order.
	Properties []property
	Rendered   template.HTML
	// Math is whether Rendered holds TeX for page.js to typeset with KaTeX,
	// which the page loads only then.
	Math bool
	// Session is a shown agent session's head and turns, nil for any other
	// document.
	Session *sessionView
	// Thread is a shown Slack thread's messages, drawn as a session's turns;
	// nil for any other document, or a note holding no message heading.
	Thread []shownTurn
	// SummaryHTML is a shown meeting's own summary, drawn above its
	// transcript, and empty where its source carried none.
	SummaryHTML template.HTML
	// Recording is the audio or video a shown meeting was assembled from,
	// played above its transcript through /media. HeldRead says custody was
	// asked which captures it cites, so a nil Recording is a recording none
	// of them is rather than one nobody looked for.
	Recording *HeldCapture
	HeldRead  bool
	Summary   *Summary
	// CanFile offers the transcript form on the Meetings index, for a meeting
	// custody does not hold yet; an open meeting offers none.
	CanFile bool
	// CanHide offers a shown document's hide to its reader (hide.go).
	CanHide bool
	// CanRefetch offers a shown meeting held from Jamie its fetch again, to
	// a reader who may correct it (refetch.go).
	CanRefetch bool
	// CanShare offers a shown session's team share to its owner, and Shared
	// says whether it is shared now (share.go).
	CanShare, Shared bool
	Transcript       *transcriptView
	// Overrides is a shown meeting's, where Overrides is given, and Override
	// an assertion awaiting y.
	Overrides *overridesView
	Override  *overrideConfirm
	// Proposals is a shown meeting's proposed issues, where Proposals is
	// given and the reader is known; nil where none was proposed.
	Proposals *proposalsView
	// Said is a write's receipt, its use case's words: Done where it wrote,
	// a refusal otherwise, BackTo the meeting it named, "" the index.
	Said   string
	Done   bool
	BackTo string
	// ListPath is the listing the page is drawn as, relative so a prefix
	// holds: "./" the front page, "meetings" or a section; ListParams its
	// state, every parameter but open; and Open the locator open beside it,
	// Document, "" where none is.
	ListPath   string
	ListParams url.Values
	Open       string
	// Base climbs from a review drawn at a deeper path, a post's, to where
	// the lanes' relative links start; "" everywhere else.
	Base   string
	status int
}

// Reviewing is whether the content lane holds a review, a write's receipt or
// a held capture's viewer (review in page.html) rather than a document.
func (v pageView) Reviewing() bool {
	return v.Viewer != nil || v.Transcript != nil || v.Override != nil || v.Said != ""
}

// OpenHref is the listing as drawn with locator open beside it: what a row
// links to, so the URL names the listing's state and the open item both, the
// item last.
func (v pageView) OpenHref(locator string) string {
	open := url.Values{"open": {locator}}.Encode()
	if len(v.ListParams) == 0 {
		return v.ListPath + "?" + open
	}
	return v.ListPath + "?" + v.ListParams.Encode() + "&" + open
}

// CloseHref is the listing as drawn with nothing open.
func (v pageView) CloseHref() string {
	if len(v.ListParams) == 0 {
		return v.ListPath
	}
	return v.ListPath + "?" + v.ListParams.Encode()
}

// SearchKeeps are the listing's parameters a search sent from it carries as
// hidden inputs, so it keeps the listing's scope: all but what the search
// form itself sets, and the page, which a new search starts again from.
func (v pageView) SearchKeeps() [][2]string {
	var kept [][2]string
	for _, key := range slices.Sorted(maps.Keys(v.ListParams)) {
		if key == "query" || key == "mode" || key == "page" {
			continue
		}
		for _, value := range v.ListParams[key] {
			kept = append(kept, [2]string{key, value})
		}
	}
	return kept
}

// row is a listing's entry as its row draws it: where it opens, whether it
// is the one open, and whether it leads with its kind's mark.
type row struct {
	Entry
	Href       string
	Open, Lead bool
	// Brand is the harness Mark a listing's session row leads with in its
	// Glyph's place; the front's rows keep their kind's.
	Brand string
}

// Row is entry's row on this listing. A row leads with its kind's mark only
// where its neighbours' kinds differ, the front's or a section mixing kinds,
// or where a session's harness has a Mark, which tells sessions apart.
func (v pageView) Row(entry Entry) row {
	r := row{Entry: entry, Href: v.OpenHref(entry.Locator), Open: v.Open != "" && entry.Locator == v.Open, Lead: v.Listing == nil || v.Listing.Mixed}
	if v.Listing != nil {
		r.Brand = entry.Mark()
	}
	return r
}

// FilesMeeting is whether the Meetings page offers its Add missing meeting
// card below the listing: a reader who may file, nothing open or searched.
func (v pageView) FilesMeeting() bool {
	return v.CanFile && v.Front.Calendar != nil && v.Listing == nil && v.Document == nil && !v.Reviewing() && v.Terms == "" && v.Meaning == nil
}

// Beside is whether a lane is drawn beside the listing: the document open,
// or, with none open and nothing searched, the front's summary or the
// meetings' grid.
func (v pageView) Beside() bool {
	if v.Document != nil || v.Reviewing() {
		return true
	}
	if v.Terms != "" {
		return false
	}
	return v.FrontPage && v.Summary != nil || v.Front.Calendar != nil && (v.Front.Calendar.Grid || v.Front.Calendar.Unit == "week")
}

func (p *Page) view(r *http.Request) pageView {
	reader, _ := ReaderFrom(r.Context())
	// A search is by meaning where a semantic index answers one, the
	// Meilisearch hybrid read serve wires, and by exact words where none does.
	mode := "exact"
	if p.answers.semantic != nil {
		mode = "meaning"
	}
	return pageView{Tokens: corpusTokens, Favicon: corpusFavicon, Reader: reader, Scope: scopeOf(r.Context()), Here: "front", Mode: mode}
}

// index answers the corpus page's front and search: the request read and
// checked, every entry listed, then the query answered or the front drawn.
func (p *Page) index(w http.ResponseWriter, r *http.Request) {
	if entries, doc, ok := p.listed(w, r); ok {
		p.drawIndex(w, r, entries, doc)
	}
}

// listed is what every listing route starts from: all List returned, and the
// document its open parameter names, nil where it names none. A document the
// reader may not read is 404, as /show's is; ok false says the answer is sent.
func (p *Page) listed(w http.ResponseWriter, r *http.Request) (entries []Entry, doc *Document, ok bool) {
	endList := steptrace.Step(r.Context(), "list")
	entries, err := p.answers.corpus.List(r.Context())
	endList()
	if err != nil {
		p.fail(w, r, err)
		return nil, nil, false
	}
	entries = samePeople(entries)
	locator := r.URL.Query().Get("open")
	if locator == "" {
		return entries, nil, true
	}
	opened, found, err := p.answers.corpus.Fetch(r.Context(), locator)
	switch {
	case err != nil:
		p.fail(w, r, err)
		return nil, nil, false
	case !found:
		http.NotFound(w, r)
		return nil, nil, false
	}
	return entries, &opened, true
}

func (p *Page) drawIndex(w http.ResponseWriter, r *http.Request, entries []Entry, doc *Document) {
	asked, refused := p.indexRequest(r)
	if refused != "" {
		http.Error(w, refused, http.StatusBadRequest)
		return
	}
	view := asked.view
	view.listed, view.listedOK = entries, true
	view.lane(r, "./")
	if view.Terms != "" {
		// The Filter menu stays, its selection keeping the hits to what it keeps.
		kept, facets := menu(filter{fields: view.Filter.fields}.apply(entries), p.properties(entries), offered["./"], r.URL.Query())
		view.link(p.properties(entries), facets)
		var scope []Entry
		if view.FilterCount() > 0 {
			scope = append(make([]Entry, 0, len(kept)), kept...) // not nil where it keeps none
		}
		p.search(r.Context(), &view, entries, scope)
	} else {
		end := steptrace.Step(r.Context(), "front")
		p.front(r, &view, entries, asked.page)
		end()
	}
	p.draw(w, r, view, doc)
}

// lane names the listing view is drawn in, at path, from r's own parameters:
// everything but open, the one thing a row changes.
func (v *pageView) lane(r *http.Request, path string) {
	v.ListPath, v.ListParams = path, r.URL.Query()
	v.ListParams.Del("open")
	v.Open = r.URL.Query().Get("open")
}

// draw opens doc beside view's listing, where one is open, and renders it.
func (p *Page) draw(w http.ResponseWriter, r *http.Request, view pageView, doc *Document) {
	if fill, ok := r.Context().Value(besideKey{}).(func(*pageView)); ok {
		fill(&view)
		p.render(w, r, view)
		return
	}
	if doc != nil {
		if err := p.open(r, &view, *doc); err != nil {
			p.fail(w, r, err)
			return
		}
	}
	p.render(w, r, view)
}

// search answers view's query by meaning or exactly, kept to scope, the
// listing it was asked from, where scope is not nil. A failed search is its
// own state, never zero hits or a search that did not run: its count is
// unknown, so nothing is drawn as one, and the error is for the log.
func (p *Page) search(ctx context.Context, view *pageView, entries, scope []Entry) {
	var err error
	if view.Mode == "meaning" {
		end := steptrace.Step(ctx, "meaning")
		err = p.meaning(ctx, view, entries, scope)
		end()
	} else {
		end := steptrace.Step(ctx, "search")
		var hits []Hit
		hits, err = p.answers.corpus.Search(ctx, view.Terms, SearchAll)
		view.Hits = within(kept(view.Filter, narrow(hits, view.View), entries), scope)
		rows := rowsOf(entries)
		for i, h := range view.Hits {
			e, ok := rows[h.Locator]
			if !ok {
				continue
			}
			view.Hits[i].Title = cmp.Or(e.RowTitle(), h.Title)
			if h.Source == "slack" && strings.HasSuffix(h.Line, h.Locator) {
				// The hit fell back to its title, a locator: its row's words stand in.
				view.Hits[i].Line, view.Hits[i].Marks = e.Excerpt, nil
			}
		}
		end()
	}
	if err != nil {
		p.logger.ErrorContext(ctx, "corpus page: a search failed", "err", err)
		view.Hits, view.Meaning, view.Models = nil, nil, nil
		view.SearchFailed, view.status = true, http.StatusInternalServerError
	}
}

// rowsOf is entries by locator, so a hit is titled as its row is: a message
// the source gave no subject has its first words, never its locator.
func rowsOf(entries []Entry) map[string]Entry {
	rows := make(map[string]Entry, len(entries))
	for _, e := range entries {
		rows[e.Locator] = e
	}
	return rows
}

// within keeps the hits whose document scope holds, in their order; a nil
// scope is the whole corpus.
func within[T located](hits []T, scope []Entry) []T {
	if scope == nil {
		return hits
	}
	in := make(map[string]bool, len(scope))
	for _, entry := range scope {
		in[entry.Locator] = true
	}
	return slices.DeleteFunc(hits, func(hit T) bool {
		_, locator := hit.at()
		return !in[locator]
	})
}

// indexAsk is the index's request read: the view it starts from, and where
// the front's calendar is drawn, at which month or week and as what.
type indexAsk struct {
	view        pageView
	month, week time.Time
	as          presentation
	// page is which of the front's pages of frontRows, from 1.
	page int
}

// indexRequest reads and checks the index's request, or says in words why it
// is refused: an unknown view, mode, month, week or calendar presentation.
func (p *Page) indexRequest(r *http.Request) (indexAsk, string) {
	query := r.URL.Query()
	view := p.view(r)
	view.Query = strings.TrimSpace(query.Get("query"))
	view.View = query.Get("view")
	if view.View != "" && !slices.Contains(views, view.View) {
		return indexAsk{}, "no such view: " + view.View
	}
	switch mode := query.Get("mode"); mode {
	case "":
	case "exact", "meaning":
		view.Mode = mode
	default:
		return indexAsk{}, "a mode is exact or meaning: " + mode
	}
	view.Filter, view.Terms = filterOf(r)
	ask := indexAsk{view: view}
	if month := query.Get("month"); month != "" {
		var err error
		if ask.month, err = time.Parse("2006-01", month); err != nil {
			return indexAsk{}, "a month is YYYY-MM: " + month
		}
	}
	if day := query.Get("week"); day != "" {
		var err error
		if ask.week, err = time.Parse(time.DateOnly, day); err != nil {
			return indexAsk{}, "a week is any of its days, YYYY-MM-DD: " + day
		}
	}
	ask.page = 1
	if n := query.Get("page"); n != "" {
		var err error
		if ask.page, err = strconv.Atoi(n); err != nil || ask.page < 1 {
			return indexAsk{}, "a page is a whole number from 1: " + n
		}
	}
	var ok bool
	if ask.as, ok = presentationOf(query.Get("calendar")); !ok {
		return indexAsk{}, "a calendar is drawn as agenda or grid: " + query.Get("calendar")
	}
	return ask, ""
}

// ModeHref is this search in the other mode, on the listing it was asked
// from with all its state, so switching is a plain link the server answers.
func (v pageView) ModeHref(mode string) string {
	q := maps.Clone(v.ListParams)
	q.Set("mode", mode)
	q.Del("page")
	return v.ListPath + "?" + q.Encode()
}

// front draws the index with no query: one list of every entry the filter
// keeps, whatever its kind, newest first, page ask.page of frontRows.
func (p *Page) front(r *http.Request, view *pageView, entries []Entry, page int) {
	view.FrontPage = true
	all, facets := menu(recent(filter{fields: view.Filter.fields}.apply(entries)), p.properties(entries), offered["./"], r.URL.Query())
	from := min((page-1)*frontRows, len(all))
	to := min(from+frontRows, len(all))
	view.Front.Recent = p.withIcons(r.Context(), all[from:to])
	view.Front.Total = len(all)
	if to < len(all) {
		view.Front.More = view.href(setParam("page", strconv.Itoa(page+1)))
	}
	view.link(p.properties(entries), facets)
	view.Summary = p.summary(r)
}

// drawCalendar draws meetings on base: at week where one is asked, else at
// asked's month, else the newest's, else now's, a month drawn as its agenda
// unless as is its grid, today marked.
func drawCalendar(base string, meetings []Entry, asked, week time.Time, f filter, as presentation, now time.Time) *calendar {
	var cal *calendar
	if !week.IsZero() {
		cal = newWeekCalendar(base, meetings, week, f, as)
	} else {
		month, dated := newestMonth(meetings)
		if !asked.IsZero() {
			month = asked
		} else if !dated {
			month = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		}
		cal = newCalendar(base, meetings, month, f, as)
	}
	cal.at(now, f)
	return cal
}

// meetings draws the front's calendar as a page of its own, from the same
// List under the same filter, its links staying here. Asked no unit, it opens
// as the reader's volume of meetings says (openingOf); it is drawn with no
// meeting too, so the way to another is never taken away.
// The line's words search the meetings the filter keeps, whatever unit is
// drawn, the hits in the agenda's place.
func (p *Page) meetings(w http.ResponseWriter, r *http.Request) {
	if entries, doc, ok := p.listed(w, r); ok {
		p.drawMeetings(w, r, entries, doc)
	}
}

func (p *Page) drawMeetings(w http.ResponseWriter, r *http.Request, entries []Entry, doc *Document) {
	ask, refused := p.indexRequest(r)
	if refused != "" {
		http.Error(w, refused, http.StatusBadRequest)
		return
	}
	view := ask.view
	view.Here = "meetings"
	view.listed, view.listedOK = entries, true
	var readable []Entry
	for _, entry := range entries {
		if viewOf(entry.Source, entry.Locator) == "meetings" {
			readable = append(readable, entry)
		}
	}
	now := time.Now().UTC()
	ask.month, ask.week = openedUnit(ask.month, ask.week, readable, doc, now, r.URL.Query().Has("calendar"))
	props := ownMeetings(r, p.properties(entries))
	readable, facets := menu(filter{fields: view.Filter.fields}.apply(readable), props, offered["meetings"], r.URL.Query())
	view.Front.Calendar = drawCalendar("meetings", readable, ask.month, ask.week, view.Filter, ask.as, now)
	view.lane(r, "meetings")
	// The unit drawn is named, so a row opened from it reloads to it.
	if !ask.week.IsZero() {
		view.ListParams.Set("week", ask.week.Format(time.DateOnly))
	} else {
		view.ListParams.Set("month", ask.month.Format("2006-01"))
	}
	if doc != nil {
		view.Open = doc.Locator
	}
	view.link(props, facets)
	view.Front.Calendar.link(view)
	if view.Terms != "" {
		p.search(r.Context(), &view, entries, readable)
	}
	// Filing a missing meeting is the Meetings page's alone, not the front's.
	view.CanFile = p.transcripts != nil && view.Reader != ""
	p.draw(w, r, view, doc)
}

// ownMeetings is props with the participant property opening, for a corpus
// admin (CorpusAdminFrom), on the admin's own address: an admin reads every
// meeting, so /meetings opens on theirs, as though ?participant= named them.
// It is the property's Default, so its chip draws it and its × writes
// inputAny, every meeting. A participant, source or line the request
// carries wins, as does any reader not marked admin, who is answered props.
func ownMeetings(r *http.Request, props []filterProperty) []filterProperty {
	reader, known := ReaderFrom(r.Context())
	reader = strings.ToLower(strings.TrimSpace(reader))
	q := r.URL.Query()
	if !known || reader == "" || !CorpusAdminFrom(r.Context()) || q.Has("participant") || q.Has("source") || strings.TrimSpace(q.Get("query")) != "" {
		return props
	}
	props = slices.Clone(props)
	for i := range props {
		if props[i].Param == "participant" {
			props[i].Default = []string{reader}
		}
	}
	return props
}

// openedUnit is the month or week /meetings draws: the one asked where either
// is; else, for doc opened with none asked, a deep link's, its own month where
// readable dates it; else opened's choice.
func openedUnit(month, week time.Time, readable []Entry, doc *Document, now time.Time, presentation bool) (time.Time, time.Time) {
	if !month.IsZero() || !week.IsZero() {
		return month, week
	}
	if doc != nil {
		if at := slices.IndexFunc(readable, func(e Entry) bool { return e.Locator == doc.Locator && dated(e) }); at >= 0 {
			day, _ := time.Parse(time.DateOnly, readable[at].Date)
			return time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.UTC), time.Time{}
		}
	}
	return opened(readable, now, presentation)
}

// opened is where /meetings opens when asked no month or week, by the
// reader's volume (openingOf): a week, or a month. A request that names how a
// month is drawn, calendar=, asks for a month whatever the volume: a week
// draws no grid.
func opened(readable []Entry, now time.Time, presentation bool) (month, week time.Time) {
	o := openingOf(readable, now)
	switch {
	case o.Unit == "week" && presentation:
		return time.Date(o.At.Year(), o.At.Month(), 1, 0, 0, 0, 0, time.UTC), time.Time{}
	case o.Unit == "week":
		return time.Time{}, o.At
	}
	return o.At, time.Time{}
}

// listing is one section whole: its title and every entry of it, and the
// checkboxes that narrow it where its entries carry something to narrow by.
type listing struct {
	Section, Title string
	// Entries are one page of the section, Total its whole count, and Older
	// the link to the next page, "" on the last (paged).
	Entries []Entry
	Total   int
	Older   string
	// Groups are Entries grouped as the Display menu asks, nil ungrouped.
	Groups []group
	// Mixed is whether the section's rows lead with a mark: its entries are
	// of more than one kind, or one bears its harness's Mark.
	Mixed bool
}

// bySessionFact orders sessions most first by what fact reads of each,
// newest first among equals, and a session whose facts were not counted
// last: unknown is not zero.
func bySessionFact(entries []Entry, fact func(SessionFacts) int) {
	slices.SortStableFunc(entries, func(a, b Entry) int {
		switch {
		case a.Session == nil && b.Session == nil:
			return 0
		case a.Session == nil:
			return 1
		case b.Session == nil:
			return -1
		}
		return cmp.Compare(fact(*b.Session), fact(*a.Session))
	})
}

// group is one value's entries, newest first.
type group struct {
	Name    string
	Entries []Entry
}

// listings are the sections a route lists whole, by title: the index's
// bounded sections, and the meetings the calendar could not place.
var listings = map[string]string{
	"literature": "Literature",
	"feeds":      "Feeds",
	"library":    "Library",
	"inbox":      "Inbox",
	"undated":    "Undated meetings",
}

// listing draws one section whole, from the same List and under the same
// filter as the index, so it shows no entry the index could not have. Its
// form's options are read off the section under the participant filter, so
// narrowing never takes away the way back.
func (p *Page) listing(section, title string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if entries, doc, ok := p.listed(w, r); ok {
			p.list(w, r, section, title, entries, doc)
		}
	}
}

// displays are each listing's Display menu, by section: its orders and its
// groupings, each the default first; a listing not named has neither.
var displays = map[string]display{
	sessionSource: {Orders: []option{{Name: "", Word: "Newest first"}, {Name: "turns", Word: "Most turns"}, {Name: "size", Word: "Largest"}}},
	// The feeds' publication order is order=feed: order=publication is an
	// old URL's grouping (displayOf).
	"feeds":      {Orders: []option{{Name: "", Word: "Newest first"}, {Name: "feed", Word: "Publication"}}, Groups: []option{{Name: "", Word: "No grouping"}, {Name: "publication", Word: "Publication"}}},
	"inbox":      {Groups: []option{{Name: "", Word: "No grouping"}, {Name: "channel", Word: "Channel"}}},
	"slack":      {Groups: []option{{Name: "", Word: "No grouping"}, {Name: "channel", Word: "Channel"}}},
	"literature": {Groups: []option{{Name: "", Word: "No grouping"}, {Name: "server", Word: "Server"}}},
	"library":    {Groups: []option{{Name: "", Word: "No grouping"}, {Name: "source", Word: "Source"}}},
	"zotero":     {Groups: []option{{Name: "", Word: "No grouping"}, {Name: "type", Word: "Type"}}},
}

// displayOf is section's Display menu as r asks it, or in words why r's
// order or group is refused. An old feeds URL's order=publication is its
// grouping.
func displayOf(r *http.Request, section string) (*display, string, string, string) {
	q := r.URL.Query()
	order, grouping := q.Get("order"), q.Get("group")
	if order == "publication" {
		// An old URL's: the feeds grouped by publication, elsewhere newest.
		order = ""
		if section == "feeds" && grouping == "" {
			grouping = "publication"
		}
	}
	if order == "newest" {
		order = ""
	}
	d, ok := displays[section]
	orders, found := chosen(d.Orders, order)
	if !found {
		return nil, "", "", "an order is one of " + names(d.Orders, "newest") + ": " + order
	}
	groups, found := chosen(d.Groups, grouping)
	if !found {
		return nil, "", "", "a grouping is one of " + names(d.Groups, "none") + ": " + grouping
	}
	if !ok {
		return nil, order, grouping, ""
	}
	return &display{Orders: orders, Groups: groups}, order, grouping, ""
}

// chosen is opts, the one asked in force, the first where "" is asked;
// false where none is the one asked.
func chosen(opts []option, asked string) ([]option, bool) {
	out := slices.Clone(opts)
	at := slices.IndexFunc(out, func(o option) bool { return o.Name == asked })
	if asked == "" && len(out) > 0 {
		at = 0
	}
	if at < 0 {
		return nil, asked == ""
	}
	out[at].On = true
	return out, true
}

// names are opts' names in words, the default's as def.
func names(opts []option, def string) string {
	words := []string{def}
	for _, o := range opts[min(1, len(opts)):] {
		words = append(words, o.Name)
	}
	return strings.Join(words, ", ")
}

// list draws section, titled, from entries, all List returned, doc open
// beside it where one is. A search from it is kept to what it shows.
func (p *Page) list(w http.ResponseWriter, r *http.Request, section, title string, entries []Entry, doc *Document) {
	view, order, grouping, refused := p.listView(r, section, entries)
	if refused != "" {
		http.Error(w, refused, http.StatusBadRequest)
		return
	}
	props := p.properties(entries)
	shown, facets := p.sectionEntries(r, section, view.Filter, entries, props)
	shown = ordered(shown, order)
	landOn(r, shown, doc)
	view.lane(r, section)
	if doc != nil {
		view.Open = doc.Locator
	}
	// The menus link the display in force as it is written now, an old
	// URL's order=publication as its grouping.
	view.ListParams.Del("order")
	view.ListParams.Del("group")
	setParam("order", order)(view.ListParams)
	setParam("group", grouping)(view.ListParams)
	view.link(props, facets)
	if view.Terms != "" {
		p.search(r.Context(), &view, entries, shown)
	}
	list := &listing{Section: section, Title: title, Total: len(shown)}
	list.Mixed = slices.ContainsFunc(shown, func(e Entry) bool { return e.Glyph() != shown[0].Glyph() || e.Mark() != "" })
	if list.Entries, list.Older, refused = paged(r, shown); refused != "" {
		http.Error(w, refused, http.StatusBadRequest)
		return
	}
	list.Groups = groupedBy(list.Entries, grouping)
	view.Listing = list
	p.draw(w, r, view, doc)
}

// listView is section's page as r asks it, its order and grouping, or in
// words why r's display or mode is refused.
func (p *Page) listView(r *http.Request, section string, entries []Entry) (view pageView, order, grouping, refused string) {
	shape, order, grouping, refused := displayOf(r, section)
	if refused != "" {
		return view, "", "", refused
	}
	view = p.view(r)
	view.Here = section
	view.listed, view.listedOK = entries, true
	view.Filter, view.Terms = filterOf(r)
	view.Query = strings.TrimSpace(r.URL.Query().Get("query"))
	view.Display = shape
	switch mode := r.URL.Query().Get("mode"); mode {
	case "":
	case "exact", "meaning":
		view.Mode = mode
	default:
		return view, "", "", "a mode is exact or meaning: " + mode
	}
	return view, order, grouping, ""
}

// sectionEntries are section's entries of all, newest first under kept,
// narrowed by r's Filter menu, and that menu's facets.
func (p *Page) sectionEntries(r *http.Request, section string, kept filter, all []Entry, props []filterProperty) ([]Entry, []filterFacet) {
	var whole []Entry
	for _, entry := range all {
		kind := viewOf(entry.Source, entry.Locator)
		if kind == section || section == "undated" && kind == "meetings" && !dated(entry) || kind != "meetings" && entry.Source == section {
			whole = append(whole, entry)
		}
	}
	whole = filter{fields: kept.fields}.apply(recent(whole))
	if slices.ContainsFunc(whole, func(e Entry) bool { return e.Source == "feed" }) {
		whole = p.withTopics(r.Context(), p.withIcons(r.Context(), whole))
	}
	shown, facets := menu(whole, props, offered[section], r.URL.Query())
	if topics := selected(r.URL.Query(), props[slices.IndexFunc(props, func(p filterProperty) bool { return p.Param == "topic" })]); len(topics) == 1 {
		// Under one asked topic an entry keeps no Topic to draw: the chip
		// says it of every entry, and drawn on each it would only repeat it.
		shown = slices.Clone(shown)
		for i := range shown {
			shown[i].Topic = nil
		}
	}
	return shown, facets
}

// ordered is shown in order, newest first where order is "".
func ordered(shown []Entry, order string) []Entry {
	switch order {
	case "turns":
		bySessionFact(shown, func(f SessionFacts) int { return f.Turns })
	case "size":
		bySessionFact(shown, func(f SessionFacts) int { return f.Bytes })
	case "feed":
		shown = slices.Clone(shown)
		slices.SortStableFunc(shown, func(a, b Entry) int { return strings.Compare(a.PublicationLabel(), b.PublicationLabel()) })
	}
	return shown
}

// landOn asks r for the page of shown that holds doc where r asks none: an
// item opened with no page asked, a deep link's, is drawn on its page.
func landOn(r *http.Request, shown []Entry, doc *Document) {
	if doc == nil || r.URL.Query().Has("page") {
		return
	}
	if at := slices.IndexFunc(shown, func(e Entry) bool { return e.Locator == doc.Locator }); at >= listingPage {
		q := r.URL.Query()
		q.Set("page", strconv.Itoa(at/listingPage+1))
		r.URL.RawQuery = q.Encode()
	}
}

// groupedBy is entries under grouping's headings, nil where it is none.
func groupedBy(entries []Entry, grouping string) []group {
	switch grouping {
	case "publication":
		return grouped(entries, Entry.PublicationLabel)
	case "channel":
		return grouped(entries, func(e Entry) string { return cmp.Or(e.ChannelLabel(), e.SourceLabel()) })
	case "server":
		return grouped(entries, func(e Entry) string { return cmp.Or(server(e), "Server not named") })
	case "source":
		return grouped(entries, Entry.SourceLabel)
	case "type":
		return grouped(entries, func(e Entry) string {
			return cmp.Or(slices.Concat(citationValues("type", e.Citation), []string{"Type not held"})...)
		})
	}
	return nil
}

// listingPage is the most rows a listing draws at once: the whole of a
// large section drawn as one page cost a reader most of a second (/inbox).
const listingPage = 200

// paged is ?page='s slice of entries, 1 the newest, the href of the page
// after it where there is one, or in words why the page is refused.
func paged(r *http.Request, entries []Entry) ([]Entry, string, string) {
	page := 1
	if asked := r.URL.Query().Get("page"); asked != "" {
		n, err := strconv.Atoi(asked)
		if err != nil || n < 1 {
			return nil, "", "a page is a whole number from 1: " + asked
		}
		page = n
	}
	start := min((page-1)*listingPage, len(entries))
	end := min(start+listingPage, len(entries))
	older := ""
	if end < len(entries) {
		query := r.URL.Query()
		query.Set("page", strconv.Itoa(page+1))
		older = "?" + query.Encode()
	}
	return entries[start:end], older, ""
}

// sourceListing is one source's listing, at the source's own name: what
// the nav's entry for it opens (navOf). A source the reader holds nothing of
// is 404, exactly as one that does not exist.
func (p *Page) sourceListing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	source := r.PathValue("source")
	entries, doc, ok := p.listed(w, r)
	if !ok {
		return
	}
	at := slices.IndexFunc(entries, func(e Entry) bool {
		return e.Source == source && viewOf(e.Source, e.Locator) != "meetings"
	})
	if at < 0 {
		http.NotFound(w, r)
		return
	}
	p.list(w, r, source, entries[at].SourceLabel(), entries, doc)
}

// grouped groups entries by what name reads of each, the groups by name and
// each in List's order.
func grouped(entries []Entry, name func(Entry) string) []group {
	var groups []group
	for _, entry := range entries {
		at := slices.IndexFunc(groups, func(g group) bool { return g.Name == name(entry) })
		if at < 0 {
			groups = append(groups, group{Name: name(entry)})
			at = len(groups) - 1
		}
		groups[at].Entries = append(groups[at].Entries, entry)
	}
	slices.SortStableFunc(groups, func(a, b group) int { return strings.Compare(a.Name, b.Name) })
	return groups
}

// meaning answers view's query as document-search-semantic does, so the page
// and the row cannot disagree about an index not consulted, the index
// narrowed beside the reader's filter by view's own; then narrows and
// filters its passages as an exact search's hits are, and keeps those
// holding every quoted phrase, which the index ranks but cannot require,
// its nearest passages answering beside its keyword matches.
func (p *Page) meaning(ctx context.Context, view *pageView, entries, scope []Entry) error {
	narrowing := view.Filter.narrowing(entries, view.View)
	if scope != nil {
		narrowing.Sets = append(narrowing.Sets, scopeSet(scope, entries))
	}
	answer, err := p.answers.semanticWithin(ctx, view.Terms, narrowing)
	if err != nil {
		return err
	}
	result, _ := answer.Data.(SemanticResult)
	for _, passage := range result.Hits {
		if model := passage.Provenance.Model; model != "" && !slices.Contains(view.Models, model) {
			view.Models = append(view.Models, model)
		}
	}
	result.Hits = holding(view.Filter.phrases, within(kept(view.Filter, narrow(result.Hits, view.View), entries), scope))
	rows, names := rowsOf(entries), slackDirectory(entries)
	for i, h := range result.Hits {
		if e, ok := rows[h.Locator]; ok {
			result.Hits[i].Title = cmp.Or(e.RowTitle(), h.Title)
		}
		switch h.Source {
		case "slack":
			known := maps.Clone(names)
			maps.Copy(known, slackUsers(h.Passage))
			result.Hits[i].Passage = messageSnippet(h.Passage, known, true)
		case "hubspot":
			result.Hits[i].Passage = messageSnippet(h.Passage, nil, false)
		}
	}
	view.Meaning = &result
	return nil
}

// scopeLocators is the most documents a listing's search names the index
// one by one: a larger listing is sent as its sources, within keeping only
// its documents after, so a search there can answer fewer passages than
// asked.
const scopeLocators = 1000

// scopeSet is the listing scope as the index narrows by it: its documents
// themselves where the listing holds fewer than its sources do and no more
// than scopeLocators, so the index spends its cap on the listing alone;
// otherwise its sources.
func scopeSet(scope, entries []Entry) NarrowSet {
	sources := sourcesWhere(scope, false, func(Entry) bool { return true })
	whole := 0
	for _, e := range entries {
		if slices.Contains(sources.Values, e.Source) {
			whole++
		}
	}
	if len(scope) < whole && len(scope) <= scopeLocators {
		return locatorsWhere(scope, false, func(Entry) bool { return true })
	}
	return sources
}

// show is a deep link to one document, drawn as a row opened is: beside its
// own listing, the meetings for a meeting and its source's for any other, at
// the month or page that holds it, so a jump straight to it is still a
// drill-down with the way back on the page.
func (p *Page) show(w http.ResponseWriter, r *http.Request) {
	doc, found, err := p.answers.corpus.Fetch(r.Context(), r.URL.Query().Get("locator"))
	if err != nil {
		p.fail(w, r, err)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	p.showIn(w, r, doc)
}

// showIn draws doc beside its own listing, as show does.
func (p *Page) showIn(w http.ResponseWriter, r *http.Request, doc Document) {
	entries, err := p.answers.corpus.List(r.Context())
	if err != nil {
		p.fail(w, r, err)
		return
	}
	section := sourceHref(doc.Source)
	if viewOf(doc.Source, doc.Locator) == "meetings" {
		section = "meetings"
	}
	in := r.Clone(r.Context())
	in.URL.Path, in.URL.RawQuery = "/"+section, url.Values{"open": {doc.Locator}}.Encode()
	if section == "meetings" {
		p.drawMeetings(w, in, entries, &doc)
		return
	}
	title, ok := listings[section]
	if !ok {
		title = Entry{Source: doc.Source}.SourceLabel()
	}
	p.list(w, in, section, title, entries, &doc)
}

// open draws doc beside view's listing: its words in the content lane and
// its record in the property aside.
func (p *Page) open(r *http.Request, view *pageView, doc Document) error {
	view.Open = doc.Locator
	body, fields := split(doc.Markdown)
	var summary string
	var err error
	switch {
	case doc.Metadata != nil:
		summary, body = openMeeting(view, doc.Metadata, body)
		view.People = withNames(doc.Metadata.People(), doc.Locator, view.listed)
	case doc.Source == sessionSource:
		body, err = openSession(view, fields, body, len(doc.Markdown))
	default:
		if body, err = p.openItem(r, view, doc, fields, body); err == nil {
			view.Properties = withLocator(view.Properties, doc.Locator)
		}
	}
	if err != nil {
		return err
	}
	if err := renderBody(view, doc.Metadata != nil, body, summary); err != nil {
		return err
	}
	view.Document = &doc
	// Hide is a meeting's: a library item, a message or a session offers none.
	view.CanHide = p.hides != nil && view.Reader != "" && doc.Metadata != nil
	p.refetchOffer(r, view, doc)
	if p.shares != nil && view.Reader != "" && doc.Source == sessionSource {
		if view.CanShare, view.Shared, err = p.shares.Sharing(r.Context(), doc.Locator); err != nil {
			return err
		}
	}
	if doc.Metadata != nil {
		return p.meeting(r, view)
	}
	return nil
}

// openSession draws an agent session as the aside's own rows and turns, so
// its body is drawn by neither. Its own rows keep sessionProperties' order,
// not propertyOrder's: a session is read by what ran before when.
func openSession(view *pageView, fields []field, body string, size int) (string, error) {
	var err error
	view.Session, err = sessionViewOf(fields, body, size, view.listed)
	view.Properties = append(sessionProperties(view.Session), properties(nil, slices.DeleteFunc(fields, func(f field) bool {
		return slices.Contains([]string{"startedAt", "endedAt", "agent", "model", "repository", "remote", "branch", "sessionId", "owner", "cwd"}, f.Name)
	}))...)
	return "", err
}

// openItem draws a library item or a message: its own facets, then the rows
// its source adds — a paper's server and date, a Slack message's channel and
// thread, a feed entry's publication and topic. The body it returns is ""
// where a thread draws it as turns.
func (p *Page) openItem(r *http.Request, view *pageView, doc Document, fields []field, body string) (string, error) {
	timed := slices.ContainsFunc(fields, func(f field) bool { return f.Name == "occurredAt" })
	fields = slices.DeleteFunc(fields, func(f field) bool {
		switch f.Name {
		case "via", "sourceKind":
			return f.Value == doc.Source
		case "dateSource", "datePrecision", "capturedAt", "seriesKey":
			// A capture's bookkeeping, not the document's; the markdown keeps it.
			return true
		case "date":
			return timed // the day of occurredAt, drawn with its time
		}
		return false
	})
	// A cited item's facets each link to its own source's listing
	// filtered by it, whichever source holds it.
	facetsOf(fields, sourceHref(doc.Source))
	rows := append([]property{{Key: "source", Draw: "source"}}, citationRows(doc, fields)...)
	var err error
	switch doc.Source {
	case "slack":
		var channel []property
		fields, channel, body, err = slackRows(view, doc, fields, body)
		rows = append(rows, channel...)
	case "feed":
		rows = append(rows, p.feedRows(r, view, doc, fields)...)
	}
	view.Properties = properties(rows, fields)
	return body, err
}

// citationRows are a cited item's server, a paper's alone, and its published
// date where its fields hold none.
func citationRows(doc Document, fields []field) []property {
	var rows []property
	if doc.Citation != nil && doc.Citation.Server != "" && doc.Source == "literature" {
		rows = append(rows, property{Key: "server", Label: "Server", Draw: "link", Value: doc.Citation.Server, Href: "/literature?" + url.Values{"server": {doc.Citation.Server}}.Encode()})
	}
	if doc.Citation != nil && doc.Citation.Published != "" && !slices.ContainsFunc(fields, func(f field) bool { return f.Name == "date" || f.Name == "occurredAt" }) {
		rows = append(rows, property{Key: "date", Label: "Date", Field: &field{Name: "date", Value: doc.Citation.Published}})
	}
	return rows
}

// slackRows names a Slack message's channel and members, and reads its
// thread into the view, whose turns then stand for its body.
func slackRows(view *pageView, doc Document, fields []field, body string) ([]field, []property, string, error) {
	names := slackDirectory(view.listed)
	maps.Copy(names, slackUsers(body))
	fields, channel := slackFacets(fields, doc.Entry().Channel(), names)
	var err error
	if view.Thread, err = slackThread(body, names); err == nil && len(view.Thread) > 0 {
		body = ""
	}
	return fields, channel, body, err
}

// feedRows are a feed entry's publication and the topic a model sorted it
// under, each where known.
func (p *Page) feedRows(r *http.Request, view *pageView, doc Document, fields []field) []property {
	var rows []property
	shown := p.withTopics(r.Context(), p.withIcons(r.Context(), []Entry{{Source: doc.Source, Locator: doc.Locator, SourceURL: frontmatterValue(fields, "sourceUrl")}}))
	if view.Publication = shown[0].PublicationBadge(); view.Publication != nil {
		rows = append(rows, property{Key: "publication", Label: "Publication", Draw: "publication"})
	}
	if t := shown[0].Topic; t != nil {
		// A model sorted it, so the row says which.
		rows = append(rows, property{Key: "topic", Label: "Topic", Draw: "link", Value: t.Label, Href: "/feeds?" + url.Values{"topic": {t.Name}}.Encode(), Title: "Sorted by " + cmp.Or(shown[0].TopicModel, "a model")})
	}
	return rows
}

// openMeeting draws a meeting's rows, its state and date where it has them,
// and cuts its summary from its words.
func openMeeting(view *pageView, m *Metadata, body string) (summary, rest string) {
	view.Properties = []property{{Key: "source", Draw: "source"}}
	if m.NeedsTranscript || m.Excluded != nil {
		view.Properties = append(view.Properties, property{Key: "state", Label: "State", Draw: "state"})
	}
	if m.Date != "" {
		view.Properties = append(view.Properties, property{Key: "date", Label: "Date", Draw: "meeting-date"})
	}
	view.Properties = append(view.Properties, property{Key: "participants", Label: "Participants", Draw: "attendees"})
	return cutSummary(body)
}

// withLocator ends an item's rows in its locator, as every kind's
// identifiers end in theirs: a session's in its id, a meeting's in its
// provenance drawer.
func withLocator(rows []property, locator string) []property {
	return properties(append(rows, property{Key: "locator", Label: "Locator", Draw: "id", Value: locator}), nil)
}

// renderBody renders a document's words: a meeting's with its summary
// apart, anything else's with the TeX it holds.
func renderBody(view *pageView, meeting bool, body, summary string) error {
	var err error
	if !meeting {
		view.Rendered, view.Math, err = convertWithMath(body)
	} else if view.Rendered, err = convert(body); err == nil {
		view.Rendered = colourSpeakers(view.Rendered)
	}
	if err == nil && meeting && summary != "" {
		view.SummaryHTML, err = convert(summary)
	}
	return err
}

// meeting draws what only a shown meeting has: the held
// captures it was assembled from and its recording among them, its
// overrides, and the issues its recorder proposed.
func (p *Page) meeting(r *http.Request, view *pageView) error {
	doc := *view.Document
	if len(doc.Metadata.Inputs) > 0 && p.answers.custody != nil {
		end := steptrace.Step(r.Context(), "meeting.kept")
		kept, err := p.answers.custody.Kept(r.Context(), doc.Metadata.Inputs)
		end()
		if err != nil {
			return err
		}
		view.HeldRead, view.Kept = true, kept
		for _, capture := range kept {
			if view.Recording == nil && slices.Contains(recordings, capture.Kind) {
				view.Recording = &capture
			}
		}
	}
	if p.overrides != nil {
		end := steptrace.Step(r.Context(), "meeting.overrides")
		view.Overrides = p.meetingOverrides(r, doc, view.Kept)
		end()
	}
	if p.proposals != nil {
		defer steptrace.Step(r.Context(), "meeting.proposals")()
		p.meetingProposals(r, view)
	}
	return nil
}

// recordings are the capture kinds a browser plays as a meeting's recording.
var recordings = []string{"audio", "video", "recording"}

func (p *Page) download(w http.ResponseWriter, r *http.Request) {
	key, locator := r.URL.Query().Get("key"), r.URL.Query().Get("locator")
	if key != "" && !strings.HasPrefix(key, "sha256:") {
		p.serveMedia(w, r, key, true)
		return
	}
	var (
		body              []byte
		name, contentType string
		found             bool
		err               error
	)
	switch {
	case key != "" && p.answers.custody != nil:
		body, found, err = p.answers.custody.Object(r.Context(), key)
		name, contentType = path.Base(key), "application/octet-stream"
	case locator != "":
		var doc Document
		doc, found, err = p.answers.corpus.Fetch(r.Context(), locator)
		body, name, contentType = []byte(doc.Markdown), path.Base(locator)+".md", "text/markdown; charset=utf-8"
	}
	switch {
	case err != nil:
		p.fail(w, r, err)
	case !found:
		http.NotFound(w, r)
	default:
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", `attachment; filename="`+safeName(name)+`"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(body)
	}
}

func (p *Page) media(w http.ResponseWriter, r *http.Request) {
	p.serveMedia(w, r, r.URL.Query().Get("key"), false)
}

// serveMedia streams a capture's bytes through ServeContent, which answers a
// Range, a conditional request and HEAD from the stream's seeks: a recording
// runs to a gigabyte, more than the service's memory, so it is never held.
// attached hands it over as a file rather than for the page to play.
func (p *Page) serveMedia(w http.ResponseWriter, r *http.Request, key string, attached bool) {
	if p.answers.custody == nil || key == "" {
		http.NotFound(w, r)
		return
	}
	media, found, err := p.answers.custody.Media(r.Context(), key)
	switch {
	case err != nil:
		p.fail(w, r, err)
		return
	case !found:
		http.NotFound(w, r)
		return
	}
	defer func() { _ = media.Close() }()
	mediaType := media.MediaType
	if attached || !inline(mediaType) {
		mediaType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mediaType)
	if attached {
		w.Header().Set("Content-Disposition", `attachment; filename="`+safeName(path.Base(key))+`"`)
	}
	if media.Generation != "" {
		w.Header().Set("ETag", `"`+string(media.Generation)+`"`)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", media.Modified, media)
}

// safeName keeps a download's name to characters no header can misread.
func safeName(name string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x80 && (r == '.' || r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
			return r
		}
		return '_'
	}, name)
}

// PaletteDiscovery is where page.js's query-line palette asks for values:
// DiscoveryPath, the reader's own discovery answer, so the palette offers no
// value the reader could not already ask that route for.
func (pageView) PaletteDiscovery() string { return DiscoveryPath }

// Label is a source key as the catalogue names it (SourceLabel), wherever
// a page draws a source.
func (pageView) Label(source string) string { return Entry{Source: source}.SourceLabel() }

// PaletteFields are the field names the palette offers at a token boundary,
// space-separated and sorted: filterFields, the fields Parse accepts here.
func (pageView) PaletteFields() string {
	return strings.Join(slices.Sorted(maps.Keys(filterFields)), " ")
}

// SyntaxHelp is the query line's reference under it: filterSyntax, every
// field the line's parser accepts, each with one example.
func (pageView) SyntaxHelp() []FieldSyntax { return filterSyntax }

// contentPolicy is the page's CSP. KaTeX, which page.html loads on a page
// with math, is the one thing it loads from elsewhere: cdnjs's copy of one
// version, its script and stylesheet pinned to their hashes there too.
const contentPolicy = "default-src 'none'; script-src 'self' " + katex + "; style-src 'unsafe-inline' " + katex + "; font-src " + katex + "; form-action 'self'; connect-src 'self'; media-src 'self'; frame-src 'self'; img-src data: 'self'"

// katex is where KaTeX is served from, one version.
const katex = "https://cdnjs.cloudflare.com/ajax/libs/KaTeX/0.16.11/"

// KaTeX is where page.html loads KaTeX from, the address contentPolicy allows.
func (pageView) KaTeX() string { return katex }

func (p *Page) render(w http.ResponseWriter, r *http.Request, view pageView) {
	defer steptrace.Step(r.Context(), "render")()
	if !view.listedOK {
		// A page that listed nothing itself (a document, an error) lists for
		// the nav alone; a List that fails leaves its counts unknown.
		entries, err := p.answers.corpus.List(r.Context())
		view.listed, view.listedOK = entries, err == nil
	}
	view.Shell = p.shell(view)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", contentPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if view.status != 0 {
		w.WriteHeader(view.status)
	}
	if err := pageTemplate.Execute(w, view); err != nil {
		p.logger.ErrorContext(r.Context(), "corpus page: render failed", "err", err)
	}
}

// besideKey carries, from beside to draw, what a page puts in the content
// lane in place of an open document.
type besideKey struct{}

// beside draws fill's review, receipt or viewer in the lanes: beside the
// listing /show draws locator in, its row current, or the front's where
// locator is "" or names nothing the reader may read. The page keeps its own
// URL, a post's, so Base climbs from it to where relative links start.
func (p *Page) beside(w http.ResponseWriter, r *http.Request, locator string, fill func(*pageView)) {
	base := strings.Repeat("../", strings.Count(r.URL.Path, "/")-1)
	in := r.Clone(context.WithValue(r.Context(), besideKey{}, func(v *pageView) { v.Base = base; fill(v) }))
	in.URL.RawQuery = ""
	if locator != "" {
		doc, found, err := p.answers.corpus.Fetch(r.Context(), locator)
		if err != nil {
			p.fail(w, r, err)
			return
		}
		if found {
			p.showIn(w, in, doc)
			return
		}
	}
	entries, err := p.answers.corpus.List(r.Context())
	if err != nil {
		p.fail(w, r, err)
		return
	}
	in.URL.Path = "/"
	p.drawIndex(w, in, entries, nil)
}

// serveScript is GET /page.js, the page's one script: plain JavaScript as
// progressive enhancement only (the package doc).
func serveScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(pageScript)
}

// summary is the reader's summary, or nil. A failure to read one is logged
// and leaves the page whole: the documents are what a reader came for.
func (p *Page) summary(r *http.Request) *Summary {
	if _, known := ReaderFrom(r.Context()); p.summaries == nil || !known {
		// A summary is one reader's alone, so the public scope has none,
		// however a store would answer.
		return nil
	}
	summary, shown, err := p.summaries.Summary(r.Context())
	if err != nil {
		p.logger.ErrorContext(r.Context(), "corpus page: the summary could not be read", "err", err)
	}
	if err != nil || !shown {
		return nil
	}
	return &summary
}

// fail logs and does not send, for serve's reason: a store's failure names
// paths on this machine.
func (p *Page) fail(w http.ResponseWriter, r *http.Request, err error) {
	p.logger.ErrorContext(r.Context(), "corpus page: an operation failed", "err", err)
	if errors.Is(err, ErrDependencyUnavailable) {
		w.Header().Set("Retry-After", "30")
		http.Error(w, "the listing is unavailable just now; retry shortly", http.StatusServiceUnavailable)
		return
	}
	http.Error(w, "the operation failed", http.StatusInternalServerError)
}

// pageTemplate is page.html over web's layout. Its print rules are the
// corpus's PDF: a server-side render was rejected, as a nineteenth shell-out
// or a PDF dependency for what the reader's browser already does.
//
//go:embed page.html
var pageFile embed.FS

var pageTemplate = web.Must(pageFile, "page.html")

//go:embed page.js
var pageScript []byte

// corpusTokens is the page's sheet: the shared Cappy sheet of 2026-11-02,
// branded cappy's, whose character and azure the corpus redesign of
// 2026-10-29 wears, replacing cappy-corpus's of 2026-10-17.
var (
	corpusTokens  = web.Shared("cappy")
	corpusFavicon = web.Favicon("cappy")
)
