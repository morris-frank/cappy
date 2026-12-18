package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/zotero"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// The hosted pass leaves the corpus behind as one index, and serve answers
// every reader from it exactly what the live projection would — documents,
// custody and the access rule over both — reading no capture to do so: a
// capture held after the pass is not there until the next one.
func TestServeAnswersEachReaderFromTheHostedPassesIndexAsTheLiveCorpusWould(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	store := os.Getenv("CAPPY_DATA_DIR")
	storeSession(t, store, intakedomain.SourceKindSessions, "claude-code")

	if err := hostedPass(t.Context(), &cobra.Command{}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("the hosted pass: %v", err)
	}

	public := []intakedomain.SourceKind{intakedomain.SourceKindSlack}
	live := teamCorpus{sources: public, stderr: io.Discard}
	pass := passIndex(t, store)
	indexed := func() teamCorpus {
		return teamCorpus{sources: public, stderr: io.Discard, index: pass}
	}
	readers := map[string]context.Context{
		"nobody verified": context.Background(),
		"ada":             corpusapp.WithReader(context.Background(), "ada@acme.example"),
		"bob":             corpusapp.WithReader(context.Background(), "bob@acme.example"),
		"the owner":       corpusapp.WithReader(context.Background(), "Operator@Example.com"),
	}
	answers := func(corpus teamCorpus, ctx context.Context) ([]corpusapp.Entry, corpusapp.Holdings) {
		t.Helper()
		listed, err := corpus.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		held, err := corpus.Holdings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return listed, held
	}
	same := func(a, b corpusapp.Holdings) bool {
		return slices.Equal(a.Captures, b.Captures) && slices.EqualFunc(a.Documents, b.Documents, func(x, y corpusapp.HeldDocument) bool {
			return x.Hash == y.Hash && slices.Equal(x.Parts, y.Parts)
		})
	}
	for who, ctx := range readers {
		wantListed, wantHeld := answers(live, ctx)
		listed, held := answers(indexed(), ctx)
		if !reflect.DeepEqual(listed, wantListed) {
			t.Errorf("%s's indexed listing = %v, want the live %v", who, listed, wantListed)
		}
		if !same(held, wantHeld) {
			t.Errorf("%s's indexed custody = %+v, want the live %+v", who, held, wantHeld)
		}
	}

	storeConversation(t, store, intakedomain.SourceKindSlack,
		"slack/channels/C0TRIALS/messages/1754300099.1", `{"text":"held after the pass"}`)
	nobody := readers["nobody verified"]
	if listed, held := answers(indexed(), nobody); len(listed) != 1 || len(held.Captures) != 1 {
		t.Errorf("the index answers %d documents and %d captures, want the pass's one each: serve read past it", len(listed), len(held.Captures))
	}
	if listed, _ := answers(live, nobody); len(listed) != 2 {
		t.Fatalf("the live corpus lists %d, want the capture held after the pass too", len(listed))
	}
}

// The hosted pass indexes the library's documents, and the index answers
// them as the live corpus does: a public feed entry to anybody, with its held
// summary, and a non-public link page on no roster to nobody, verified or
// not.
func TestTheIndexAnswersTheLibrarysDocumentsByTheConversationsRule(t *testing.T) {
	store := seedLibrary(t, "[search]\npublic = [\"feed\"]\n")
	if err := hostedPass(t.Context(), &cobra.Command{}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("the hosted pass: %v", err)
	}
	public := []intakedomain.SourceKind{intakedomain.SourceKindFeed}
	corpus := teamCorpus{sources: public, stderr: io.Discard, index: passIndex(t, store)}
	for _, ctx := range []context.Context{context.Background(), corpusapp.WithReader(context.Background(), "ada@acme.example")} {
		listed, err := corpus.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(listed) != 1 || listed[0].Locator != "feeds/seed/g1" {
			t.Errorf("listed %v, want the feed entry alone", listed)
		}
		doc, found, err := corpus.Fetch(ctx, "feeds/seed/g1")
		if err != nil || !found || !strings.Contains(doc.Markdown, "Breeders & rules.") {
			t.Errorf("fetched %q, %v, %v; want the entry with its held summary", doc.Markdown, found, err)
		}
		if _, found, _ := corpus.Fetch(ctx, "https://acme.test/breeders-plan"); found {
			t.Error("the link page was fetched; nothing makes it anybody's")
		}
	}
}

