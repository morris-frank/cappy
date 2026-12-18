package main

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/search/adapter/meilisearch"
	"github.com/morris-frank/cappy/internal/search/adapter/vertex"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// searchHits is the most documents one text search answers from the index,
// Meilisearch's own default ceiling on a search.
const searchHits = 1000

// meiliReads is serve's read of the Meilisearch corpus index, held where the
// switch names it (meili.go): client nil where its URL or key is missing,
// embedder nil where $CAPPY_SEARCH_PROJECT is, since the passages' vectors are
// Vertex's and only Vertex embeds a query beside them.
type meiliReads struct {
	client   *meilisearch.Client
	embedder meiliEmbedder
	ready    meiliReady
}

// meiliEmbedder embeds a query with the model that embedded the passages,
// and names it.
type meiliEmbedder interface {
	searchapp.QueryEmbedder
	Provenance() provenance.Block
}

// corpusIndexReads is serve's reads of the index, or nil switched off, when
// Search and Semantic answer from the snapshot as before.
func corpusIndexReads() *meiliReads {
	on, client := meiliSwitch()
	if !on {
		return nil
	}
	reads := &meiliReads{client: client}
	if project := semanticEnv(); project != "" {
		reads.embedder = vertex.New(project, googleTokens())
	}
	return reads
}

// The index and serve's own rule (mayReadMeeting, mayReadConversation) each
// decide what a reader may read: the index by the filter every read sends
// (meilisearch.Readable) over the access each passage was written with, and
// serve by the documents p.documents gives the reader, which every hit is
// looked up in and drawn from. A document the two disagree on is shown to
// nobody, and meili_reads_test.go holds them in agreement.

// meiliSearch is Search from the index, in in's attributes: its hits, most
// relevant first, each drawn from serve's copy of the document, and dropped
// where serve does not give it the reader or holds the passage otherwise
// than it was indexed. A hit's line is from the part searched: the
// passage's body for content, its speakers and participants or the title
// for metadata.
func (p teamCorpus) meiliSearch(ctx context.Context, query string, in corpusapp.SearchIn) ([]corpusapp.Hit, error) {
	granted, reader, err := p.meiliGranted(ctx)
	if err != nil {
		return nil, err
	}
	found, err := p.meili.client.Search(ctx, reader, query, meiliIn[in], searchHits)
	if err != nil {
		return nil, meiliNotConsulted(ctx, err)
	}
	if err := p.hitBodies(ctx, granted, found); err != nil {
		return nil, err
	}
	var hits []corpusapp.Hit
	for _, hit := range found {
		doc, passage, ok := recut(granted, hit)
		switch {
		case !ok:
		case in == corpusapp.SearchContent:
			// Body is the passage the index derived it from, recut above.
			body := doc
			body.Markdown = hit.Body
			hits = append(hits, textHit(body, hit.Body, hit.Matches, query))
		case in == corpusapp.SearchMeta:
			who := doc
			who.Markdown = strings.Join(hit.Speakers, ", ") + "\n" + strings.Join(hit.Participants, ", ")
			hits = append(hits, textHit(who, "", nil, query))
		default:
			hits = append(hits, textHit(doc, passage, hit.Matches, query))
		}
	}
	return hits, nil
}

// meiliIn is each part a search reads as the index's attributes.
var meiliIn = map[corpusapp.SearchIn]meilisearch.In{
	corpusapp.SearchAll:     meilisearch.InAll,
	corpusapp.SearchContent: meilisearch.InContent,
	corpusapp.SearchMeta:    meilisearch.InMeta,
}

