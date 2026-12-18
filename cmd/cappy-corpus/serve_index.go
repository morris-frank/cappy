package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/literature"
	"github.com/morris-frank/cappy/internal/intake/adapter/zotero"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/steptrace"
	"github.com/morris-frank/cappy/internal/platform/theme"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// indexedCorpus is every document and every held capture before any reader's
// rule, each with the roster that rule reads: nothing in it is decided.
// Library is the document kinds libraryRows projects, read by the
// conversations' rule; Documents is the held meeting documents.
type indexedCorpus struct {
	Conversations []indexedConversation `json:"conversations"`
	Meetings      []indexedMeeting      `json:"meetings"`
	Library       []indexedConversation `json:"library"`
	Captures      []heldCapture         `json:"captures"`
	Documents     []heldDocument        `json:"documents"`

	// listing, where set, is the database this corpus was read from
	// (listingCorpus), which holds every document's words.
	listing *pgprojection.Store
}

type indexedConversation struct {
	searchdomain.Document
	Body string `json:"body,omitempty"`
	libraryCard
	Kind         intakedomain.SourceKind    `json:"kind"`
	Participants []intakedomain.Participant `json:"participants,omitempty"`
	// Session is an agent session's facts, counted off the whole note the
	// index keeps only the lead of.
	Session *corpusapp.SessionFacts `json:"session,omitempty"`
	// ContentHash is the capture's, what the listing selects the rows a
	// purge or an arrival touches by.
	ContentHash string `json:"contentHash,omitempty"`
	// thread and capture are the listing row's columns of those names,
	// never its item.
	thread, capture string
}

type indexedMeeting struct {
	searchdomain.Document
	Body         string                      `json:"body,omitempty"`
	Participants []meetingdomain.Participant `json:"participants,omitempty"`
	Metadata     *corpusapp.Metadata         `json:"metadata,omitempty"`
}

// passCorpus projects the data store whole through one pass's reads, for
// writeListingChanges to bring the listing to, and leaves the reads for the
// next pass to carry: `corpus rebuild`'s alone, a command's, since the
// daily pass lists only what arrived (listing_arrivals.go, S3.5).
func passCorpus(ctx context.Context, stderr io.Writer) (*indexedCorpus, error) {
	data, err := dataStore()
	if err != nil {
		return nil, err
	}
	corpus, err := gatherPass(ctx, data, stderr)
	if err != nil {
		return nil, err
	}
	cli.Writef(stderr, "gathered %d conversations, %d meetings, %d documents and %d captures\n", len(corpus.Conversations), len(corpus.Meetings), len(corpus.Library), len(corpus.Captures))
	return corpus, nil
}

// gatherPass gathers data's corpus through one pass's reads and leaves the
// reads for the next pass to carry.
func gatherPass(ctx context.Context, data objectstore.Store, stderr io.Writer) (*indexedCorpus, error) {
	reads, err := readsFor(ctx, data, stderr)
	if err != nil {
		return nil, err
	}
	corpus, err := gatherCorpusIndex(ctx, reads, stderr)
	if err != nil {
		return nil, err
	}
	return corpus, reads.store(ctx)
}

// gatherCorpusIndex projects data whole into the corpus the index holds: the
// conversations, the meetings, the library with its cards, and held custody.
// Every reader here reads through data, so a passReads hands custody each
// sidecar and document the projectors read rather than reading it again.
func gatherCorpusIndex(ctx context.Context, data objectstore.Store, stderr io.Writer) (*indexedCorpus, error) {
	var corpus indexedCorpus
	conversations, names, err := conversationRowsIn(ctx, data, stderr)
	if err != nil {
		return nil, err
	}
	for _, row := range conversations {
		corpus.Conversations = append(corpus.Conversations, indexConversation(row, names))
	}
	meetings, _, err := meetingRowsIn(ctx, data, stderr, false)
	if err != nil {
		return nil, err
	}
	filed, err := filings(ctx, data)
	if err != nil {
		return nil, err
	}
	for _, row := range meetings {
		corpus.Meetings = append(corpus.Meetings, indexedMeeting{Document: meetingDocument(row, filed), Participants: row.Meeting.Participants, Metadata: meetingMetadata(row, filed)})
	}
	library, err := libraryRows(ctx, data, meetings, stderr)
	if err != nil {
		return nil, err
	}
	for i, card := range libraryCards(ctx, data, library, stderr) {
		indexed := indexConversation(library[i], intakedomain.SlackNames{})
		indexed.libraryCard = card
		corpus.Library = append(corpus.Library, indexed)
	}
	if corpus.Captures, corpus.Documents, err = heldCustody(ctx, data, true); err != nil {
		return nil, err
	}
	return &corpus, nil
}

