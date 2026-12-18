package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// railOf is the shared frame's streams, whole.
func railOf(t *testing.T, body string) string {
	t.Helper()
	_, rail, ok := strings.Cut(body, `<ul class="shell-streams">`)
	if !ok {
		t.Fatalf("no rail:\n%s", body)
	}
	rail, _, _ = strings.Cut(rail, "</ul>")
	return rail
}

// Meetings leads the rail wherever it is drawn, ahead of the listings.
func TestTheRailListsMeetingsFirst(t *testing.T) {
	for _, target := range []string{"/", "/literature", "/meetings"} {
		rec := getAs(t, dashboardPage(nil), "ada@acme.example", target)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", target, rec.Code)
		}
		if rail := railOf(t, rec.Body.String()); !strings.HasPrefix(rail, `<li><a href="meetings"`) {
			t.Errorf("%s does not list Meetings first:\n%s", target, rail)
		}
	}
}

// /meetings is the front's calendar alone, under the line and its chips, the
// Meetings child current and no other section drawn.
func TestMeetingsDrawsTheCalendarAsAPageOfItsOwn(t *testing.T) {
	rec := getAs(t, dashboardPage(nil), "ada@acme.example", "/meetings?participant=bo@acme.example")
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /meetings = %d", rec.Code)
	}
	if rail := railOf(t, body); !strings.Contains(rail, `<a href="meetings" aria-current="page"`) || strings.Count(rail, `aria-current="page"`) != 1 {
		t.Errorf("/meetings does not mark Meetings alone current:\n%s", rail)
	}
	if !inOrder(body, `<h1 id="lane-title">Meetings</h1>`, `<form action="meetings" method="get" class="search" role="search">`, `<ul class="filter-chips" aria-label="Filters">`, `<a class="chip-clear" href="meetings?month=`, `<div class="cal-agenda">`) {
		t.Errorf("/meetings is not the line, its chips and the calendar:\n%s", body)
	}
	for _, gone := range []string{">review<", `id="reading"`, `class="streams"`, `id="sources"`} {
		if strings.Contains(body, gone) {
			t.Errorf("/meetings draws %q", gone)
		}
	}
}

// /meetings asked no unit opens a sparse reader on the month of their newest
// meeting (openingOf); a link naming a month still draws the month.
func TestMeetingsOpensASparseReaderOnAMonthAndAMonthLinkStillDrawsTheMonth(t *testing.T) {
	body := getAs(t, dashboardPage(nil), "ada@acme.example", "/meetings").Body.String()
	if !inOrder(body, "October 2026", `aria-label="Previous month"`, ">standup<") {
		t.Errorf("/meetings does not open a sparse reader on their newest month:\n%s", body)
	}
	body = getAs(t, dashboardPage(nil), "ada@acme.example", "/meetings?month=2026-10").Body.String()
	if !inOrder(body, `<span class="lane-sub cal-label">October 2026</span>`, `aria-label="Previous month"`, `aria-label="week view"`, ">standup<") {
		t.Errorf("a month link on /meetings does not draw the month:\n%s", body)
	}
}

// A reader no roster grants is drawn the calendar with no meeting in it.
func TestMeetingsShowsAnUngrantedReaderNoMeeting(t *testing.T) {
	rec := getAs(t, dashboardPage(nil), "dee@acme.example", "/meetings?month=2026-10")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `<div class="cal-agenda">`) {
		t.Fatalf("GET /meetings = %d without its calendar:\n%s", rec.Code, body)
	}
	for _, denied := range []string{">standup<", ">review<", ">board<", "sha256:"} {
		if strings.Contains(body, denied) {
			t.Errorf("an ungranted reader is drawn %q", denied)
		}
	}
	if !strings.Contains(body, "No meeting you may read is dated in October 2026. That is not proof none was held.") {
		t.Errorf("the empty month does not say so:\n%s", body)
	}
}

