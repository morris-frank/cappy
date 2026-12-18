package main

import (
	"context"
	"strings"
	"sync"

	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// pageCache holds what serve's pages read on every request and that changes
// only with the index (corpusIndex.load answers a new *indexedCorpus when it
// reloads), so a warm page pays no bucket read for them: each reader's
// hides, the documents a summary of theirs may cite, the entries rows are drawn from,
// the icon index and the feed topics. Keyed on the index answered now,
// everything held lapses at a reload; a hide recorded here drops its
// reader's at once (Hide). Without an index (the live projection) nothing
// is held.
type pageCache struct {
	mu      sync.Mutex
	at      *indexedCorpus
	entries map[string]corpusapp.Entry
	hides   map[string]map[string]bool
	// shares is the team's shared sessions (serve_share.go), nil until read.
	shares map[string]bool
	// readable is each reader's locators a summary may cite (summaries.go).
	readable map[string][]searchdomain.Document
	icons    *corpusapp.IconIndex
	topics   map[string]corpusapp.TopicSorting
}

func newPageCache() *pageCache { return &pageCache{} }

// held runs fn under the lock over the cache as of index, emptied first
// where index is another than the one it holds; false, fn unrun, where
// there is no cache or no index.
func (c *pageCache) held(index *indexedCorpus, fn func()) bool {
	if c == nil || index == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at != index {
		c.at, c.icons, c.topics, c.shares = index, nil, nil, nil
		c.entries, c.hides, c.readable = map[string]corpusapp.Entry{}, map[string]map[string]bool{}, map[string][]searchdomain.Document{}
	}
	fn()
	return true
}

// cachedIndex is the index p answers from now, nil where it has none or
// no cache.
func (p teamCorpus) cachedIndex(ctx context.Context) *indexedCorpus {
	if p.cache == nil {
		return nil
	}
	index, err := p.indexed(ctx)
	if err != nil {
		return nil
	}
	return index
}

// entry is doc's Entry, parsed once per index.
func (p teamCorpus) entry(index *indexedCorpus, doc corpusapp.Document) corpusapp.Entry {
	var entry corpusapp.Entry
	var found bool
	if !p.cache.held(index, func() { entry, found = p.cache.entries[doc.Locator] }) {
		return doc.Entry()
	}
	if !found {
		entry = doc.Entry()
		p.cache.held(index, func() { p.cache.entries[doc.Locator] = entry })
	}
	return entry
}

// readerKey is a reader as the hide store normalises one.
func readerKey(reader string) string { return strings.ToLower(strings.TrimSpace(reader)) }