// storeGzipped gzips value as JSON at key, creating it where none is held and
// replacing the generation read where one is.
func storeGzipped(ctx context.Context, data objectstore.Store, key string, value any) error {
	var packed bytes.Buffer
	zipped := gzip.NewWriter(&packed)
	if err := json.NewEncoder(zipped).Encode(value); err != nil {
		return err
	}
	if err := zipped.Close(); err != nil {
		return err
	}
	held, err := data.Get(ctx, key)
	switch {
	case errors.Is(err, objectstore.ErrNotFound):
		err = data.Create(ctx, key, &packed)
	case err == nil:
		err = data.Replace(ctx, key, packed.Bytes(), held.Generation)
	}
	return err
}

// inlineImage is a Markdown image whose target is its own bytes, as OCR
// writes a page's figures.
var inlineImage = regexp.MustCompile(`!\[[^\]]*\]\(data:[^)]*\)`)

// indexConversation holds a document's words and not its inline images: the
// index is held whole in memory, and on 2026-11-02 104 Zotero extractions'
// images took it from 14 MB to 192 MB. Its seal no longer matches the
// stripped body; custody's copy, which the vault reopens, keeps both.
func indexConversation(row intakedomain.CaptureRow, names intakedomain.SlackNames) indexedConversation {
	doc := conversationDocument(row, names)
	doc.Markdown = inlineImage.ReplaceAllString(doc.Markdown, "")
	indexed := indexedConversation{
		Document:     doc,
		Kind:         row.Intake.Source.Kind,
		Participants: row.Intake.Association.Participants,
		ContentHash:  row.Intake.Artifact.ContentHash,
		thread:       row.ThreadID,
		capture:      row.Key,
	}
	if indexed.Kind == intakedomain.SourceKindSessions {
		indexed.Session = corpusapp.SessionFactsOf(doc.Markdown)
	}
	return indexed
}

// libraryRows is the document kinds the corpus serves — link, zotero, feed,
// literature and local file — less what meetings cite. A legacy capture is
// single-operator, granted to nobody here, so it is left out rather than
// carried for the rule to refuse.
func libraryRows(ctx context.Context, data objectstore.Store, meetings []meetingdomain.IndexRow, stderr io.Writer) ([]intakedomain.CaptureRow, error) {
	projection, err := projectDocuments(ctx, data, artifactstore.New(data, blocklistPepper()), meetings)
	if err != nil {
		return nil, err
	}
	writeUnreadableCaptures(theme.NewWriter(stderr), cliLines(ctx, stderr), projection.Unreadable)
	return slices.DeleteFunc(projection.Rows, func(row intakedomain.CaptureRow) bool {
		return slices.Contains(singleOperatorKinds, row.Intake.Source.Kind)
	}), nil
}

// libraryCard is what the corpus's library cards draw of a document beyond
// its words: a Zotero item's reference, from the CSL-JSON and dateAdded its
// sidecar holds, its held file, whether the converter's markdown of it is held,
// and its latest metadata (zotero.Revisions); or a paper's, from the PubMed
// or bioRxiv record it holds.
type libraryCard struct {
	Citation *corpusapp.Citation `json:"citation,omitempty"`
}

// libraryCards is each row's libraryCard, in rows' order. A record that will
// not read is said on stderr and drawn on neither card, never failing the
// corpus over a card.
func libraryCards(ctx context.Context, data objectstore.Store, rows []intakedomain.CaptureRow, stderr io.Writer) []libraryCard {
	captures, revisions := artifactstore.New(data, blocklistPepper()), zotero.NewRevisions(data)
	cards := make([]libraryCard, len(rows))
	var said sync.Mutex
	inParallel(len(rows), func(i int) {
		card, err := readLibraryCard(ctx, captures, revisions, rows[i])
		if err != nil {
			said.Lock()
			cli.Writef(stderr, "%s is on no library card: %v\n", rows[i].Intake.Source.Locator, err)
			said.Unlock()
		}
		cards[i] = card
	})
	return cards
}

// readLibraryCard is row's card: a Zotero item's citation, a PubMed or
// bioRxiv paper's, or none for any other capture.
func readLibraryCard(ctx context.Context, captures artifactstore.Store, revisions zotero.Revisions, row intakedomain.CaptureRow) (libraryCard, error) {
	var citation *corpusapp.Citation
	var err error
	switch row.Intake.Source.Kind {
	case intakedomain.SourceKindZotero:
		citation, err = zoteroCitation(ctx, revisions, row)
	case intakedomain.SourceKindLiterature:
		citation, err = literatureCitation(ctx, captures, row)
	}
	if err != nil {
		return libraryCard{}, err
	}
	return libraryCard{Citation: citation}, nil
}

