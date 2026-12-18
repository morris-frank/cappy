package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// openedView is what open leaves on a view, as the page draws it: the Record
// aside's rows by key and value, the body's head, the summary, and which of
// a session, a thread or a meeting's controls it holds.
func openedView(t *testing.T, doc Document) string {
	t.Helper()
	view := &pageView{Reader: "ada@acme.example"}
	if err := NewPage(NewAnswers(nil, nil), nil).open(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), view, doc); err != nil {
		t.Fatalf("open(%s): %v", doc.Locator, err)
	}
	var b strings.Builder
	for _, p := range view.Properties {
		b.WriteString(p.Key)
		if p.Value != "" || p.Href != "" {
			b.WriteString("=" + p.Value + "|" + p.Href)
		}
		if p.Field != nil {
			b.WriteString(":" + p.Field.Value)
		}
		b.WriteString(" ")
	}
	rendered, _, _ := strings.Cut(strings.TrimSpace(string(view.Rendered)), "\n")
	b.WriteString("\nrendered " + rendered)
	b.WriteString("\nsummary " + strings.TrimSpace(string(view.SummaryHTML)))
	b.WriteString("\nopen " + view.Open)
	if view.Session != nil {
		b.WriteString(" session")
	}
	if len(view.Thread) > 0 {
		b.WriteString(" thread")
	}
	if view.Document == nil || view.Document.Locator != doc.Locator {
		b.WriteString(" no-document")
	}
	if view.Math {
		b.WriteString(" math")
	}
	return b.String()
}

// Opening each kind of document fills the view its own way: a session's
// rows and turns with no body, a library item's facets with its locator
// last, a Slack thread's turns in place of its body, and a meeting's
// properties with its summary cut from its words.
func TestOpenFillsTheViewByKind(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  Document
		want string
	}{
		{"session", sessionDoc(), "source agent model=Claude Opus 5.5| repository=mario @ feat/nitrate-panel| owner=ada@acme.example|/sessions?participant=ada%40acme.example session=3f6c2a1e| date duration=1 h 12 min| turns=4| prompts=1| size=782 B| " +
			"\nrendered \nsummary \nopen claude-code/3f6c2a1e session"},
		{
			"literature",
			Document{
				Source: "literature", Locator: "literature/10.1/x", Citation: &Citation{Server: "bioRxiv", Published: "2026-01-02"},
				Markdown: "---\ntitle: \"x\"\nsourceKind: \"literature\"\ncapturedAt: 2026-01-03\ntopic: soil\n---\n# Nitrate\n\nAbout $x^2$.\n",
			},
			"source date:2026-01-02 server=bioRxiv|/literature?server=bioRxiv topic:soil locator=literature/10.1/x| " +
				"\nrendered <p>About <span class=\"math\">x^2</span>.</p>\nsummary \nopen literature/10.1/x math",
		},
		{"slack", slackThreadNote(), "source occurredAt:2026-11-20T08:50:12Z participants:U0ALAN42 channel=Unnamed channel|/slack?channel=C0B9Z0PB5SM threadHeld:2 locator=slack/channels/C0B9Z0PB5SM/messages/1763628612.000100| " +
			"\nrendered \nsummary \nopen slack/channels/C0B9Z0PB5SM/messages/1763628612.000100 thread"},
		{
			"feed",
			Document{Source: "feed", Locator: "feed/example.org/a", Markdown: "---\nvia: \"feed\"\nsourceUrl: https://example.org/a\noccurredAt: 2026-11-20T08:00:00Z\ndate: 2026-11-20\n---\nA post.\n"},
			"source occurredAt:2026-11-20T08:00:00Z sourceUrl:https://example.org/a locator=feed/example.org/a| " +
				"\nrendered <p>A post.</p>\nsummary \nopen feed/example.org/a",
		},
		{
			"meeting",
			Document{
				Source: "meetings", Locator: "meetings/2026-11-20-standup", Metadata: &Metadata{Date: "2026-11-20", NeedsTranscript: true},
				Markdown: "## Summary\nWe agreed.\n\n**Ada** · 00:01\n\nHello.\n",
			},
			"source state date participants " +
				"\nrendered <p><strong class=\"speaker\" style=\"color:oklch(0.450 0.13 97.06)\">Ada</strong> · 00:01</p>\nsummary <p>We agreed.</p>\nopen meetings/2026-11-20-standup",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := openedView(t, tc.doc); got != tc.want {
				t.Errorf("open drew\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}