// meiliSemantic is Semantic from the index: a hybrid read of the query's
// words and its embedding, within within beside the reader's filter, of the
// meiliHits passages ranked first, each recut from serve's copy, its
// distance one less the index's ranking score — best first as a cosine
// distance orders, not on its scale — and its claim the embedding
// model's inference over the document as serve holds it, since the vector
// ranks every hit and nearness alone answers one holding no word asked.
// They are answered in the index's own order, its keyword and vector
// rankings merged by HybridRatio; the distance comes from a score it reports
// unweighed, so it need not follow that order, and the page does not draw it.
func (p teamCorpus) meiliSemantic(ctx context.Context, query string, within corpusapp.Narrowing) ([]corpusapp.Passage, error) {
	if p.meili.client == nil {
		return nil, p.meiliUnconfigured(ctx)
	}
	if p.meili.embedder == nil {
		slog.WarnContext(ctx, "corpus index: semantic search not consulted", "reason", "$"+envSearchProject+" is not set, so no query is embedded")
		return nil, corpusapp.NotConsulted{Reason: "this service has no embedder configured"}
	}
	granted, reader, err := p.meiliGranted(ctx)
	if err != nil {
		return nil, err
	}
	vector, err := p.meili.embedder.EmbedQuery(ctx, query)
	if err != nil {
		return nil, meiliNotConsulted(ctx, err)
	}
	found, err := p.meili.client.Hybrid(ctx, reader, query, vector, meiliWithin(within), meiliHits)
	if err != nil {
		return nil, meiliNotConsulted(ctx, err)
	}
	if err := p.hitBodies(ctx, granted, found); err != nil {
		return nil, err
	}
	passages := make([]corpusapp.Passage, 0, len(found))
	for _, hit := range found {
		doc, passage, ok := recut(granted, hit)
		if !ok {
			continue
		}
		made := p.meili.embedder.Provenance()
		made.Claim, made.Inputs = provenance.Inferred, []string{contenthash.String(doc.Markdown)}
		passages = append(passages, corpusapp.Passage{
			Source: doc.Source, Title: doc.Title, Locator: doc.Locator,
			Passage: passage, Distance: 1 - hit.Score, Provenance: made,
		})
	}
	return passages, nil
}

// meiliWithin is within as the index's narrowing: a NarrowSet's field is
// the index attribute of the same name, each holding what serve's Document
// does (meilisearch.Passages), and the bounds are days either way.
func meiliWithin(within corpusapp.Narrowing) meilisearch.Within {
	out := meilisearch.Within{After: within.After, Before: within.Before}
	for _, set := range within.Sets {
		out.Sets = append(out.Sets, meilisearch.Set{Attribute: set.Field, Values: set.Values, Negated: set.Negated})
	}
	return out
}

// meiliGranted is the documents serve's rule gives the context's reader, by
// locator, and the reader the index is asked as: empty for nobody, which
// reads public passages alone, and a shared reader by its kinds, which no
// readers array names. Every read passes here, so none reaches an
// index not yet idle (meili_ready.go).
func (p teamCorpus) meiliGranted(ctx context.Context) (map[string]corpusapp.Document, string, error) {
	if p.meili.client == nil {
		return nil, "", p.meiliUnconfigured(ctx)
	}
	if err := p.meili.ready.check(ctx, p.meili.client); err != nil {
		return nil, "", err
	}
	docs, err := p.documents(ctx)
	if err != nil {
		return nil, "", err
	}
	granted := make(map[string]corpusapp.Document, len(docs))
	for _, doc := range docs {
		granted[doc.Locator] = doc
	}
	reader, known := corpusapp.ReaderFrom(ctx)
	switch {
	case known && p.sharedReader(reader):
		kinds := make([]string, len(sharedReaderKinds))
		for i, kind := range sharedReaderKinds {
			kinds[i] = string(kind)
		}
		reader = meilisearch.Shared(kinds...)
	case known && p.readsAll(reader):
		reader = meilisearch.Everyone
	}
	return granted, reader, nil
}

func (p teamCorpus) meiliUnconfigured(ctx context.Context) error {
	// The variables' names are an operator's, so they reach the log alone
	// and never a reader.
	slog.WarnContext(ctx, "corpus index: meilisearch not consulted", "reason", "$"+envMeiliURL+" and $"+envMeiliKey+" are not both set")
	return corpusapp.NotConsulted{Reason: "this service has no corpus index configured"}
}

