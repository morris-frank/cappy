package meilisearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
	"github.com/morris-frank/cappy/internal/search/domain"
)

var _ searchapp.Vectors = (*Vectors)(nil)

// indexed is one passage as the double's index holds it.
func indexed(locator string, ordinal int, hash string, public bool, readers ...string) map[string]any {
	if readers == nil {
		readers = []string{}
	}
	return map[string]any{"id": PassageID(locator, ordinal), "locator": locator, "ordinal": ordinal, "hash": hash, "public": public, "readers": readers, "shape": PassageShape}
}

func TestHeldReadsEachDocumentsHashAndAccessAcrossPages(t *testing.T) {
	d := &double{}
	for i := range 1500 {
		d.held = append(d.held, indexed("big.md", i, "sha256:big", false, "a@x"))
	}
	d.held = append(d.held,
		indexed(`odd "quoted" \ locator.md`, 0, "sha256:odd", true),
		indexed("torn.md", 0, "sha256:one", false, "a@x"),
		indexed("torn.md", 1, "sha256:two", false, "a@x"),
		indexed("gap.md", 0, "sha256:gap", false),
		indexed("gap.md", 2, "sha256:gap", false),
		indexed("split.md", 0, "sha256:split", false, "a@x"),
		indexed("split.md", 1, "sha256:split", false, "b@x"),
		map[string]any{"id": PassageID("unshaped.md", 0), "locator": "unshaped.md", "ordinal": 0, "hash": "sha256:u", "public": false, "readers": []string{}},
	)
	held, err := NewVectors(newClient(d.serve(t))).Held(t.Context())
	if err != nil {
		t.Fatalf("Held: %v", err)
	}
	want := map[string]searchapp.Held{
		"big.md":                    {Hash: "sha256:big", Access: searchapp.Access{Readers: []string{"a@x"}}},
		`odd "quoted" \ locator.md`: {Hash: "sha256:odd", Access: searchapp.Access{Public: true, Readers: []string{}}},
		// A document whose passages disagree, or miss an ordinal, was torn by
		// a write that stopped part way: no hash, so the pass rewrites it.
		"torn.md":  {Access: searchapp.Access{Readers: []string{"a@x"}}},
		"gap.md":   {Access: searchapp.Access{Readers: []string{}}},
		"split.md": {Access: searchapp.Access{Readers: []string{"a@x"}}},
		// Written before body and speakers were: its vector stands, and
		// Grant writes them.
		"unshaped.md": {Hash: "sha256:u", Access: searchapp.Access{Readers: []string{}}, Reshape: true},
	}
	if !reflect.DeepEqual(held, want) {
		t.Fatalf("Held = %+v\nwant %+v", held, want)
	}
	var pages int
	for _, c := range d.calls {
		if c.Method != http.MethodGet || c.Path != "/indexes/corpus/documents" {
			continue
		}
		pages++
		q, _ := url.ParseQuery(c.Query)
		// Held reads what the pass compares and nothing a reader would see:
		// never a passage's text, title or participants.
		if q.Get("fields") != "locator,ordinal,hash,public,readers,shape" {
			t.Errorf("Held asked for fields %q", q.Get("fields"))
		}
	}
	if pages != 2 {
		t.Errorf("Held read %d pages of 1,508 passages, want 2", pages)
	}
}

