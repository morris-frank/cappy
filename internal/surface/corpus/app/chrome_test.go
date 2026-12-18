package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/url"
	"strings"
	"testing"
)

type noHides struct{}

func (noHides) Hide(context.Context, string) (bool, error) { return true, nil }

// The reader's chrome names a document once: no kind label over its title, one
// download button atop the aside, Hide on a meeting alone and unexplained, the
// source drawn as the rail draws it, and a capture's instants read as times
// with its bookkeeping keys left to the markdown.
func TestReaderChromeDrawsTheDocumentOnce(t *testing.T) {
	message := Document{Source: "hubspot", Title: "Space station", Locator: "conversations/threads/1/messages/2", Markdown: "---\n" +
		"title: \"Space station\"\ndate: 2026-11-23\noccurredAt: 2026-11-23T01:32:40Z\ndateSource: \"source-provided\"\ndatePrecision: \"datetime\"\n" +
		"capturedAt: 2026-11-23T04:25:42Z\nsourceKind: \"hubspot\"\nseriesKey: \"23287688432\"\n---\n# Space station\n\nwords\n"}
	standup := meeting("standup", "sha256:aa", "teams", "2026-10-01", "ada@acme.example")
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{message, sessionDoc(), standup}}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))).WithHides(noHides{})
	show := func(doc Document) string {
		return getAs(t, page, "ada@acme.example", "/show?locator="+url.QueryEscape(doc.Locator)).Body.String()
	}
	for _, doc := range []Document{message, sessionDoc(), standup} {
		body := show(doc)
		if strings.Contains(body, `<div class="doc-head card"><span class="eyebrow">`) || strings.Contains(body, `<div class="doc-head"><span class="eyebrow">`) {
			t.Errorf("%s draws a kind label over its title", doc.Locator)
		}
		actions := between(body, `<aside class="lane lane-aside show-side" aria-label="Evidence">`+"\n"+`<section class="actions chrome" aria-label="Actions">`, "</section>")
		if !strings.HasPrefix(actions, `<button class="action pick-open" type="button" value=`) || !strings.Contains(actions, `<a class="action copy-md" href="/download?locator=`) || !strings.Contains(actions, "</svg>Copy as Markdown</a>") || !strings.Contains(actions, "</svg>Download markdown</a>") || strings.Contains(body, "the canonical form this page renders") {
			t.Errorf("%s's aside does not open with its actions:\n%s", doc.Locator, body)
		}
		if article := between(body, `<article class="lane lane-content">`, "<aside"); strings.Contains(article, "Copy as Markdown") {
			t.Errorf("%s's words still carry Copy as Markdown:\n%s", doc.Locator, article)
		}
		if hides := strings.Contains(actions, `action="/hide"`); hides != (doc.Metadata != nil) || strings.Count(body, `action="/hide"`) > 1 {
			t.Errorf("%s offers Hide in its actions = %v", doc.Locator, hides)
		}
		if strings.Contains(body, "You stop seeing it") {
			t.Errorf("%s explains Hide", doc.Locator)
		}
	}
	body := show(message)
	for _, want := range []string{`<svg class="icon icon-hubspot" viewBox="0 0 24 24" aria-hidden="true"><path fill="#FF7A59"`, `<dt>Date</dt><dd><time class="num" datetime="2026-11-23T01:32:40Z" title="2026-11-23 01:32 UTC">`} {
		if !strings.Contains(body, want) {
			t.Errorf("the message lacks %q:\n%s", want, body)
		}
	}
	if n := strings.Count(body, "<dt>Date</dt>"); n != 1 {
		t.Errorf("the message draws %d Date rows, want 1 (date is occurredAt's day)", n)
	}
	for _, gone := range []string{"source-provided", ">datetime<", "04:25", "23287688432"} {
		if strings.Contains(withoutCopied(body), gone) {
			t.Errorf("the message's aside draws %q", gone)
		}
	}
	if body := show(sessionDoc()); !strings.Contains(body, `<span class="source"><svg class="icon icon-sessions"`) {
		t.Errorf("a session's source is not drawn with the rail's sessions glyph:\n%s", body)
	}
}
