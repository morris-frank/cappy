package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/steptrace"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// The corpus listing in Postgres (pgprojection's document table): one row per
// corpus item of every source, built here from the same shapes the corpus
// index held (indexedMeeting, indexedConversation, heldCapture), so a row
// draws exactly what the index drew. The item is that shape with its words
// replaced by their lead (corpusapp.Lead), as the index held it; the words
// are the row's body.

// listingProvenance is a row's provenance: how its item was derived, from
// which captures, under which claim. A meeting's claim is its document's
// provenance block's; a capture's item is measured, its bytes as held.
type listingProvenance struct {
	Claim   string   `json:"claim"`
	Via     string   `json:"via"`
	Inputs  []string `json:"inputs,omitempty"`
	Sources []string `json:"sources,omitempty"`
}

// listingRows is corpus as the listing's rows, every class.
func listingRows(corpus *indexedCorpus) ([]pgprojection.Document, error) {
	var rows []pgprojection.Document
	for _, m := range corpus.Meetings {
		row, err := meetingListingRow(m)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	for class, list := range map[string][]indexedConversation{pgprojection.ClassConversation: corpus.Conversations, pgprojection.ClassLibrary: corpus.Library} {
		for _, c := range list {
			row, err := conversationListingRow(c, class)
			if err != nil {
				return nil, err
			}
			rows = append(rows, row)
		}
	}
	for _, c := range corpus.Captures {
		row, err := captureListingRow(c)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// listingClasses is every class listingRows writes, a replay's scope.
var listingClasses = []string{pgprojection.ClassMeeting, pgprojection.ClassConversation, pgprojection.ClassLibrary, pgprojection.ClassCapture}

func meetingListingRow(m indexedMeeting) (pgprojection.Document, error) {
	body := m.Markdown
	m.Markdown, m.Body = corpusapp.Lead(body), ""
	item, err := json.Marshal(m)
	if err != nil {
		return pgprojection.Document{}, err
	}
	doc := corpusDocument(m.Document)
	doc.Metadata = m.Metadata
	prov := listingProvenance{Claim: "derived", Via: "meeting assembly"}
	var keys, inputs []string
	for _, p := range m.Participants {
		keys = append(keys, meetingapp.HandleKey(p.Handle))
	}
	if m.Metadata != nil {
		prov.Claim, prov.Inputs, prov.Sources = string(m.Metadata.Claim), m.Metadata.Inputs, m.Metadata.Sources
		inputs = m.Metadata.Inputs
	}
	provenance, err := json.Marshal(prov)
	return pgprojection.Document{
		Locator: m.Locator, Class: pgprojection.ClassMeeting, Kind: pgprojection.ClassMeeting,
		Date: doc.Entry().Date, Title: m.Title, HandleKeys: compactKeys(keys), Inputs: inputs,
		Item: item, Body: body, Provenance: provenance,
	}, err
}

func conversationListingRow(c indexedConversation, class string) (pgprojection.Document, error) {
	body := c.Markdown
	c.Markdown, c.Body = corpusapp.Lead(body), ""
	item, err := json.Marshal(c)
	if err != nil {
		return pgprojection.Document{}, err
	}
	var keys, inputs []string
	for _, p := range c.Participants {
		keys = append(keys, meetingapp.HandleKey(p.Handle))
	}
	if c.ContentHash != "" {
		inputs = []string{c.ContentHash}
	}
	provenance, err := json.Marshal(listingProvenance{Claim: "measured", Via: "capture projection", Inputs: inputs})
	return pgprojection.Document{
		Locator: c.Locator, Class: class, Kind: string(c.Kind),
		Date: conversationDocumentOf(c).Entry().Date, Title: c.Title, HandleKeys: compactKeys(keys), Inputs: inputs,
		Item: item, Body: body, Provenance: provenance, Thread: c.thread, Capture: c.capture,
	}, err
}

func captureListingRow(c heldCapture) (pgprojection.Document, error) {
	item, err := json.Marshal(c)
	if err != nil {
		return pgprojection.Document{}, err
	}
	var keys []string
	for _, p := range c.Participants {
		keys = append(keys, meetingapp.HandleKey(p.Handle))
	}
	provenance, err := json.Marshal(listingProvenance{Claim: "measured", Via: "custody", Inputs: []string{c.ContentHash}})
	return pgprojection.Document{
		Locator: c.Key, Class: pgprojection.ClassCapture, Kind: c.Source,
		HandleKeys: compactKeys(keys), Inputs: []string{c.ContentHash}, Item: item, Provenance: provenance,
	}, err
}

// conversationDocumentOf is c as indexedDocuments draws it.
func conversationDocumentOf(c indexedConversation) corpusapp.Document {
	doc := corpusDocument(c.Document)
	doc.Citation, doc.Session = c.Citation, c.Session
	doc.From = sentBy(c.Kind, c.Participants)
	return doc
}

// listedOf is a listing row as the reader's rule and the listing read it:
// the document drawn, with its lead for words, and what decides access.
func listedOf(row pgprojection.Document) (projectedDocument, error) {
	switch row.Class {
	case pgprojection.ClassMeeting:
		var m indexedMeeting
		if err := json.Unmarshal(row.Item, &m); err != nil {
			return projectedDocument{}, fmt.Errorf("listing row %s: %w", row.Locator, err)
		}
		doc := corpusDocument(m.Document)
		doc.Metadata = m.Metadata
		return projectedDocument{Document: doc, meeting: true, participants: m.Participants}, nil
	case pgprojection.ClassConversation, pgprojection.ClassLibrary:
		var c indexedConversation
		if err := json.Unmarshal(row.Item, &c); err != nil {
			return projectedDocument{}, fmt.Errorf("listing row %s: %w", row.Locator, err)
		}
		capture := intakedomain.Intake{
			Source:      intakedomain.Source{Kind: c.Kind},
			Association: intakedomain.Association{Participants: c.Participants},
		}
		return projectedDocument{Document: conversationDocumentOf(c), capture: capture}, nil
	}
	return projectedDocument{}, fmt.Errorf("listing row %s is a %s, not a listed document", row.Locator, row.Class)
}

func compactKeys(keys []string) []string {
	keys = slices.DeleteFunc(keys, func(k string) bool { return k == "" })
	slices.Sort(keys)
	return slices.Compact(keys)
}

// listingMismatch is one locator the listing and the reference disagree on.
type listingMismatch struct {
	Locator string `json:"locator"`
	Reason  string `json:"reason"`
}

// compareListing is every listed document on which store and want (the
// documents of a fresh gather) differ: held by one alone, or drawn as
// another entry. An entry is what the listing draws of it.
func compareListing(ctx context.Context, store *pgprojection.Store, want *indexedCorpus) (int, []listingMismatch, error) {
	expected := map[string]string{}
	rows, err := listingRows(&indexedCorpus{Meetings: want.Meetings, Conversations: want.Conversations, Library: want.Library})
	if err != nil {
		return 0, nil, err
	}
	for _, row := range rows {
		entry, err := listedEntry(row)
		if err != nil {
			return 0, nil, err
		}
		expected[row.Locator] = entry
	}
	held := map[string]string{}
	query := pgprojection.ListingQuery{Classes: listedClasses, All: true, Limit: 5000}
	for {
		page, err := store.List(ctx, query)
		if err != nil {
			return 0, nil, err
		}
		for _, row := range page.Documents {
			entry, err := listedEntry(row)
			if err != nil {
				return 0, nil, err
			}
			held[row.Locator] = entry
		}
		if query.Cursor = page.Next; query.Cursor == "" {
			break
		}
	}
	var mismatches []listingMismatch
	for locator, entry := range expected {
		switch got, ok := held[locator]; {
		case !ok:
			mismatches = append(mismatches, listingMismatch{locator, "listed by the reference alone"})
		case got != entry:
			mismatches = append(mismatches, listingMismatch{locator, "drawn as another entry"})
		}
	}
	for locator := range held {
		if _, ok := expected[locator]; !ok {
			mismatches = append(mismatches, listingMismatch{locator, "listed by the projection alone"})
		}
	}
	slices.SortFunc(mismatches, func(a, b listingMismatch) int { return strings.Compare(a.Locator, b.Locator) })
	return len(held), mismatches, nil
}

// listedClasses are the classes the listing draws.
var listedClasses = []string{pgprojection.ClassMeeting, pgprojection.ClassConversation, pgprojection.ClassLibrary}

// listedEntry is the entry a row draws, as JSON, with its date: what two
// listings must agree on.
func listedEntry(row pgprojection.Document) (string, error) {
	listed, err := listedOf(row)
	if err != nil {
		return "", err
	}
	entry := listed.Entry()
	encoded, err := json.Marshal(struct {
		corpusapp.Entry
		RowDate, Class, Kind string
	}{entry, row.Date, row.Class, row.Kind})
	return string(encoded), err
}

// meetingListing is the listing change for the meetings an Apply re-stated
// (pgprojection.MeetingListing): each now current read from custody by its
// hash and drawn as the index drew it, the rest removed. It reads those
// documents and the page's filings, never every stored document.
func meetingListing(data objectstore.Store) pgprojection.MeetingListing {
	return func(ctx context.Context, current, gone []string) (change pgprojection.DocumentChange, err error) {
		change = pgprojection.DocumentChange{Remove: gone}
		var citing []string
		defer func() {
			if err != nil {
				return
			}
			arrived := drainArrivals(ctx, data, citing)
			change.Put = append(change.Put, arrived.Put...)
			change.Remove = append(change.Remove, arrived.Remove...)
		}()
		if len(current) == 0 {
			return change, nil
		}
		filed, err := filings(ctx, data)
		if err != nil {
			return change, err
		}
		reader := docstore.New(data)
		for _, hash := range current {
			bytes, err := reader.Read(ctx, hash)
			if err != nil {
				return change, err
			}
			stored, err := contract.Decode(hash, bytes)
			if err != nil {
				return change, err
			}
			for _, part := range stored.Meeting.Parts {
				citing = append(citing, part.ContentHash)
			}
			row, err := meetingListingRow(indexedMeetingOf(meetingdomain.Index([]meetingdomain.StoredMeeting{stored}, nil)[0], filed))
			if err != nil {
				return change, err
			}
			change.Put = append(change.Put, row)
		}
		return change, nil
	}
}

// indexedMeetingOf is row as the index held it.
func indexedMeetingOf(row meetingdomain.IndexRow, filed map[string]meetingapp.Filing) indexedMeeting {
	return indexedMeeting{Document: meetingDocument(row, filed), Participants: row.Meeting.Participants, Metadata: meetingMetadata(row, filed)}
}

// servedListing is the listing serve answers from under
// CAPPY_CORPUS_PROJECTION=sql, nil under any other mode or where no
// projection is configured (a workstation's serve, which projects live).
// An unreachable database is ErrDependencyUnavailable, never a fallback.
func servedListing(ctx context.Context) (*pgprojection.Store, error) {
	if projectionMode() != "sql" {
		return nil, nil
	}
	store, err := listingIn(ctx, false)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", corpusapp.ErrDependencyUnavailable, err)
	}
	return store, nil
}

// listingCorpus is serve's copy of the listing as an indexedCorpus, read
// whole page by page (Store.List's cursor) once, then caught up by the rows
// each later write touched (Store.Changes) once a write moved
// listing_state's version, which each request asks: one indexed row.
// Bodies stay in the database, fetched per document shown (withBody).
//
// Rejected: answering the page from a SELECT … LIMIT per request. The page
// draws its total, every Filter facet's counts and the people samePeople
// joins across documents over everything the reader may read, so a page of
// rows alone cannot draw it; dropping those is the page's owner's call.
type listingCorpus struct {
	mu      sync.Mutex
	version int64
	rows    map[string]listingItem
	corpus  *indexedCorpus
}

// listingItem is one row as the copy holds it: decoded once, ordered as
// Store.List orders.
type listingItem struct {
	locator, class, date string
	item                 any
}

// load is the listing under store's current version.
func (l *listingCorpus) load(ctx context.Context, store *pgprojection.Store) (*indexedCorpus, string, error) {
	unavailable := func(err error) error { return fmt.Errorf("%w: %w", corpusapp.ErrDependencyUnavailable, err) }
	version, err := store.Version(ctx)
	if err != nil {
		return nil, "", unavailable(err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	digest := fmt.Sprintf("listing:%d", version)
	if l.corpus != nil && l.version == version {
		steptrace.Count(ctx, "listing.hit")
		return l.corpus, digest, nil
	}
	steptrace.Count(ctx, "listing.miss")
	defer steptrace.Step(ctx, "listingLoad")()
	rows, version, err := l.caughtUp(ctx, store)
	if err != nil {
		return nil, "", unavailable(err)
	}
	corpus, err := listingOf(ctx, store, rows)
	if err != nil {
		return nil, "", unavailable(err)
	}
	l.rows, l.corpus, l.version = rows, corpus, version
	return corpus, fmt.Sprintf("listing:%d", version), nil
}

// caughtUp is the copy's rows as of the store's version now: the held rows
// with the changes since applied, removals first, or every row read afresh
// where none are held or the changes say so. The held map is never written.
func (l *listingCorpus) caughtUp(ctx context.Context, store *pgprojection.Store) (map[string]listingItem, int64, error) {
	if l.rows != nil {
		changes, err := store.Changes(ctx, l.version)
		if err != nil {
			return nil, 0, err
		}
		if !changes.Whole {
			steptrace.Count(ctx, "listing.changed")
			rows := maps.Clone(l.rows)
			for _, locator := range changes.Removed {
				delete(rows, locator)
			}
			for _, row := range changes.Put {
				item, err := decodeListingRow(row)
				if err != nil {
					return nil, 0, err
				}
				rows[row.Locator] = item
			}
			return rows, changes.Version, nil
		}
	}
	return readListing(ctx, store)
}

// readListing is every row of the listing, and the version its first page
// was read at: a write landing between pages is answered again by the next
// Changes, which applies it over whatever the later pages saw of it.
func readListing(ctx context.Context, store *pgprojection.Store) (map[string]listingItem, int64, error) {
	rows := map[string]listingItem{}
	query := pgprojection.ListingQuery{Classes: listingClasses, All: true, Limit: 5000}
	version := int64(-1)
	for {
		page, err := store.List(ctx, query)
		if err != nil {
			return nil, 0, err
		}
		if version < 0 {
			version = page.Version
		}
		for _, row := range page.Documents {
			item, err := decodeListingRow(row)
			if err != nil {
				return nil, 0, err
			}
			rows[row.Locator] = item
		}
		if query.Cursor = page.Next; query.Cursor == "" {
			return rows, version, nil
		}
	}
}

// decodeListingRow is row's item as the corpus index held it.
func decodeListingRow(row pgprojection.Document) (listingItem, error) {
	var item any
	var err error
	switch row.Class {
	case pgprojection.ClassMeeting:
		var m indexedMeeting
		err, item = json.Unmarshal(row.Item, &m), m
	case pgprojection.ClassConversation, pgprojection.ClassLibrary:
		var c indexedConversation
		err, item = json.Unmarshal(row.Item, &c), c
	case pgprojection.ClassCapture:
		var c heldCapture
		err, item = json.Unmarshal(row.Item, &c), c
	}
	if err != nil {
		return listingItem{}, fmt.Errorf("listing row %s: %w", row.Locator, err)
	}
	return listingItem{locator: row.Locator, class: row.Class, date: row.Date, item: item}, nil
}

// listingOf is rows as the corpus index held them, in Store.List's order
// (date newest first, undated last, then locator), with every stored meeting
// document: a narrow read of meeting_document, made again per version since
// a write may displace a document no listing row names.
func listingOf(ctx context.Context, store *pgprojection.Store, rows map[string]listingItem) (*indexedCorpus, error) {
	ordered := slices.SortedFunc(maps.Values(rows), func(a, b listingItem) int {
		return cmp.Or(strings.Compare(b.date, a.date), strings.Compare(a.locator, b.locator))
	})
	corpus := &indexedCorpus{listing: store}
	for _, row := range ordered {
		switch item := row.item.(type) {
		case indexedMeeting:
			corpus.Meetings = append(corpus.Meetings, item)
		case indexedConversation:
			if row.class == pgprojection.ClassConversation {
				corpus.Conversations = append(corpus.Conversations, item)
			} else {
				corpus.Library = append(corpus.Library, item)
			}
		case heldCapture:
			corpus.Captures = append(corpus.Captures, item)
		}
	}
	held, err := store.HeldDocuments(ctx)
	if err != nil {
		return nil, err
	}
	for _, document := range held {
		participants := make([]meetingdomain.Participant, 0, len(document.Participants))
		for _, handle := range document.Participants {
			participants = append(participants, meetingdomain.Participant{Handle: handle})
		}
		corpus.Documents = append(corpus.Documents, heldDocument{HeldDocument: corpusapp.HeldDocument{Hash: document.Hash, Parts: document.Parts}, Participants: participants})
	}
	return corpus, nil
}

// listingBodies is each of locators' words as the listing holds them.
func listingBodies(ctx context.Context, store *pgprojection.Store, locators []string) (map[string]string, error) {
	rows, err := store.Get(ctx, locators)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", corpusapp.ErrDependencyUnavailable, err)
	}
	bodies := make(map[string]string, len(rows))
	for _, row := range rows {
		bodies[row.Locator] = row.Body
	}
	return bodies, nil
}

// touchedMeetings is the current and excluded meetings that are one of
// hashes or hold a capture among captures, selected alone from the projection
// under CAPPY_CORPUS_PROJECTION=sql, each with its parts and participants'
// handles only. served false is no such projection: the caller reads custody.
func touchedMeetings(ctx context.Context, hashes, captures []string) (rows []meetingdomain.IndexRow, served bool, err error) {
	store, err := servedListing(ctx)
	if store == nil || err != nil {
		return nil, err != nil, err
	}
	held, err := store.HeldBy(ctx, hashes, captures)
	if err != nil {
		return nil, true, fmt.Errorf("%w: %w", corpusapp.ErrDependencyUnavailable, err)
	}
	for _, document := range held {
		row := meetingdomain.IndexRow{MeetingHash: document.Hash}
		for _, part := range document.Parts {
			row.Meeting.Parts = append(row.Meeting.Parts, meetingdomain.Part{ContentHash: part})
		}
		for _, handle := range document.Participants {
			row.Meeting.Participants = append(row.Meeting.Participants, meetingdomain.Participant{Handle: handle})
		}
		rows = append(rows, row)
	}
	return rows, true, nil
}