// meiliNotConsulted is a read's error as the reader is told it: refused,
// unwritten or not answering is the index not consulted, never no results.
func meiliNotConsulted(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}
	switch {
	case errors.Is(err, searchapp.ErrNotGranted):
		slog.ErrorContext(ctx, "corpus index: meilisearch not consulted", "reason", err)
		return corpusapp.NotConsulted{Reason: "this service holds no grant on the corpus index"}
	case errors.Is(err, searchapp.ErrNoIndex):
		return corpusapp.NotConsulted{Reason: "no pass has written the corpus index"}
	case errors.Is(err, meilisearch.ErrUnreachable):
		slog.ErrorContext(ctx, "corpus index: meilisearch not consulted", "reason", err)
		return corpusapp.NotConsulted{Reason: "the corpus index did not answer"}
	}
	return err
}

// hitBodies reads into granted the words of each document a hit names, as
// recut cuts them; the index holds only their leads.
func (p teamCorpus) hitBodies(ctx context.Context, granted map[string]corpusapp.Document, found []meilisearch.Hit) error {
	var docs []corpusapp.Document
	for _, hit := range found {
		if doc, ok := granted[hit.Locator]; ok && !slices.ContainsFunc(docs, func(d corpusapp.Document) bool { return d.Locator == doc.Locator }) {
			docs = append(docs, doc)
		}
	}
	docs, err := p.withBodies(ctx, docs)
	for _, doc := range docs {
		granted[doc.Locator] = doc
	}
	return err
}

// recut is hit's document as serve gives it and its passage recut from
// serve's markdown, or false where serve gives the reader no such document
// or its passage at hit's ordinal is not the text the index holds.
func recut(granted map[string]corpusapp.Document, hit meilisearch.Hit) (corpusapp.Document, string, bool) {
	doc, ok := granted[hit.Locator]
	if !ok {
		return corpusapp.Document{}, "", false
	}
	chunks := searchdomain.ChunksWithin(doc.Markdown, meilisearch.PassageLimit)
	if hit.Ordinal < 0 || hit.Ordinal >= len(chunks) || chunks[hit.Ordinal] != hit.Text {
		return corpusapp.Document{}, "", false
	}
	return doc, chunks[hit.Ordinal], true
}

// textHit is doc's hit for query: the line searchdomain's rule finds, every
// word in order, where it finds one; else the passage's line holding the
// index's first match, its matches in it marked; else the title, unmarked.
func textHit(doc corpusapp.Document, passage string, matches []meilisearch.Span, query string) corpusapp.Hit {
	hit := corpusapp.Hit{Source: doc.Source, Title: doc.Title, Locator: doc.Locator, Line: doc.Title}
	if found := searchdomain.Search(searchable([]corpusapp.Document{doc}), query); len(found) == 1 {
		hit.Line = found[0].Line
		for _, span := range found[0].Marks {
			hit.Marks = append(hit.Marks, corpusapp.Mark(span))
		}
		return hit
	}
	valid := func(m meilisearch.Span) bool {
		return m.Start >= 0 && m.Length > 0 && m.Start+m.Length <= len(passage)
	}
	for _, first := range matches {
		if !valid(first) {
			continue
		}
		start := strings.LastIndexByte(passage[:first.Start], '\n') + 1
		end := len(passage)
		if i := strings.IndexByte(passage[first.Start:], '\n'); i >= 0 {
			end = first.Start + i
		}
		hit.Line = passage[start:end]
		for _, m := range matches {
			if valid(m) && m.Start >= start && m.Start+m.Length <= end {
				hit.Marks = append(hit.Marks, corpusapp.Mark{Start: m.Start - start, End: m.Start + m.Length - start})
			}
		}
		slices.SortFunc(hit.Marks, func(a, b corpusapp.Mark) int { return a.Start - b.Start })
		return hit
	}
	return hit
}