func TestReplacePutsEachPassageWithItsVectorHashAndProvenance(t *testing.T) {
	d := &double{}
	markdown := "# One\n\n" + strings.Repeat("a", 900) + "\n\n# Two\n\n" + strings.Repeat("b", 900)
	doc := searchapp.Indexable{
		Document: domain.Document{Source: "meetings", Title: "Trial review", Locator: "meetings/review.md", Markdown: markdown},
		Access:   searchapp.Access{Readers: []string{"Mara@Acme.example"}},
		Facets:   searchapp.Facets{Kind: "meeting", Date: "2026-11-05", Participants: []string{"Mara Fraser"}},
	}
	hash := contenthash.String(markdown)
	made := provenance.Block{Claim: provenance.Inferred, Model: "text-multilingual-embedding-002", Inputs: []string{hash}}
	v := NewVectors(newClient(d.serve(t)))
	err := v.Replace(t.Context(), doc, hash,
		[]searchapp.Chunk{{Ordinal: 0, Embedding: []float32{1}}, {Ordinal: 1, Embedding: []float32{2}}}, made)
	if err == nil {
		err = v.Flush(t.Context())
	}
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	writes := d.writes()
	if len(writes) != 1 || writes[0].Method != http.MethodPost || writes[0].Path != "/indexes/corpus/documents" {
		t.Fatalf("Replace of a document never held sent %+v, want one POST of its passages and no delete", writes)
	}
	var sent []map[string]any
	if err := json.Unmarshal(writes[0].Body, &sent); err != nil || len(sent) != 2 {
		t.Fatalf("sent %s, want two passages", writes[0].Body)
	}
	chunks := domain.ChunksWithin(markdown, PassageLimit)
	for i, p := range sent {
		if p["id"] != PassageID(doc.Locator, i) || p["text"] != chunks[i] || p["hash"] != hash {
			t.Errorf("passage %d = id %v, hash %v, text %.20q", i, p["id"], p["hash"], p["text"])
		}
		if p["kind"] != "meeting" || p["date"] != "2026-11-05" || p["dateNum"] != float64(20261105) || !reflect.DeepEqual(p["participants"], []any{"Mara Fraser"}) {
			t.Errorf("passage %d's facets = %v %v %v %v", i, p["kind"], p["date"], p["dateNum"], p["participants"])
		}
		if !reflect.DeepEqual(p["readers"], []any{"mara@acme.example"}) || p["public"] != false {
			t.Errorf("passage %d's access = %v %v", i, p["public"], p["readers"])
		}
		if !reflect.DeepEqual(p["_vectors"], map[string]any{"vertex": []any{float64(i + 1)}}) {
			t.Errorf("passage %d's _vectors = %v", i, p["_vectors"])
		}
		if m, _ := p["made"].(map[string]any); m["model"] != made.Model || m["claim"] != string(provenance.Inferred) {
			t.Errorf("passage %d's provenance = %v", i, p["made"])
		}
	}
}

func TestReplaceOfAShrunkDocumentDeletesItsStaleOrdinals(t *testing.T) {
	d := &double{held: []map[string]any{
		indexed(`a "b".md`, 0, "sha256:old", false),
		indexed(`a "b".md`, 1, "sha256:old", false),
		indexed(`a "b".md`, 2, "sha256:old", false),
	}}
	v := NewVectors(newClient(d.serve(t)))
	if _, err := v.Held(t.Context()); err != nil {
		t.Fatal(err)
	}
	doc := searchapp.Indexable{Document: domain.Document{Locator: `a "b".md`, Markdown: "# Short"}}
	if err := v.Replace(t.Context(), doc, "sha256:new", []searchapp.Chunk{{Ordinal: 0, Embedding: []float32{1}}}, provenance.Block{}); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if err := v.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	writes := d.writes()
	if len(writes) != 2 || writes[1].Path != "/indexes/corpus/documents/delete" {
		t.Fatalf("Replace sent %+v, want the passages put and then the stale ones deleted", writes)
	}
	assertJSON(t, writes[1].Body, `{"filter": "locator = \"a \\\"b\\\".md\" AND ordinal >= 1"}`)
	if !d.polled("1") || !d.polled("2") {
		t.Errorf("Replace did not wait for both tasks: %+v", d.calls)
	}
}

// TestReplacesShareOneTask holds the fill's speed: Meilisearch costs ~0.75 s
// a task whatever its size, so documents are put together, one task per
// putBatch passages and one for the rest at Flush, never one per document.
func TestReplacesShareOneTask(t *testing.T) {
	d := &double{}
	v := NewVectors(newClient(d.serve(t)))
	chunk := []searchapp.Chunk{{Ordinal: 0, Embedding: []float32{1}}}
	for i := range putBatch + 2 {
		doc := searchapp.Indexable{Document: domain.Document{Locator: fmt.Sprintf("doc-%d.md", i), Markdown: "# A"}}
		if err := v.Replace(t.Context(), doc, "h", chunk, provenance.Block{}); err != nil {
			t.Fatalf("Replace %d: %v", i, err)
		}
	}
	if got := len(d.writes()); got != 1 {
		t.Fatalf("%d Replaces sent %d writes before Flush, want 1: the full batch", putBatch+2, got)
	}
	if err := v.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	writes := d.writes()
	var first, rest []map[string]any
	if len(writes) != 2 || json.Unmarshal(writes[0].Body, &first) != nil || json.Unmarshal(writes[1].Body, &rest) != nil {
		t.Fatalf("writes = %+v, want the batch and the rest", writes)
	}
	if len(first) != putBatch || len(rest) != 2 {
		t.Fatalf("puts of %d and %d passages, want %d and 2", len(first), len(rest), putBatch)
	}
}

