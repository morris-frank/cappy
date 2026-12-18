package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

// scopedCorpus is a public paper beside dashboard's rostered meetings: the
// paper answered to anyone, as [search] public grants it, each meeting only
// to the readers its roster names.
type scopedCorpus struct {
	rosteredCorpus
	public Document
}

func (c scopedCorpus) Search(ctx context.Context, query string, in SearchIn) ([]Hit, error) {
	hits, _ := c.rosteredCorpus.Search(ctx, query, in)
	if strings.Contains(c.public.Markdown, query) {
		hits = append(hits, Hit{Source: c.public.Source, Title: c.public.Title, Locator: c.public.Locator, Line: query, Marks: []Mark{{0, len(query)}}})
	}
	return hits, nil
}

func (c scopedCorpus) Fetch(ctx context.Context, locator string) (Document, bool, error) {
	if locator == c.public.Locator {
		return c.public, true, nil
	}
	return c.rosteredCorpus.Fetch(ctx, locator)
}

func (c scopedCorpus) List(ctx context.Context) ([]Entry, error) {
	entries, _ := c.rosteredCorpus.List(ctx)
	return append(entries, c.public.Entry()), nil
}

var scoped = scopedCorpus{rosteredCorpus: dashboard, public: Document{Source: "literature", Title: "rhizosphere", Locator: "literature/pubmed/7", Markdown: "soil rhizosphere"}}

// failingSearch is a corpus whose list reads and whose search does not.
type failingSearch struct{ scopedCorpus }

func (failingSearch) Search(context.Context, string, SearchIn) ([]Hit, error) {
	return nil, errors.New("open /var/corpus/index: bucket down")
}

// A search has four outcomes and the page draws four states: hits counted as
// the fixture holds them, zero hits said in words, a meaning search not run,
// and a search that failed — whose count is unknown, so no number is drawn.
// None borrows another's words, no failure's error reaches the reader, and
// the other mode is the line's one toggle, sending the query and the filter.
func TestASearchsOutcomesAreDistinctStates(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	page := func(corpus Corpus, semantic Semantic) *Page {
		answers := NewAnswers(corpus, nil)
		if semantic != nil {
			answers.WithSemantic(semantic)
		}
		return NewPage(answers, logger).WithSummaries(summaryOf{shown: true, summary: Summary{Text: "A reading.", Inputs: []Entry{{Title: "standup", Locator: "sha256:aa"}}}})
	}
	states := map[string]string{
		"hits":        `<span class="num">3</span> hits for`,
		"zero":        "No document you may read contains these words.",
		"did not run": "Meaning search did not run",
		"failed":      "The search could not be read",
	}
	for name, c := range map[string]struct {
		page   *Page
		target string
		status int
	}{
		"hits":        {page(scoped, nil), "/?query=soil", http.StatusOK},
		"zero":        {page(scoped, nil), "/?query=nitrogen", http.StatusOK},
		"did not run": {page(scoped, nil), "/?query=soil&mode=meaning", http.StatusOK},
		"failed":      {page(failingSearch{scoped}, fakeSemantic{err: errors.New("bucket down")}), "/?query=soil&mode=meaning", http.StatusInternalServerError},
	} {
		rec := getAs(t, c.page, "ada@acme.example", c.target)
		body := rec.Body.String()
		if rec.Code != c.status {
			t.Errorf("%s: status %d, want %d", name, rec.Code, c.status)
		}
		for other, words := range states {
			if drawnHere := strings.Contains(body, words); drawnHere != (other == name) {
				t.Errorf("%s: drawing %q is %v", name, words, drawnHere)
			}
		}
		if strings.Contains(body, "bucket down") || strings.Contains(body, "/var/corpus") || strings.Contains(body, "A reading.") {
			t.Errorf("%s: a raw error or the summary reached the results:\n%s", name, body)
		}
		if !strings.Contains(body, `<form action="./" method="get" class="search" role="search">`) {
			t.Errorf("%s: the search form is not on the page", name)
		}
	}
	failedExact := getAs(t, page(failingSearch{scoped}, nil), "ada@acme.example", "/?query=soil")
	if body := failedExact.Body.String(); !strings.Contains(body, states["failed"]) || strings.Contains(body, `class="num">0<`) {
		t.Errorf("a failed exact search is not drawn as failed, or counts zero:\n%s", body)
	}

	exact := getAs(t, page(scoped, nil), "ada@acme.example", "/?query=soil&source=teams").Body.String()
	if !strings.Contains(exact, `<button class="mode-toggle" name="mode" value="meaning" aria-pressed="false"`) || !strings.Contains(exact, `<input type="hidden" name="source" value="teams">`) {
		t.Errorf("an exact search offers no toggle to meaning keeping its filter:\n%s", exact)
	}
	if !strings.Contains(exact, `<span class="excerpt-from">Source words</span>`) || strings.Contains(exact, `inferred</span><span class="when">`) {
		t.Errorf("an exact hit is not drawn as the source's words:\n%s", exact)
	}
	meaning := getAs(t, page(scoped, fakeSemantic{passages: []Passage{{Source: "teams", Title: "standup", Locator: "sha256:aa", Passage: "Plot 4 was dry.", Distance: 0.125}}}), "ada@acme.example", "/?query=dry&mode=meaning").Body.String()
	for _, want := range []string{
		`<span class="claim claim-inferred"><span class="claim-glyph" aria-hidden="true"></span>inferred</span></a>`,
		`<button class="mode-toggle" name="mode" value="exact" aria-pressed="true"`,
	} {
		if !strings.Contains(meaning, want) {
			t.Errorf("a meaning search lacks %q:\n%s", want, meaning)
		}
	}
}