// The index carries what the library's cards draw, as the live corpus reads
// it: a Zotero item's reference from its CSL-JSON and dateAdded, a paper's
// from its held bioRxiv record.
func TestTheIndexCarriesTheLibrarysCardsAsTheLiveCorpusReadsThem(t *testing.T) {
	store := clitest.IsolatedStore(t)
	added := time.Date(2026, 9, 24, 19, 6, 15, 0, time.UTC)
	citation := `{"id":"1/ZQ7TRIAL","type":"article-journal","title":"Rhizosphere assembly under drought","container-title":"Soil Biology and Biochemistry","abstract":"We follow root-associated communities across a drought gradient.","author":[{"family":"Ackerley","given":"Ruth"},{"family":"Brandt","given":"Ivo"}],"issued":{"date-parts":[[2026,3,2]]}}`
	preprint := heldPreprint(t, "10.64898/2026.08.24.746745")
	for i, doc := range []struct {
		kind              intakedomain.SourceKind
		locator, artifact string
		association       intakedomain.Association
		body              string
	}{
		{intakedomain.SourceKindZotero, "zotero/groups/1/items/ZQ7TRIAL", "item", intakedomain.Association{Title: "Rhizosphere assembly under drought", Citation: []byte(citation), AddedAt: added}, "%PDF-1.7"},
		{intakedomain.SourceKindLiterature, "literature/doi/10.64898/2026.08.24.746745", "biorxiv-record", intakedomain.Association{Title: "Phage"}, preprint},
	} {
		if _, err := artifactstore.New(localfs.New(store), nil).Put(t.Context(), artifactstore.Request{
			IntakeID:     intakedomain.IntakeID(fmt.Sprintf("019fda81-83cf-72d1-bd4a-f55b6715f8c%d", i)),
			RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
			Source:       intakedomain.Source{Kind: doc.kind, Locator: doc.locator},
			ArtifactKind: doc.artifact,
			MediaType:    "application/json",
			CapturedAt:   time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC),
			Association:  doc.association,
			Body:         strings.NewReader(doc.body),
		}); err != nil {
			t.Fatal(err)
		}
	}
	writeSearchConfig(t, store, "[search]\npublic = [\"zotero\", \"literature\"]\n")
	if err := hostedPass(t.Context(), &cobra.Command{}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("the hosted pass: %v", err)
	}

	public := []intakedomain.SourceKind{intakedomain.SourceKindZotero, intakedomain.SourceKindLiterature}
	want := map[string]corpusapp.Entry{
		"zotero": {Citation: &corpusapp.Citation{
			Title: "Rhizosphere assembly under drought", Publication: "Soil Biology and Biochemistry",
			Authors: []string{"Ackerley, Ruth", "Brandt, Ivo"}, Abstract: "We follow root-associated communities across a drought gradient.", Added: added,
		}},
		"literature": {Citation: &corpusapp.Citation{
			Authors:   []string{"Cho, H.", "Hour, S.", "Roux, S.", "Coclet, C.", "Amusat, O.", "Mutalik, V. K.", "Kazakov, A. E.", "Levy, A.", "Nachmias, N.", "Aureli, L.", "Sweet, T. S.", "Visel, A.", "Ceballos, R. M.", "Basso, J. T. R."},
			Server:    "bioRxiv",
			Published: "2026-09-01",
		}},
	}
	for name, corpus := range map[string]teamCorpus{
		"live":    {sources: public, stderr: io.Discard},
		"indexed": {sources: public, stderr: io.Discard, index: passIndex(t, store)},
	} {
		listed, err := corpus.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(listed) != 2 {
			t.Fatalf("the %s corpus lists %v, want the item and the paper", name, listed)
		}
		for _, doc := range listed {
			if w := want[doc.Source]; !reflect.DeepEqual(doc.Citation, w.Citation) {
				t.Errorf("the %s corpus's %s = %+v; want %+v", name, doc.Source, doc.Citation, w.Citation)
			}
		}
	}
}