func TestReplaceRefusesChunksTheLimitDidNotCut(t *testing.T) {
	d := &double{}
	doc := searchapp.Indexable{Document: domain.Document{Locator: "x.md", Markdown: "# One\n\n" + strings.Repeat("a", 1500)}}
	err := NewVectors(newClient(d.serve(t))).Replace(t.Context(), doc, "h", []searchapp.Chunk{{Ordinal: 0, Embedding: []float32{1}}}, provenance.Block{})
	if err == nil || len(d.writes()) != 0 {
		t.Fatalf("Replace of 1 chunk for %d passages = %v after %d writes, want refused before any write",
			len(domain.ChunksWithin(doc.Markdown, PassageLimit)), err, len(d.writes()))
	}
}

func TestGrantRewritesAccessAndDerivedFieldsAcrossTheDocumentsPassages(t *testing.T) {
	d := &double{held: []map[string]any{
		indexed("doc.md", 0, "sha256:h", false, "a@x"),
		indexed("doc.md", 1, "sha256:h", false, "a@x"),
		indexed("other.md", 0, "sha256:o", false, "a@x"),
	}}
	v := NewVectors(newClient(d.serve(t)))
	if _, err := v.Held(t.Context()); err != nil {
		t.Fatal(err)
	}
	meeting := searchapp.Indexable{
		Document: domain.Document{Locator: "doc.md", Markdown: "**Ada**\nThe block " + strings.Repeat("responded ", 60) + "\n\n**Bo** · 00:01–00:02\nOnly " + strings.Repeat("there ", 60)},
		Access:   searchapp.Access{Public: true, Readers: []string{" B@x ", "a@x"}},
		Facets:   searchapp.Facets{Kind: MeetingKind},
	}
	if err := v.Grant(t.Context(), meeting); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	other := searchapp.Indexable{Document: domain.Document{Locator: "other.md", Markdown: "**Note**\nKept."}, Access: searchapp.Access{Public: true}}
	if err := v.Grant(t.Context(), other); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if len(d.writes()) != 0 {
		t.Fatalf("Grant wrote before Flush; a task per document regranted 43,000 over hours")
	}
	if err := v.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	writes := d.writes()
	if len(writes) != 1 || writes[0].Method != http.MethodPut || writes[0].Path != "/indexes/corpus/documents" {
		t.Fatalf("Grant sent %+v, want one PUT: a partial update", writes)
	}
	// No text and no _vectors: Meilisearch keeps both. A meeting's labels
	// are its speakers and out of its body; a bold line elsewhere is words.
	assertJSON(t, writes[0].Body, `[
		{"id": "`+PassageID("doc.md", 0)+`", "public": true, "readers": ["b@x", "a@x"], "body": "The block `+strings.TrimSpace(strings.Repeat("responded ", 60))+`", "speakers": ["Ada"], "shape": 1},
		{"id": "`+PassageID("doc.md", 1)+`", "public": true, "readers": ["b@x", "a@x"], "body": "Only `+strings.TrimSpace(strings.Repeat("there ", 60))+`", "speakers": ["Bo"], "shape": 1},
		{"id": "`+PassageID("other.md", 0)+`", "public": true, "readers": [], "body": "**Note**\nKept.", "speakers": [], "shape": 1}
	]`)
	if !d.polled("1") {
		t.Errorf("Flush did not wait for its task")
	}
}

func TestGrantOfADocumentHeldReadNoPassageOfIsRefused(t *testing.T) {
	d := &double{}
	if err := NewVectors(newClient(d.serve(t))).Grant(t.Context(), searchapp.Indexable{Document: domain.Document{Locator: "never.md"}, Access: searchapp.Access{Public: true}}); err == nil || len(d.writes()) != 0 {
		t.Fatalf("Grant = %v after %d writes, want refused: a partial update of an unknown id would create a passage with no text", err, len(d.writes()))
	}
}