// Nobody verified reads the public scope alone: no private record, no
// summary however its store answers, no source, participant or count only a
// private record carries — and a search counts the public hits alone.
func TestThePublicScopeOmitsEverythingPrivate(t *testing.T) {
	page := NewPage(NewAnswers(scoped, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))).
		WithSummaries(summaryOf{shown: true, summary: Summary{Text: "A private reading.", Inputs: []Entry{{Title: "standup", Locator: "sha256:aa"}}}})
	for _, target := range []string{"/", "/?query=soil", "/?query=soil&mode=meaning", "/literature", "/?month=2026-10"} {
		body := getAs(t, page, "", target).Body.String()
		for _, private := range []string{"A private reading.", ">standup<", ">review<", "sha256:", "sha256%3a", "@acme.example", ">teams<", ">onedrive<", "Your summary", `id="meetings"`} {
			if strings.Contains(body, private) {
				t.Errorf("public %s draws %q", target, private)
			}
		}
	}
	if body := getAs(t, page, "", "/?query=soil").Body.String(); !strings.Contains(body, `<span class="num">1</span> hits for`) || !strings.Contains(body, ">rhizosphere<") {
		t.Errorf("a public search does not count its one public hit:\n%s", body)
	}
}

// A meeting the reader may not read and one that does not exist answer the
// same 404, byte for byte, so the answer says nothing about which it is.
func TestAnUnreadableShowIsTheAbsentOnesAnswer(t *testing.T) {
	page := dashboardPage(nil)
	denied := getAs(t, page, "ada@acme.example", "/show?locator=sha256:cc")
	absent := getAs(t, page, "ada@acme.example", "/show?locator=sha256:zz")
	if denied.Code != http.StatusNotFound || denied.Code != absent.Code || denied.Body.String() != absent.Body.String() ||
		denied.Header().Get("Content-Type") != absent.Header().Get("Content-Type") {
		t.Errorf("denied %d %q %q, absent %d %q %q", denied.Code, denied.Header().Get("Content-Type"), denied.Body.String(),
			absent.Code, absent.Header().Get("Content-Type"), absent.Body.String())
	}
}
