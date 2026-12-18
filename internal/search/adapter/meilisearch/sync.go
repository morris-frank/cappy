package meilisearch

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/provenance"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
)

// heldFields is all Held reads of a passage: what the pass compares, and
// nothing a reader would be shown.
const heldFields = "locator,ordinal,hash,public,readers,shape"

// heldPage is how many passages one read of Held answers.
const heldPage = 1000

// putBatch is how many passages Replace holds before it writes them as one
// task. Meilisearch spends ~0.75 s on a task whatever its size, so a task per
// document filled a 12,000-document corpus at 74 documents a minute
// (2026-11-06); ~10 MB of JSON at 768 dimensions, far below its 100 MB cap.
const putBatch = 500

// Vectors is searchapp's Vectors over the corpus index, kept in step by
// searchapp's Sync: the pass must run it
// Within(PassageLimit), so Replace's ordinals are Passages' own.
//
// A Vectors serves one pass. Held remembers each document's passage ids, so
// Grant can rewrite their access by partial update, which needs the ids, and
// Replace can delete the ordinals a shrunk document no longer has.
type Vectors struct {
	client  *Client
	held    map[string][]int // locator → the ordinals Held read
	pending []Passage        // put by Replace, not yet written
	granted []grant          // rewritten by Grant, not yet written
	shrunk  []string         // delete filters of stale ordinals, run after pending
}

// NewVectors keeps the index client writes in step with the corpus.
func NewVectors(client *Client) *Vectors {
	return &Vectors{client: client, held: map[string][]int{}}
}

// heldPassage is one passage as Held reads it.
type heldPassage struct {
	Locator string   `json:"locator"`
	Ordinal int      `json:"ordinal"`
	Hash    string   `json:"hash"`
	Public  bool     `json:"public"`
	Readers []string `json:"readers"`
	Shape   int      `json:"shape"`
}

// Held reads every passage's hash and access, page by page, and answers each
// document's. A document whose passages disagree on either, or miss an
// ordinal, was torn by a write that stopped part way, so is answered with no
// hash and rewritten whole. One with a passage of another PassageShape is
// answered Reshape, its derived fields rewritten by Grant.
func (v *Vectors) Held(ctx context.Context) (map[string]searchapp.Held, error) {
	byLocator := map[string][]heldPassage{}
	for offset := 0; ; offset += heldPage {
		query := url.Values{"fields": {heldFields}, "limit": {strconv.Itoa(heldPage)}, "offset": {strconv.Itoa(offset)}}
		var page struct {
			Results []heldPassage `json:"results"`
			Total   int           `json:"total"`
		}
		if err := v.client.do(ctx, http.MethodGet, "/indexes/"+v.client.index+"/documents?"+query.Encode(), nil, &page); err != nil {
			return nil, err
		}
		for _, p := range page.Results {
			byLocator[p.Locator] = append(byLocator[p.Locator], p)
		}
		if len(page.Results) == 0 || offset+len(page.Results) >= page.Total {
			break
		}
	}
	held := make(map[string]searchapp.Held, len(byLocator))
	v.held = make(map[string][]int, len(byLocator))
	for locator, passages := range byLocator {
		slices.SortFunc(passages, func(a, b heldPassage) int { return a.Ordinal - b.Ordinal })
		first := passages[0]
		h := searchapp.Held{Hash: first.Hash, Access: searchapp.Access{Public: first.Public, Readers: lowered(first.Readers)}}
		for i, p := range passages {
			v.held[locator] = append(v.held[locator], p.Ordinal)
			if p.Shape != PassageShape {
				h.Reshape = true
			}
			if p.Ordinal != i || p.Hash != first.Hash || p.Public != first.Public || !slices.Equal(lowered(p.Readers), h.Access.Readers) {
				h.Hash = ""
			}
		}
		held[locator] = h
	}
	return held, nil
}

// Replace puts doc's passages, each with its vector, hash and provenance,
// replacing any of the same id whole, and then deletes the ordinals Held read
// past the last, so a shrunk document leaves no stale passage. Put first, so
// a reader is never shown fewer passages than either version held. Both wait
// in the batch until putBatch passages are held or Flush.
func (v *Vectors) Replace(ctx context.Context, doc searchapp.Indexable, hash string, chunks []searchapp.Chunk, made provenance.Block) error {
	passages := passagesOf(doc)
	if len(chunks) != len(passages) {
		return fmt.Errorf("meilisearch: %s: %d vectors for %d passages; was the index synced Within(PassageLimit)?", doc.Locator, len(chunks), len(passages))
	}
	for i, chunk := range chunks {
		if chunk.Ordinal != i {
			return fmt.Errorf("meilisearch: %s: vector %d is for passage %d", doc.Locator, i, chunk.Ordinal)
		}
		passages[i].Embedding, passages[i].Hash, passages[i].Made = chunk.Embedding, hash, &made
	}
	v.pending = append(v.pending, passages...)
	if slices.ContainsFunc(v.held[doc.Locator], func(ordinal int) bool { return ordinal >= len(passages) }) {
		v.shrunk = append(v.shrunk, "locator = "+quoted(doc.Locator)+" AND ordinal >= "+strconv.Itoa(len(passages)))
	}
	v.held[doc.Locator] = make([]int, len(passages))
	for i := range passages {
		v.held[doc.Locator][i] = i
	}
	if len(v.pending) >= putBatch {
		return v.Flush(ctx)
	}
	return nil
}

