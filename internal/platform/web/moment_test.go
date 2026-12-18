package web_test

import (
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// A date leaves out the year it shares with today, and a clock follows the
// day where one is known.
func TestPrettyDateLeavesOutThisYear(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		at    time.Time
		clock bool
		want  string
	}{
		{time.Date(2026, 11, 15, 14, 3, 0, 0, time.UTC), false, "Nov 15"},
		{time.Date(2025, 11, 15, 14, 3, 0, 0, time.UTC), false, "Nov 15, 2025"},
		{time.Date(2026, 11, 15, 14, 3, 0, 0, time.UTC), true, "Nov 15, 14:03"},
		{time.Date(2025, 1, 2, 9, 5, 0, 0, time.UTC), true, "Jan 2, 2025, 09:05"},
	} {
		if got := web.PrettyDate(c.at, c.clock, now); got != c.want {
			t.Errorf("PrettyDate(%v, %v) = %q, want %q", c.at, c.clock, got, c.want)
		}
	}
}

// The date partial draws every kind of value one way: a <time> whose title
// is the whole value and whose words are never an ISO string; a value that
// is no date is drawn as written. The id chip draws a path's last segment
// whole, a long one's last twenty, any other id's last eight characters, and
// copies it whole.
func TestTheDateAndIdPartialsDrawOneWay(t *testing.T) {
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}b{{end}}{{define "tagline"}}{{end}}` +
		`{{define "main"}}{{template "date" (moment .At)}}|{{template "date" (moment "2025-03-04T05:06:07Z")}}|{{template "date" (moment "2025-03-04")}}|` +
		`{{template "date" (moment "2025-03-04" "14:03")}}|{{template "date" (moment "2025-03-04" "~14:03")}}|{{template "date" (moment "spring 2025")}}|{{template "date" (moment .Zero)}}|{{idTail "sha256:0123456789abcdef"}}|{{idTail "short"}}|{{idTail "slack/channels/C0B9Z0PB5SM/messages/1763628612.000100"}}|{{idTail "zotero/items/ABCD1234/"}}|{{idTail "feed/0123456789abcdef0123456789abcdef"}}{{end}}`)}}
	var out strings.Builder
	data := map[string]time.Time{"At": time.Date(2024, 10, 28, 15, 2, 0, 0, time.FixedZone("CET", 3600)), "Zero": {}}
	if err := web.Must(page, "page.html").Execute(&out, data); err != nil {
		t.Fatal(err)
	}
	_, body, _ := strings.Cut(out.String(), "<main")
	for _, want := range []string{
		`<time class="num" datetime="2024-10-28T14:02:00Z" title="2024-10-28 14:02 UTC">Oct 28, 2024, 14:02</time>|`,
		`<time class="num" datetime="2025-03-04T05:06:07Z" title="2025-03-04 05:06 UTC">Mar 4, 2025, 05:06</time>|`,
		`<time class="num" datetime="2025-03-04" title="2025-03-04">Mar 4, 2025</time>|`,
		`<time class="num" datetime="2025-03-04T14:03" title="2025-03-04 14:03">Mar 4, 2025, 14:03</time>|`,
		`<time class="num" datetime="2025-03-04T14:03" title="2025-03-04 ~14:03">Mar 4, 2025, ~14:03</time>|`,
		`|spring 2025||89abcdef|short|1763628612.000100|ABCD1234|…cdef0123456789abcdef`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the partials lack %q:\n%s", want, body)
		}
	}
}