func TestRemoveDeletesByLocatorFilter(t *testing.T) {
	d := &double{}
	if err := NewVectors(newClient(d.serve(t))).Remove(t.Context(), "gone.md"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	writes := d.writes()
	if len(writes) != 1 || writes[0].Method != http.MethodPost || writes[0].Path != "/indexes/corpus/documents/delete" {
		t.Fatalf("Remove sent %+v", writes)
	}
	assertJSON(t, writes[0].Body, `{"filter": "locator = \"gone.md\""}`)
	if !d.polled("1") {
		t.Errorf("Remove did not wait for its task")
	}
}

func TestARefusedKeyIsNotGrantedForTheSync(t *testing.T) {
	d := &double{answer: map[string]int{"GET /indexes/corpus/documents": http.StatusUnauthorized}}
	if _, err := NewVectors(newClient(d.serve(t))).Held(t.Context()); !errors.Is(err, searchapp.ErrNotGranted) {
		t.Fatalf("Held = %v, want searchapp.ErrNotGranted", err)
	}
}

// TestASecondSyncOverTheSameCorpusCostsNothing drives searchapp's Sync over
// the adapter: the first pass embeds and puts, the second, over what the
// first wrote, makes no model call and no write, and a roster change alone
// regrants without the model.
func TestASecondSyncOverTheSameCorpusCostsNothing(t *testing.T) {
	d := &double{}
	server := d.serve(t)
	embedder := &countingEmbedder{}
	doc := searchapp.Indexable{Document: domain.Document{Locator: "doc.md", Markdown: "# A\n\nwords"}, Access: searchapp.Access{Readers: []string{"a@x"}}}
	sync := func(doc searchapp.Indexable) searchapp.Synced {
		t.Helper()
		synced, err := searchapp.NewSemanticIndex(NewVectors(newClient(server)), embedder).Within(PassageLimit).Sync(t.Context(), []searchapp.Indexable{doc})
		if err != nil {
			t.Fatal(err)
		}
		return synced
	}
	if got := sync(doc); got.Embedded != 1 || embedder.passages != 1 {
		t.Fatalf("first pass = %+v after %d passages embedded", got, embedder.passages)
	}
	d.hold(t, d.writes()[0].Body)

	before := len(d.writes())
	if got := sync(doc); got.Unchanged != 1 || embedder.passages != 1 || len(d.writes()) != before {
		t.Fatalf("second pass = %+v, %d passages embedded, %d writes: want unchanged, none, none", got, embedder.passages, len(d.writes())-before)
	}
	doc.Access.Readers = []string{"a@x", "b@x"}
	if got := sync(doc); got.Regranted != 1 || embedder.passages != 1 {
		t.Fatalf("a roster change = %+v after %d passages embedded, want regranted with no model call", got, embedder.passages)
	}
}

type countingEmbedder struct{ passages int }

func (e *countingEmbedder) Embed(_ context.Context, passages []string) ([][]float32, error) {
	e.passages += len(passages)
	out := make([][]float32, len(passages))
	for i := range out {
		out[i] = []float32{1}
	}
	return out, nil
}

func (*countingEmbedder) Provenance() provenance.Block { return provenance.Block{Model: "test"} }

// hold makes a Put body the double's index.
func (d *double) hold(t *testing.T, body []byte) {
	t.Helper()
	var docs []map[string]any
	if err := json.Unmarshal(body, &docs); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.held = docs
}

// TestVectorsHasThePortsMethodsAndNoOther holds the absence beside
// TestEveryReadCarriesTheReadersFilter's: Held reads only what the pass compares,
// and nothing here searches.
func TestVectorsHasThePortsMethodsAndNoOther(t *testing.T) {
	var methods []string
	typ := reflect.TypeOf(&Vectors{})
	for i := range typ.NumMethod() {
		methods = append(methods, typ.Method(i).Name)
	}
	if want := []string{"Flush", "Grant", "Held", "Remove", "Replace"}; !slices.Equal(methods, want) {
		t.Fatalf("Vectors' methods = %v, want %v", methods, want)
	}
}