// Flush writes the passages Replace holds as one task and the access Grant
// holds as another, then deletes the stale ordinals it noted, each waited on.
func (v *Vectors) Flush(ctx context.Context) error {
	if len(v.granted) > 0 {
		if err := v.client.write(ctx, http.MethodPut, "/indexes/"+v.client.index+"/documents", v.granted); err != nil {
			return err
		}
		v.granted = nil
	}
	if len(v.pending) > 0 {
		if err := v.client.Put(ctx, v.pending); err != nil {
			return err
		}
		v.pending = nil
	}
	for len(v.shrunk) > 0 {
		if err := v.client.deleteWhere(ctx, v.shrunk[0]); err != nil {
			return err
		}
		v.shrunk = v.shrunk[1:]
	}
	return nil
}

// grant is a partial update: a passage's id, access and the fields derived
// from its text, and no _vectors, so Meilisearch keeps its vector and no
// model is asked again.
type grant struct {
	ID       string   `json:"id"`
	Public   bool     `json:"public"`
	Readers  []string `json:"readers"`
	Body     string   `json:"body"`
	Speakers []string `json:"speakers"`
	Shape    int      `json:"shape"`
}

// Grant rewrites the access and the derived fields of every passage Held
// read of doc, whose markdown is the one they were cut from, by partial update, held like Replace's until grantBatch passages wait or
// Flush: a task per document took ~0.5 s, so widening [search] public
// regranted 43,000 documents over hours (2026-11-07). A locator Held read none of is refused rather than
// guessed at: a partial update of an id the index lacks would create a
// passage with no text.
func (v *Vectors) Grant(ctx context.Context, doc searchapp.Indexable) error {
	ordinals, ok := v.held[doc.Locator]
	if !ok {
		return fmt.Errorf("meilisearch: regrant %s: Held read no passage of it", doc.Locator)
	}
	passages := passagesOf(doc)
	grants := make([]grant, 0, len(ordinals))
	for _, ordinal := range ordinals {
		if ordinal >= len(passages) {
			return fmt.Errorf("meilisearch: regrant %s: passage %d is past the %d its markdown cuts into", doc.Locator, ordinal, len(passages))
		}
		p := passages[ordinal]
		grants = append(grants, grant{ID: p.ID, Public: p.Public, Readers: p.Readers, Body: p.Body, Speakers: p.Speakers, Shape: p.Shape})
	}
	v.granted = append(v.granted, grants...)
	if len(v.granted) >= grantBatch {
		return v.Flush(ctx)
	}
	return nil
}

// grantBatch is how many rewrites one task carries: each an id, its readers
// and at most PassageLimit bytes of body, some 15 MB of JSON against
// Meilisearch's 100 MB cap.
const grantBatch = 10_000

// Remove deletes every passage of locator, by filter.
func (v *Vectors) Remove(ctx context.Context, locator string) error {
	if err := v.client.deleteWhere(ctx, "locator = "+quoted(locator)); err != nil {
		return err
	}
	delete(v.held, locator)
	return nil
}

// deleteWhere deletes the documents filter matches, and waits for the task.
func (c *Client) deleteWhere(ctx context.Context, filter string) error {
	return c.write(ctx, http.MethodPost, "/indexes/"+c.index+"/documents/delete", map[string]string{"filter": filter})
}

// quoted is s as a filter's string literal: double-quoted, a quote or
// backslash inside escaped, since a locator may hold either.
func quoted(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// passagesOf is Passages of doc as searchapp hands it over.
func passagesOf(doc searchapp.Indexable) []Passage {
	return Passages(Document{
		Locator: doc.Locator, Kind: doc.Facets.Kind, Date: doc.Facets.Date, Source: doc.Source, Title: doc.Title,
		Participants: doc.Facets.Participants, Public: doc.Access.Public, Readers: doc.Access.Readers, Markdown: doc.Markdown,
	})
}