// Every way the calendar moves from /meetings — a neighbour, the other unit,
// the other presentation, today — stays on /meetings, filter and view kept;
// the front's stay on the front.
func TestMeetingsKeepsItsCalendarLinksOnMeetings(t *testing.T) {
	for target, base := range map[string]string{
		"/meetings?month=2026-10&calendar=grid&source=teams": "meetings?",
		"/meetings?week=2026-10-01&source=teams":             "meetings?",
	} {
		body := getAs(t, dashboardPage(nil), "ada@acme.example", target).Body.String()
		_, cal, _ := strings.Cut(body, `<div class="steps">`)
		cal, _, _ = strings.Cut(cal, "</div>")
		links := strings.Count(cal, `href="`)
		if links < 4 || strings.Count(cal, `href="`+base) != links || strings.Count(cal, "source=teams") != links {
			t.Errorf("%s's calendar does not keep all %d links on %s under its filter:\n%s", target, links, base, cal)
		}
	}
	if body := getAs(t, dashboardPage(nil), "ada@acme.example", "/meetings?month=2026-10&calendar=grid").Body.String(); !strings.Contains(body, `href="meetings?calendar=grid&amp;month=2026-11"`) {
		t.Errorf("the grid's next month does not stay on /meetings as a grid:\n%s", body)
	}
}

// The line's words are a search that stays on /meetings, its form sending
// back there with the month it was asked from, its hits meetings alone in
// either mode (S2).
func TestMeetingsSearchesWithinMeetings(t *testing.T) {
	for _, target := range []string{"/meetings?month=2026-10&query=soil", "/meetings?month=2026-10&query=soil&mode=meaning", "/meetings?month=2026-10&query=soil&view=literature"} {
		rec := getAs(t, dashboardPage(nil), "ada@acme.example", target)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, `<form action="meetings" method="get" class="search" role="search">`) || !strings.Contains(body, `<input type="hidden" name="month" value="2026-10">`) {
			t.Errorf("%s = %d, not a search kept on /meetings and its month:\n%s", target, rec.Code, body)
		}
		if strings.Contains(body, "rhizosphere") {
			t.Errorf("%s draws a paper among the meetings", target)
		}
	}
	if rec := getAs(t, dashboardPage(nil), "ada@acme.example", "/meetings?month=October"); rec.Code != http.StatusBadRequest {
		t.Errorf("a malformed month on /meetings = %d", rec.Code)
	}
}

// A meeting's chip fills the one slot layout: its time with the mark of a
// derived date, the sources it was assembled from, its title alone on its
// line, its state, and its attendees.
func TestAMeetingsChipFillsTheSlots(t *testing.T) {
	listed := []Entry{
		{Source: "teams", Title: "2026-10-01 standup", Locator: "sha256:aa", Date: "2026-10-01", Time: "09:30", Sources: []string{"teams"}, Holds: []string{"transcript"}, Participants: []string{"ada", "bo", "cy"}},
		{Source: "teams", Title: "2026-10-02 planning", Locator: "sha256:bb", Date: "2026-10-02", NeedsTranscript: true},
	}
	body := listingOf(t, "/meetings?month=2026-10&calendar=grid", listed...)
	inner := fillsSlots(t, "the standup", `<a `+chipOf(t, body, "sha256%3Aaa")+`</a>`, map[string][]string{
		"when":   {`<span class="num">09:30</span>`},
		"source": {`<span class="event-sources" title="The sources it was assembled from">`, `<svg class="icon icon-teams"`},
		"title":  {`standup`},
		"meta":   {`<span class="num">3</span> attendees`},
	})
	if strings.Contains(inner["title"], "transcript") {
		t.Errorf("the standup's title line carries its holds: %s", inner["title"])
	}
	fillsSlots(t, "the planning", `<a `+chipOf(t, body, "sha256%3Abb")+`</a>`, map[string][]string{
		"when": {`date only`}, "title": {`planning`}, "label": {`Needs transcript`},
	})
}

// A day outside the month is set apart by its ground and its number, never by
// an opacity its meetings read through: they are links to real meetings.
// Its selected states read too: the palette's active offer takes the
// accent's surface and ink, no edge.
func TestTheCalendarAndSelectionsReadWithoutDimming(t *testing.T) {
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	sheet := string(source)
	if regexp.MustCompile(`\.day\.out\{[^}]*opacity`).MatchString(sheet) {
		t.Error("an out-of-month day dims its meetings by opacity")
	}
	for _, want := range []string{
		`.day.out{background:var(--page)}`,
		`.palette li[aria-selected=true]{background:var(--accent-surface);color:var(--accent)}`,
	} {
		if !strings.Contains(sheet, want) {
			t.Errorf("page.html lacks %q", want)
		}
	}
}

// meetingsBack is one dated meeting for each number of days before today.
func meetingsBack(today time.Time, days ...int) []Entry {
	var entries []Entry
	for i, back := range days {
		date := today.AddDate(0, 0, -back).Format(time.DateOnly)
		entries = append(entries, Entry{Source: "teams", Title: date + " sync", Locator: fmt.Sprintf("sha256:%d", i), Date: date})
	}
	return entries
}

