package app

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

// A listing carries what a meeting's record says cappy holds of it and the
// sources it was assembled from, so a calendar draws both without fetching
// a document.
func TestAnEntryCarriesWhatItsMeetingHolds(t *testing.T) {
	doc := Document{Source: "teams", Title: "2026-10-01 standup", Locator: "sha256:aa", Metadata: &Metadata{
		Date: "2026-10-01", Sources: []string{"teams", "onedrive"}, Holds: []string{"transcript", "video"},
	}}
	entry := doc.Entry()
	if !slices.Equal(entry.Holds, []string{"transcript", "video"}) || !slices.Equal(entry.Sources, []string{"teams", "onedrive"}) {
		t.Errorf("entry holds %v from %v, want [transcript video] from [teams onedrive]", entry.Holds, entry.Sources)
	}
}

// A chip says where it came from in its corner, each source by its icon,
// never with a claim's mark, keeps its attendees, and never says what is
// held: that is its page's to say.
func TestAChipDrawsItsSourcesAndNotWhatIsHeld(t *testing.T) {
	listed := []Entry{
		{Source: "teams", Title: "2026-10-01 standup", Locator: "sha256:aa", Date: "2026-10-01", Origin: "jamie", Sources: []string{"teams", "onedrive"}, Holds: []string{"transcript", "video"}, Participants: []string{"ada", "bo"}},
	}
	page := NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	body := getAs(t, page, "", "/meetings?month=2026-10&calendar=grid").Body.String()
	standup := chipOf(t, body, "sha256%3Aaa")
	for _, want := range []string{
		`<span class="event-sources" title="The sources it was assembled from">`,
		`<span class="source-label" title="teams" aria-label="teams"><svg class="icon icon-teams"`,
	} {
		if !strings.Contains(standup, want) {
			t.Errorf("the standup's chip lacks %q:\n%s", want, standup)
		}
	}
	for _, unwanted := range []string{"event-holds", `class="claim`} {
		if strings.Contains(standup, unwanted) {
			t.Errorf("the standup's chip draws %q:\n%s", unwanted, standup)
		}
	}
	if !strings.Contains(standup, `<span class="num">2</span> attendees`) {
		t.Errorf("the standup's chip lost its attendees:\n%s", standup)
	}
}

// chipOf is the first calendar grid's chip opening locator in body.
func chipOf(t *testing.T, body, locator string) string {
	t.Helper()
	body = body[max(strings.Index(body, `class="cal-grid"`), 0):]
	start := strings.Index(body, `open=`+locator+`"`)
	if start < 0 {
		t.Fatalf("no chip links %s", locator)
	}
	start = strings.LastIndex(body[:start], `href="`)
	end := strings.Index(body[start:], "</a>")
	return body[start : start+end]
}