// zoteroCitation is a Zotero item's reference, from the CSL-JSON and
// dateAdded its sidecar holds, with what the item holds beyond it: the file
// its capture is, by the key custody serves it under; whether its projection
// is the converter's markdown and not a line saying there is none; and its latest
// metadata, its annotations kept under the attachment meta names. An item
// with no CSL-JSON has none; one held before its metadata carries none of it.
func zoteroCitation(ctx context.Context, revisions zotero.Revisions, row intakedomain.CaptureRow) (*corpusapp.Citation, error) {
	association := row.Intake.Association
	if len(association.Citation) == 0 {
		return nil, nil
	}
	ref, err := zotero.Cite(association.Citation)
	if err != nil {
		return nil, err
	}
	meta, err := revisions.Latest(ctx, row.Intake)
	if err != nil {
		return nil, err
	}
	citation := &corpusapp.Citation{Title: ref.Title, Publication: ref.Publication, Authors: ref.Authors, Abstract: ref.Abstract, Added: association.AddedAt}
	if row.Intake.Artifact.Kind == zotero.KindAttachment {
		citation.File, citation.FileType = row.Key, row.Intake.Artifact.MediaType
	}
	if row.Projection != "" {
		text := strings.TrimSpace(extractapp.Text(row.Projection))
		citation.Extracted = text != "" && !zotero.MetadataOnly(text)
	}
	if meta != nil {
		described := ref.Describe(meta)
		citation.Tags, citation.Collections, citation.Notes = described.Tags, described.Collections, described.Notes
		citation.ItemType = described.ItemType
		citation.Attachments = annotatedAttachments(meta.Attachments)
	}
	return citation, nil
}

// annotatedAttachments is each attachment that holds an annotation, by title,
// with its annotations; nil when none does.
func annotatedAttachments(attachments []intakedomain.ZoteroAttachment) []corpusapp.Attachment {
	var held []corpusapp.Attachment
	for _, attachment := range attachments {
		if len(attachment.Annotations) == 0 {
			continue
		}
		card := corpusapp.Attachment{Title: attachment.Title}
		for _, a := range attachment.Annotations {
			card.Annotations = append(card.Annotations, corpusapp.Annotation{Type: a.Type, Text: a.Text, Comment: a.Comment, Color: a.Color, Page: a.PageLabel})
		}
		held = append(held, card)
	}
	return held
}

// literatureCitation is a paper's reference, from the PubMed or bioRxiv
// record its capture is; any other literature capture has none.
func literatureCitation(ctx context.Context, captures artifactstore.Store, row intakedomain.CaptureRow) (*corpusapp.Citation, error) {
	kind := row.Intake.Artifact.Kind
	if kind != literature.KindPubMed && kind != literature.KindBioRxiv {
		return nil, nil
	}
	raw, err := captures.Read(ctx, row.Key)
	if err != nil {
		return nil, err
	}
	ref, err := literature.Cite(kind, raw)
	if err != nil {
		return nil, err
	}
	return &corpusapp.Citation{Publication: ref.Journal, Authors: ref.Authors, Server: ref.Server, Published: ref.Published}, nil
}

// corpusIndexRefresh bounds one background read off the request path.
const corpusIndexRefresh = 2 * time.Minute

// corpusIndex is what serve lists from: the Postgres listing under
// CAPPY_CORPUS_PROJECTION=sql (servedListing), and on a workstation in any
// other mode nothing, the live projection answering. A hosted serve in any
// other mode is unavailable, never a bucket scan per request: the
// corpus.json.gz snapshot that once answered it is retired (S2.2).
type corpusIndex struct {
	data objectstore.Store

	mu     sync.Mutex
	digest string

	listings vaultListings // Version's, held beside the listing it versions

	// sql is the listing's copy (listingCorpus); projection is serve's root
	// context, which carries the projection to warm's read.
	sql        listingCorpus
	projection context.Context

	// fixed, where set, is answered in the listing's place: a synthetic
	// corpus, as a test holds one.
	fixed *indexedCorpus
}

func (c *corpusIndex) load(ctx context.Context) (*indexedCorpus, error) {
	if c.fixed != nil {
		return c.fixed, nil
	}
	store, err := servedListing(ctx)
	if err != nil {
		return nil, err
	}
	if store == nil {
		if os.Getenv(envBucket) != "" {
			return nil, fmt.Errorf("%w: a hosted serve lists from the corpus listing alone, under %s=sql", corpusapp.ErrDependencyUnavailable, envCorpusProjection)
		}
		return nil, nil
	}
	corpus, digest, err := c.sql.load(ctx, store)
	if err == nil {
		c.mu.Lock()
		c.digest = digest
		c.mu.Unlock()
	}
	return corpus, err
}