// repeat is n copies of day.
func repeat(n, day int) []int {
	days := make([]int, n)
	for i := range days {
		days[i] = day
	}
	return days
}

// The Meetings page opens by the reader's volume: a dense reader on the
// week holding today, any other on a month's agenda, the newest month with
// a meeting not after today, or today's where none is dated.
func TestTheMeetingsPageOpensByTheReadersVolume(t *testing.T) {
	today := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	nov, oct, sep := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	week := func() opening { return opening{Unit: "week", At: today} }
	month := func(at time.Time) opening { return opening{Unit: "month", At: at} }
	undated := []Entry{{Source: "teams", Title: "no date", Locator: "sha256:u"}}
	future := meetingsBack(today, -10)

	for name, tc := range map[string]struct {
		meetings []Entry
		want     opening
	}{
		"no meeting at all is unknown, not zero: today's month": {nil, month(nov)},
		"only undated meetings are no volume":                   {undated, month(nov)},
		"one meeting a month is sparse":                         {meetingsBack(today, 3), month(nov)},
		"just under the threshold is sparse":                    {meetingsBack(today, repeat(denseMeetings-1, 5)...), month(nov)},
		"the threshold is dense":                                {meetingsBack(today, repeat(denseMeetings, 5)...), week()},
		"a dense reader's newest day is not asked":              {meetingsBack(today, repeat(denseMeetings, 20)...), week()},
		"the window's first day counts":                         {meetingsBack(today, repeat(denseMeetings, volumeDays-1)...), week()},
		"a day before the window does not":                      {meetingsBack(today, repeat(denseMeetings, volumeDays)...), month(oct)},
		"old meetings only open on their newest month":          {meetingsBack(today, 60, 90), month(sep)},
		"future meetings alone do not move the month":           {future, month(nov)},
		"a future meeting does not outrank a past one":          {append(meetingsBack(today, 80), future...), month(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC))},
		"undated meetings do not count toward dense":            {append(meetingsBack(today, repeat(denseMeetings-1, 2)...), undated...), month(nov)},
	} {
		if got := openingOf(tc.meetings, today); got != tc.want {
			t.Errorf("%s: opened on %s %s, want %s %s", name, got.Unit, got.At.Format(time.DateOnly), tc.want.Unit, tc.want.At.Format(time.DateOnly))
		}
	}
}

// The opening applies only where nothing is asked: an asked month or week is
// drawn whatever the volume, and a dense reader asking for a presentation,
// which only a month has, is given today's month.
func TestAnAskedUnitOutranksTheReadersVolume(t *testing.T) {
	now := time.Now().UTC()
	listed := func(entries []Entry) *Page { return NewPage(NewAnswers(&listedCorpus{listed: entries}, nil), nil) }
	page := listed(meetingsBack(now, repeat(denseMeetings, 1)...))
	for target, want := range map[string]string{
		"/meetings":                 `aria-label="Previous week"`,
		"/meetings?month=2026-10":   `aria-label="Previous month"`,
		"/meetings?calendar=grid":   `aria-label="Previous month"`,
		"/meetings?week=2026-10-05": `aria-label="Previous week"`,
	} {
		if body := getAs(t, page, "ada@acme.example", target).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%s lacks %q", target, want)
		}
	}
	if body := getAs(t, listed(meetingsBack(now, 3)), "ada@acme.example", "/meetings").Body.String(); !strings.Contains(body, `aria-label="Previous month"`) {
		t.Error("a sparse reader's /meetings does not open on a month")
	}
}