// heldPreprint is the entry for doi in testdata/literature's real bioRxiv
// answer, as a biorxiv-record holds it.
func heldPreprint(t *testing.T, doi string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "literature", "biorxiv-details-microbiology.json"))
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Collection []json.RawMessage `json:"collection"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	for _, entry := range page.Collection {
		var held struct {
			DOI string `json:"doi"`
		}
		if json.Unmarshal(entry, &held) == nil && held.DOI == doi {
			return string(entry)
		}
	}
	t.Fatalf("no bioRxiv fixture entry %s", doi)
	return ""
}

// A Zotero card carries its item's latest metadata — the sidecar's, or a
// later revision held beside it — its held PDF by the key custody serves it
// under, readable as the capture is, and whether the converter's markdown of it is
// held; an item held before its metadata carries none of it, as the live
// corpus and the index alike read it.
func TestAZoteroCardCarriesItsLatestMetadataItsFileAndItsMarkdown(t *testing.T) {
	store := clitest.IsolatedStore(t)
	citation := func(title string) intakedomain.Association {
		return intakedomain.Association{Title: title, Citation: []byte(`{"type":"article-journal","title":"` + title + `","author":[{"family":"Ackerley","given":"Ruth"}]}`)}
	}
	source := intakedomain.Source{Kind: intakedomain.SourceKindZotero, Locator: "zotero/groups/1/items/ZQ7TRIAL"}
	taken := &intakedomain.ZoteroItem{Version: 10, ItemType: "journalArticle", Tags: []intakedomain.ZoteroTag{{Tag: "drought"}}, Collections: []string{"Trials 2026"}}
	association := citation("Rhizosphere assembly under drought")
	association.Zotero = taken
	hash := holdForExtraction(t, store, "019fda81-83cf-72d1-bd4a-f55b6715f8c1", source, "attachment", "application/pdf", association, []byte("%PDF-1.7 drought"))
	writeProjection(t, store, hash, extractapp.RenderNote(extractapp.Note{
		Facts: extractapp.Facts{Title: "Rhizosphere assembly under drought"}, Body: "## Results\n\nCommunities shift within days.\n",
		Provenance: provenance.Block{Claim: provenance.Derived, Tool: "cappy-corpus", Inputs: []string{hash}},
	}))
	later := *taken
	later.Version = 12
	later.Notes = []intakedomain.ZoteroNote{{Key: "N1", HTML: "<p><strong>Reading</strong> notes</p>"}}
	later.Attachments = []intakedomain.ZoteroAttachment{{Key: "PDF1", Title: "Full Text PDF", ContentType: "application/pdf", Annotations: []intakedomain.ZoteroAnnotation{
		{Key: "H1", Type: "highlight", Text: "Communities shift within days.", Comment: "Check against our plots", Color: "#ffd400", PageLabel: "4"},
	}}}
	if _, err := zotero.NewRevisions(localfs.New(store)).Keep(t.Context(), intakedomain.Intake{Source: source, Association: association}, &later); err != nil {
		t.Fatal(err)
	}
	holdForExtraction(t, store, "019fda81-83cf-72d1-bd4a-f55b6715f8c2", intakedomain.Source{Kind: intakedomain.SourceKindZotero, Locator: "zotero/groups/1/items/OLDER"},
		"citation", "application/json", citation("Nitrogen under cover crops"), []byte(`{"title":"Nitrogen under cover crops"}`))
	writeSearchConfig(t, store, "[search]\npublic = [\"zotero\"]\n")
	if err := hostedPass(t.Context(), &cobra.Command{}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("the hosted pass: %v", err)
	}

	public := []intakedomain.SourceKind{intakedomain.SourceKindZotero}
	for name, corpus := range map[string]teamCorpus{
		"live":    {sources: public, stderr: io.Discard},
		"indexed": {sources: public, stderr: io.Discard, index: passIndex(t, store)},
	} {
		listed, err := corpus.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		cards := map[string]*corpusapp.Citation{}
		for _, doc := range listed {
			cards[doc.Locator] = doc.Citation
		}
		item, older := cards["zotero/groups/1/items/ZQ7TRIAL"], cards["zotero/groups/1/items/OLDER"]
		if item == nil || older == nil {
			t.Fatalf("the %s corpus lists %v, want both items cited", name, listed)
		}
		want := corpusapp.Citation{
			Title: "Rhizosphere assembly under drought", Authors: []string{"Ackerley, Ruth"},
			FileType: "application/pdf", Extracted: true,
			ItemType: "journalArticle", Tags: []string{"drought"}, Collections: []string{"Trials 2026"}, Notes: []string{"**Reading** notes"},
			Attachments: []corpusapp.Attachment{{Title: "Full Text PDF", Annotations: []corpusapp.Annotation{
				{Type: "highlight", Text: "Communities shift within days.", Comment: "Check against our plots", Color: "#ffd400", Page: "4"},
			}}},
		}
		file := item.File
		item.File = ""
		if !reflect.DeepEqual(*item, want) {
			t.Errorf("the %s corpus's item = %+v;\nwant %+v", name, *item, want)
		}
		if media, found, err := corpus.Media(t.Context(), file); err != nil || !found || media.MediaType != "application/pdf" {
			t.Errorf("the %s corpus's file %q = %v, %v; want the PDF, readable as its capture", name, file, found, err)
		} else {
			_ = media.Close()
		}
		if want := (corpusapp.Citation{Title: "Nitrogen under cover crops", Authors: []string{"Ackerley, Ruth"}}); !reflect.DeepEqual(*older, want) {
			t.Errorf("the %s corpus's item with no metadata = %+v; want %+v, as before", name, *older, want)
		}
		page := corpusapp.NewPage(corpusapp.NewAnswers(corpus, corpus), slog.New(slog.DiscardHandler)).Handler()
		for _, query := range []string{"type:journalArticle", "tag:drought", `collection:"Trials 2026"`} {
			rec := httptest.NewRecorder()
			page.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/zotero?"+url.Values{"query": {query}}.Encode(), nil))
			if body := rec.Body.String(); !strings.Contains(body, "ZQ7TRIAL") || strings.Contains(body, "items/OLDER") {
				t.Errorf("the %s corpus's /zotero?query=%s = %d, want the item alone:\n%s", name, query, rec.Code, body)
			}
		}
	}
}

// An extraction's inline images are bytes, not words: on 2026-11-02 they took
// the index from 14 MB to 192 MB and every serve instance out of memory.
func TestTheIndexHoldsAnExtractionsWordsAndNotItsInlineImages(t *testing.T) {
	row := intakedomain.CaptureRow{Label: "A paper", Projection: "Before ![Figure 1](data:image/png;base64,iVBORw0KGgo=) after\n\n![img-0.jpeg](data:image/jpeg;base64,/9j/4AAQ)"}
	row.Intake.Source.Kind = intakedomain.SourceKindZotero
	row.Intake.Source.Locator = "zotero:ABC"

	got := indexConversation(row, intakedomain.SlackNames{}).Markdown
	if strings.Contains(got, "base64") {
		t.Fatalf("index holds an inline image:\n%s", got)
	}
	for _, want := range []string{"Before", "after"} {
		if !strings.Contains(got, want) {
			t.Fatalf("index lost %q:\n%s", want, got)
		}
	}
}

// A library card is drawn only of what holds a reference: a Zotero item whose
// CSL-JSON will not read is an error and no card, and a literature capture
// that is no PubMed or bioRxiv record, or a capture of another kind, is no
// card and no error, read from nowhere.
func TestALibraryCardIsDrawnOnlyOfAReadableReference(t *testing.T) {
	data := objectstoretest.NewMemory()
	captures, revisions := artifactstore.New(data, nil), zotero.NewRevisions(data)
	row := func(kind intakedomain.SourceKind, artifact string, citation string) intakedomain.CaptureRow {
		var r intakedomain.CaptureRow
		r.Key = "absent"
		r.Intake.Source = intakedomain.Source{Kind: kind, Locator: string(kind) + "/x"}
		r.Intake.Artifact.Kind = artifact
		r.Intake.Association.Citation = []byte(citation)
		return r
	}
	if card, err := readLibraryCard(t.Context(), captures, revisions, row(intakedomain.SourceKindZotero, "item", "{not json")); err == nil || card.Citation != nil {
		t.Errorf("an unreadable Zotero citation = %+v, %v; want no card and an error", card, err)
	}
	for _, r := range []intakedomain.CaptureRow{
		row(intakedomain.SourceKindZotero, "item", ""),
		row(intakedomain.SourceKindLiterature, "openalex-work", ""),
		row(intakedomain.SourceKindFeed, "entry", `{"title":"x"}`),
	} {
		if card, err := readLibraryCard(t.Context(), captures, revisions, r); err != nil || card.Citation != nil {
			t.Errorf("a %s %s = %+v, %v; want no card and no error", r.Intake.Source.Kind, r.Intake.Artifact.Kind, card, err)
		}
	}
}

// A session is listed under its own title, never its label's stamp, and its
// row counts the turns its whole note holds.
func TestASessionIsListedByItsTitleAndCountedOffItsWholeNote(t *testing.T) {
	note := "---\ntype: note\ntitle: \"Panel review\"\nstartedAt: 2026-08-04T09:00:00Z\nendedAt: 2026-08-04T09:30:00Z\nmarioNote: \"sha256:x\"\n---\n# Panel review\n\n## user · 2026-08-04 09:00:00 UTC\n\nCheck it.\n\n## assistant · 2026-08-04 09:30:00 UTC\n\n" + strings.Repeat("words ", 2000) + "\n"
	row := intakedomain.CaptureRow{
		Label: "2026-08-04 09:00 Panel review",
		Intake: intakedomain.Intake{
			Source:      intakedomain.Source{Kind: intakedomain.SourceKindSessions, Locator: "claude-code/s1"},
			Association: intakedomain.Association{Title: "Panel review", Participants: []intakedomain.Participant{{Handle: "ada@acme.example"}}},
		},
		Projection: note,
	}
	serve := teamCorpus{stderr: io.Discard, index: &corpusIndex{fixed: &indexedCorpus{Library: []indexedConversation{indexConversation(row, intakedomain.SlackNames{})}}}}
	listed, err := serve.List(corpusapp.WithReader(t.Context(), "ada@acme.example"))
	if err != nil || len(listed) != 1 {
		t.Fatalf("listed %+v, %v; want the session", listed, err)
	}
	want := corpusapp.Document{Source: "sessions", Title: "Panel review", Locator: "claude-code/s1", Markdown: note}.Entry()
	if !reflect.DeepEqual(listed[0], want) {
		t.Errorf("listed %+v, want the entry its whole note makes, %+v", listed[0], want)
	}
	if got := listed[0].RowMeta(); got != "2 turns" || listed[0].Title != "Panel review" || listed[0].Date != "2026-08-04" {
		t.Errorf("row %q, %q, %q; want its title, day and two turns", listed[0].Title, listed[0].Date, got)
	}
}

// passIndex is serve's corpus as the pass over store gathered it, held as
// the listing would hold it.
func passIndex(t *testing.T, store string) *corpusIndex {
	t.Helper()
	corpus, err := gatherCorpusIndex(t.Context(), localfs.New(store), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return &corpusIndex{fixed: corpus}
}

// S2.2 and G1: a hosted serve lists from the corpus listing alone; in any
// other mode it is unavailable, never a scan of the bucket per request.
func TestAHostedServeOutsideSQLIsUnavailableNotAScan(t *testing.T) {
	t.Setenv(envBucket, "example-corpus")
	for _, mode := range []string{"", "shadow", "off"} {
		t.Setenv(envCorpusProjection, mode)
		corpus := teamCorpus{sources: []intakedomain.SourceKind{intakedomain.SourceKindSlack}, stderr: io.Discard, index: &corpusIndex{}}
		if _, err := corpus.List(context.Background()); !errors.Is(err, corpusapp.ErrDependencyUnavailable) {
			t.Errorf("mode %q: a hosted listing = %v; want ErrDependencyUnavailable", mode, err)
		}
	}
}