// warm reads the listing and the override records off the request path as
// serve starts, unawaited: a meeting page's first read of the records is
// ~2 s, the listing's first read of ~26,000 rows ~2.6 s (2026-11-25).
func (c *corpusIndex) warm() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), corpusIndexRefresh)
		defer cancel()
		if _, err := c.listings.overrideRecords(ctx, c.data); err != nil {
			slog.WarnContext(ctx, "corpus index: the override records at start were not read; the first meeting page reads them", "err", err)
		}
	}()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), corpusIndexRefresh)
		defer cancel()
		if c.projection != nil {
			ctx = projectionFrom(ctx, c.projection)
		}
		if _, err := c.load(ctx); err != nil {
			slog.WarnContext(ctx, "corpus index: the listing at start was not read; the first request reads it", "err", err)
		}
	}()
}

// version is the listing's version load answers now, "" for none.
func (c *corpusIndex) version(ctx context.Context) (string, error) {
	if _, err := c.load(ctx); err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.digest, nil
}

// indexed is the index this corpus answers from, or nil for the live
// projection.
func (p teamCorpus) indexed(ctx context.Context) (*indexedCorpus, error) {
	if p.index == nil {
		return nil, nil
	}
	return p.index.load(ctx)
}

// withBody is doc with its words, read from the listing; doc as it is on
// the live projection or a fixed corpus, which hold their words themselves.
func (p teamCorpus) withBody(ctx context.Context, doc corpusapp.Document) (corpusapp.Document, error) {
	docs, err := p.withBodies(ctx, []corpusapp.Document{doc})
	if err != nil || len(docs) == 0 {
		return doc, err
	}
	return docs[0], nil
}

// withBodies is withBody over docs, read in one query.
func (p teamCorpus) withBodies(ctx context.Context, docs []corpusapp.Document) ([]corpusapp.Document, error) {
	corpus, err := p.indexed(ctx)
	if err != nil {
		return nil, err
	}
	if corpus == nil || corpus.listing == nil {
		return docs, nil
	}
	defer steptrace.Step(ctx, "body")()
	locators := make([]string, len(docs))
	for i, doc := range docs {
		locators[i] = doc.Locator
	}
	bodies, err := listingBodies(ctx, corpus.listing, locators)
	if err != nil {
		return nil, err
	}
	out := slices.Clone(docs)
	for i := range out {
		if words, ok := bodies[out[i].Locator]; ok {
			out[i].Markdown = words
		}
	}
	return out, nil
}

// indexedDocuments is documents over the index, in the live order: the
// reader's meetings, then the conversations, then the library.
// shared adds the sessions shared with the team (sharedSessions).
func (p teamCorpus) indexedDocuments(ctx context.Context, corpus *indexedCorpus, shared map[string]bool) []corpusapp.Document {
	defer steptrace.Step(ctx, "readerRule")()
	var docs []corpusapp.Document
	for _, meeting := range corpus.Meetings {
		if p.mayReadMeeting(ctx, meeting.Participants) {
			doc := corpusDocument(meeting.Document)
			doc.Metadata = meeting.Metadata
			docs = append(docs, doc)
		}
	}
	for _, conversation := range slices.Concat(corpus.Conversations, corpus.Library) {
		capture := intakedomain.Intake{
			Source:      intakedomain.Source{Kind: conversation.Kind},
			Association: intakedomain.Association{Participants: conversation.Participants},
		}
		if p.mayReadConversation(ctx, capture) || readsShared(shared, conversation.Kind, conversation.Locator) {
			doc := corpusDocument(conversation.Document)
			doc.Citation, doc.Session = conversation.Citation, conversation.Session
			doc.From = sentBy(conversation.Kind, conversation.Participants)
			docs = append(docs, doc)
		}
	}
	return docs
}

// sentBy is who a capture's participants name as its sender, by name, or
// by handle where it is an address and not a Slack id; "" where none is.
// A listing reads it where an index written before its lead kept the
// note's sender heading holds none (corpusapp.Lead).
func sentBy(kind intakedomain.SourceKind, participants []intakedomain.Participant) string {
	for _, p := range participants {
		if p.Role == "sender" {
			if p.DisplayName != "" || kind == intakedomain.SourceKindSlack {
				return p.DisplayName
			}
			return p.Handle
		}
	}
	return ""
}

// inParallel calls fn for every index below n, a bucket's worth of reads at
// once, and returns once all have.
func inParallel(n int, fn func(i int)) {
	slots := make(chan struct{}, 32)
	var wg sync.WaitGroup
	for i := range n {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			fn(i)
		}()
	}
	wg.Wait()
}