// The unit /meetings draws, as the search form keeps it: an asked month or
// week whatever is open; a deep link to a dated meeting with none asked, its
// own month, however dense the reader; an undated one, or no meeting open,
// the reader's volume, a month where ?calendar asks for a presentation.
func TestMeetingsOpensTheUnitItIsAskedOrItsMeetingsMonth(t *testing.T) {
	now := time.Now().UTC()
	listed := meetingsBack(now, repeat(denseMeetings, 1)...)
	july := Entry{Source: "teams", Title: "readout", Locator: "sha256:jul", Date: "2026-07-02"}
	undated := Entry{Source: "teams", Title: "no date", Locator: "sha256:und"}
	listed = append(listed, july, undated)
	page := NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), nil)
	keep := func(name, value string) string {
		return `<input type="hidden" name="` + name + `" value="` + value + `">`
	}
	thisWeek, thisMonth := keep("week", now.Format(time.DateOnly)), keep("month", now.Format("2006-01"))
	for name, tc := range map[string]struct {
		target    string
		open      *Entry
		want, not string
	}{
		"a month asked":                 {"/meetings?month=2026-10&open=sha256:jul", &july, keep("month", "2026-10"), `name="week"`},
		"a week asked":                  {"/meetings?week=2026-10-07&open=sha256:jul", &july, keep("week", "2026-10-07"), `name="month"`},
		"a deep link to a dated one":    {"/meetings?open=sha256:jul", &july, keep("month", "2026-07"), `name="week"`},
		"a deep link to an undated one": {"/meetings?open=sha256:und", &undated, thisWeek, `name="month"`},
		"no meeting open":               {"/meetings", nil, thisWeek, `name="month"`},
		"no meeting open, a grid asked": {"/meetings?calendar=grid", nil, thisMonth, `name="week"`},
	} {
		var doc *Document
		if tc.open != nil {
			doc = &Document{Source: tc.open.Source, Title: tc.open.Title, Locator: tc.open.Locator, Metadata: &Metadata{Date: tc.open.Date}}
		}
		rec := httptest.NewRecorder()
		page.drawMeetings(rec, httptest.NewRequestWithContext(WithReader(t.Context(), "ada@acme.example"), http.MethodGet, tc.target, nil), listed, doc)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, tc.want) || strings.Contains(body, tc.not) {
			t.Errorf("%s: %s = %d, want %s and no %s:\n%s", name, tc.target, rec.Code, tc.want, tc.not, body)
		}
	}
}

// openedUnit is that choice alone, at a fixed today.
func TestOpenedUnitChoosesTheAskedUnitTheMeetingsMonthOrTheVolumes(t *testing.T) {
	today := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	readable := append(meetingsBack(today, repeat(denseMeetings, 1)...), Entry{Locator: "sha256:jul", Date: "2026-07-02"}, Entry{Locator: "sha256:und"})
	oct, jul, nov := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	week := time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		month, week  time.Time
		open         string
		presentation bool
		wantM, wantW time.Time
	}{
		"a month asked":                 {month: oct, open: "sha256:jul", wantM: oct},
		"a week asked":                  {week: week, open: "sha256:jul", wantW: week},
		"a deep link to a dated one":    {open: "sha256:jul", wantM: jul},
		"a deep link to an undated one": {open: "sha256:und", wantW: today},
		"no meeting open":               {wantW: today},
		"no meeting open, a grid asked": {presentation: true, wantM: nov},
	} {
		var doc *Document
		if tc.open != "" {
			doc = &Document{Locator: tc.open}
		}
		if m, w := openedUnit(tc.month, tc.week, readable, doc, today, tc.presentation); !m.Equal(tc.wantM) || !w.Equal(tc.wantW) {
			t.Errorf("%s: opened month %s week %s, want %s %s", name, m, w, tc.wantM, tc.wantW)
		}
	}
}

// A week is its work days: Saturday is drawn only where a meeting falls on
// the weekend, Sunday only where one falls on Sunday.
func TestAWeekDrawsItsWeekendOnlyWhereAMeetingFallsOnIt(t *testing.T) {
	monday := time.Date(2026, 9, 28, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		dates []string
		want  string
	}{
		{"none on the weekend", []string{"2026-09-30"}, "Mon Tue Wed Thu Fri"},
		{"Saturday", []string{"2026-10-03"}, "Mon Tue Wed Thu Fri Sat"},
		{"Sunday", []string{"2026-10-04"}, "Mon Tue Wed Thu Fri Sat Sun"},
		{"both", []string{"2026-10-03", "2026-10-04"}, "Mon Tue Wed Thu Fri Sat Sun"},
	} {
		var entries []Entry
		for i, date := range c.dates {
			entries = append(entries, Entry{Locator: fmt.Sprint(i), Title: "m", Date: date})
		}
		var got []string
		for _, day := range newWeekCalendar("./", entries, monday, filter{}, agenda).Weeks[0] {
			got = append(got, day.Weekday)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: the week draws %v, want %s", c.name, got, c.want)
		}
	}
	listed := []Entry{{Source: "teams", Title: "standup", Locator: "sha256:aa", Date: "2026-09-30"}}
	body := getAs(t, NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), nil), "", "/meetings?week=2026-09-30").Body.String()
	if grid := gridSection(t, body); strings.Contains(grid, `<span class="dow">Sat</span>`) || !strings.Contains(grid, `<span class="dow">Fri</span>`) {
		t.Errorf("a week with no weekend meeting is not its work days:\n%s", grid)
	}
}

// A calendar chip names its attendees alone, at its start, and never what
// cappy holds of it; its title a step smaller than a row's, as small as its
// time already is (the sheet labels nothing under 12px).
func TestAChipNamesItsAttendeesAloneAtItsStart(t *testing.T) {
	listed := []Entry{{Source: "teams", Title: "2026-10-01 standup", Locator: "sha256:aa", Date: "2026-10-01", Holds: []string{"transcript", "video"}, Participants: []string{"ada@acme.example", "bo@acme.example"}}}
	page := NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), nil)
	chip := chipOf(t, getAs(t, page, "", "/meetings?month=2026-10&calendar=grid").Body.String(), "sha256%3Aaa")
	if !strings.Contains(chip, `<span class="slot-meta"><span class="event-people"><span class="num">2</span> attendees</span></span>`) || strings.Contains(chip, "event-holds") {
		t.Errorf("the chip does not draw its attendees alone:\n%s", chip)
	}
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".event .slot-meta{justify-content:flex-start}", ".event-title{font-size:12px;"} {
		if !strings.Contains(string(source), want) {
			t.Errorf("page.html lacks %q", want)
		}
	}
}

// A listing of one kind draws no kind's mark before each row, the tab
// already says it, but a session's leads with its harness's
// (TestASessionRowLeadsWithItsHarnessMark); a mixed one, the front's, keeps
// its kind's mark. A meeting's row
// counts its attendees short, a session's its turns, and both counts stay
// beside the narrow listing an open item leaves.
func TestAListingOfOneKindDropsItsMarkAndKeepsItsCount(t *testing.T) {
	sessions := indexBody(t, "/sessions", sessionDoc())
	if strings.Contains(sessions, `<span class="row-lead" title="sessions">`) || !strings.Contains(sessions, `<span class="row-lead" title="Claude Code">`) {
		t.Errorf("/sessions marks a row with its kind, not its harness:\n%s", sessions)
	}
	if !strings.Contains(sessions, `<span class="row-meta row-count">4 turns</span>`) {
		t.Errorf("a session's row does not count its turns:\n%s", sessions)
	}
	if front := indexBody(t, "/", sessionDoc()); !strings.Contains(front, `<span class="row-lead" title="sessions">`) {
		t.Errorf("the mixed front lost its rows' marks:\n%s", front)
	}
	listed := []Entry{{Source: "teams", Title: "standup", Locator: "sha256:aa", Date: "2026-10-01", Participants: []string{"ada@acme.example", "bo@acme.example"}}}
	meetings := getAs(t, NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), nil), "", "/meetings?month=2026-10").Body.String()
	if strings.Contains(calendarSection(t, meetings), `class="row-lead"`) {
		t.Errorf("/meetings still marks each row:\n%s", meetings)
	}
	if !strings.Contains(meetings, `<span class="row-meta row-count" title="2 attendees">`) || !strings.Contains(meetings, `</svg><span class="num">2</span></span>`) {
		t.Errorf("a meeting's row does not count its attendees short:\n%s", meetings)
	}
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), ".lanes-open .lane-list .row-meta:not(.row-count){display:none}") {
		t.Error("the narrow listing drops a row's count")
	}
}

// Add missing meeting is a card of its own below the listing's, not on it,
// and the listing is then only as tall as its rows.
func TestAddMissingMeetingIsACardBelowTheListing(t *testing.T) {
	page := NewPage(NewAnswers(dashboard, nil), nil).WithTranscripts(noTranscripts{})
	body := getAs(t, page, "ada@acme.example", "/meetings").Body.String()
	_, after, ok := strings.Cut(body, `<div class="lane-stack"><section class="lane lane-list"`)
	if !ok {
		t.Fatalf("the listing is not stacked:\n%s", body)
	}
	list, rest, _ := strings.Cut(after, "</section>\n<section class=\"card-apart drop\"><h2>Add missing meeting</h2>")
	if rest == "" || strings.Contains(list, "Add missing meeting") {
		t.Errorf("Add missing meeting is not the listing's sibling:\n%s", after)
	}
}

// readout is a meeting as Teams files one: a video, a stamped transcript
// whose speakers are on its attendee list, and an issue Jamie proposed.
func readoutPage(t *testing.T) string {
	t.Helper()
	doc := meeting("Trial readout", "sha256:aa", "teams", "2026-07-02", "Quentin Ferry", "ada@acme.example")
	doc.Markdown = "# Trial readout\n\n**Quentin Ferry** · 00:02:53–00:03:10\nplot 4 first\n\n**ada@acme.example** · 00:03:10–00:03:20\nagreed\n"
	doc.Metadata.Inputs = []string{"sha256:v"}
	custody := heldCaptures{{Key: "intake/teams/v.mp4", Source: "teams", Kind: "video", ContentHash: "sha256:v"}}
	proposals := &heldProposals{issues: []ProposedIssue{{Title: "Send the soil chemistry", Assignee: "Quentin Ferry"}}}
	page := NewPage(NewAnswers(rosteredCorpus{docs: []Document{doc}}, custody), nil).
		WithProposals(proposals, "ENG").WithOverrides(&recordingOverrides{})
	return getAs(t, page, "ada@acme.example", "/show?locator=sha256:aa").Body.String()
}

// A meeting's reader: the video edge to edge under its source's mark, the
// proposed issues as rows ahead of the transcript, every person in the one
// colour their name gives them, and the correction form last.
func TestAMeetingsReaderDrawsItsPeopleInTheirColours(t *testing.T) {
	body := readoutPage(t)
	quentin := `style="color:` + string(web.SpeakerColour("Quentin Ferry")) + `"`
	for _, want := range []string{
		`<span class="player-source" title="Recorded by Teams">`,
		".show-main>.player:has(>video){padding:0;overflow:hidden;position:relative}",
		"#recording{display:block;width:100%;max-width:none;border-radius:var(--lane-radius)}",
		".player.playing>.player-source{display:none}",
		`<p><strong class="speaker" ` + quentin + `>Quentin Ferry</strong> · 00:02:53–00:03:10`,
		`<strong class="speaker" style="color:` + string(web.SpeakerColour("ada@acme.example")) + `"><a href="mailto:ada@acme.example" rel="nofollow">ada@acme.example</a></strong>`,
		".seek{min-height:0;padding:0;border:0;border-radius:0;background:none;color:inherit;font:inherit;text-decoration:underline}",
		`<li class="proposal"><span class="row-title">Send the soil chemistry</span><span class="tag assignee" ` + quentin,
		`>Linear</a></li>`,
		`<a class="person ev-attendee" style="--who:` + string(web.SpeakerColour("Quentin Ferry")) + `"`,
		// A person is drawn in the ink, their colour their dot's, and only
		// weaker evidence than the attendee list marks it, red at its centre.
		".person{display:inline-flex;align-items:center;gap:6px;max-width:100%;padding:2px 0;color:var(--ink);",
		".ev-speaker::before,.ev-heard::before,.ev-filer::before{background:radial-gradient(circle,var(--failed-ink) 0 35%,var(--who) 40%)}",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the meeting lacks %s", want)
		}
	}
	for _, banned := range []string{"Recording · ", "Each is a task Jamie extracted", "Open in Linear"} {
		if strings.Contains(body, banned) {
			t.Errorf("the meeting still draws %q", banned)
		}
	}
	section := body[strings.Index(body, `id="proposed-issues"`):]
	section = section[:strings.Index(section, "</section>")]
	if strings.Contains(section, "claim-inferred") {
		t.Errorf("the proposals repeat that a proposal is inferred:\n%s", section)
	}
	if proposed, transcript := strings.Index(body, `id="proposed-issues"`), strings.Index(body, `class="transcript prose"`); proposed < 0 || transcript < proposed {
		t.Error("the proposed issues are not drawn ahead of the transcript")
	}
	if form, link := strings.Index(body, `id="override-form"`), strings.Index(body, `id="provenance"`); form < 0 || link < 0 || form < link {
		t.Error("the correction form is not the aside's last card")
	}
	// The script seeks from a turn's whole span, hides the source's mark once
	// the video plays, and draws the transcript a minimap in its speakers' colours.
	script := pageScript
	for _, want := range []string{
		`/^ · ([\d:.]+)(?:–[\d:.]+)?/`, "seek.textContent = match[0].slice(3)",
		`player.parentElement.classList.add("playing")`,
		`document.querySelector(".conversation") || document.querySelector(".transcript")`,
		"mark.style.background = speaker.style.color",
	} {
		if !strings.Contains(string(script), want) {
			t.Errorf("page.js lacks %s", want)
		}
	}
}

// personColour is the style a person's tag carries, the colour their name gives.
func personColour(name string) string {
	return ` style="--who:` + string(web.SpeakerColour(name)) + `"`
}
