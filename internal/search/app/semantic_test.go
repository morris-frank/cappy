package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/search/domain"
)

type fakeVectors struct {
	held    map[string]Held
	rows    map[string][]Chunk
	made    map[string]provenance.Block
	granted []string
	removed []string
	flushed int
}

func (f *fakeVectors) Held(context.Context) (map[string]Held, error) { return f.held, nil }

func (f *fakeVectors) Replace(_ context.Context, doc Indexable, hash string, chunks []Chunk, made provenance.Block) error {
	f.held[doc.Locator] = Held{Hash: hash, Access: doc.Access}
	f.rows[doc.Locator], f.made[doc.Locator] = chunks, made
	return nil
}

func (f *fakeVectors) Grant(_ context.Context, doc Indexable) error {
	f.held[doc.Locator] = Held{Hash: f.held[doc.Locator].Hash, Access: doc.Access}
	f.granted = append(f.granted, doc.Locator)
	return nil
}

func (f *fakeVectors) Flush(context.Context) error {
	f.flushed++
	return nil
}

func (f *fakeVectors) Remove(_ context.Context, locator string) error {
	delete(f.held, locator)
	f.removed = append(f.removed, locator)
	return nil
}

type fakeEmbedder struct {
	calls [][]string
	err   error
}

func (f *fakeEmbedder) Embed(_ context.Context, passages []string) ([][]float32, error) {
	f.calls = append(f.calls, passages)
	if f.err != nil {
		return nil, f.err
	}
	out := make([][]float32, len(passages))
	for i := range passages {
		out[i] = []float32{float32(i)}
	}
	return out, nil
}

func (f *fakeEmbedder) Provenance() provenance.Block {
	return provenance.Block{Model: "test-embedding"}
}

func indexable(locator, markdown string, readers ...string) Indexable {
	return Indexable{Document: domain.Document{Source: "slack", Locator: locator, Markdown: markdown}, Access: Access{Readers: readers}}
}

func TestSyncEmbedsOnlyNewOrChangedDocuments(t *testing.T) {
	vectors := &fakeVectors{
		held: map[string]Held{
			"same":    {Hash: contenthash.String("# Same\n\nwords"), Access: Access{Readers: []string{"a@x"}}},
			"changed": {Hash: contenthash.String("# Old"), Access: Access{Readers: []string{"a@x"}}},
			"regrant": {Hash: contenthash.String("# Regrant"), Access: Access{Readers: []string{"a@x"}}},
			"reshape": {Hash: contenthash.String("# Reshape"), Access: Access{Readers: []string{"a@x"}}, Reshape: true},
			"gone":    {Hash: "sha256:whatever"},
		},
		rows: map[string][]Chunk{}, made: map[string]provenance.Block{},
	}
	embedder := &fakeEmbedder{}
	synced, err := NewSemanticIndex(vectors, embedder).Sync(t.Context(), []Indexable{
		indexable("same", "# Same\n\nwords", "a@x"),
		indexable("changed", "# New\n\none\n\n# Two\n\ntwo", "a@x"),
		indexable("regrant", "# Regrant", "a@x", "b@x"),
		indexable("reshape", "# Reshape", "a@x"),
		indexable("new", "# New doc", "b@x"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := (Synced{Embedded: 2, Unchanged: 1, Regranted: 2, Removed: 1}); synced != want {
		t.Fatalf("Sync = %+v, want %+v", synced, want)
	}
	if len(embedder.calls) != 2 {
		t.Fatalf("the model was asked %d times, want 2: only the changed and the new document", len(embedder.calls))
	}
	// An older shape is rewritten as a regrant is, its vectors kept.
	if !slices.Equal(vectors.granted, []string{"regrant", "reshape"}) || len(vectors.removed) != 1 || vectors.removed[0] != "gone" {
		t.Fatalf("granted %v, removed %v", vectors.granted, vectors.removed)
	}
	made := vectors.made["changed"]
	if made.Claim != provenance.Inferred || made.Model != "test-embedding" || len(made.Inputs) != 1 || made.Inputs[0] != vectors.held["changed"].Hash {
		t.Fatalf("provenance = %+v: inferred, by the embedding model, from the document's hash", made)
	}
	if rows := vectors.rows["changed"]; len(rows) != 1 || rows[0].Ordinal != 0 {
		t.Fatalf("rows = %+v, want the re-embedded document whole", rows)
	}

	embedder.calls = nil
	again, err := NewSemanticIndex(vectors, embedder).Sync(t.Context(), []Indexable{
		indexable("same", "# Same\n\nwords", "a@x"),
		indexable("changed", "# New\n\none\n\n# Two\n\ntwo", "a@x"),
		indexable("regrant", "# Regrant", "b@x", "a@x"),
		indexable("new", "# New doc", "b@x"),
	})
	if err != nil || len(embedder.calls) != 0 || again.Unchanged != 4 {
		t.Fatalf("a second pass over the same corpus = %+v, %v, %d model calls; want all unchanged, none", again, err, len(embedder.calls))
	}
}

// An upsert embeds what it is given that is new or changed, regrants what
// changed access alone, and removes none it is not given: a replay's every
// row, upserted again, costs no model call.
func TestUpsertEmbedsOnlyWhatChangedAndRemovesNothing(t *testing.T) {
	vectors := &fakeVectors{held: map[string]Held{
		"other":   {Hash: "sha256:other"},
		"same":    {Hash: contenthash.String("# Same"), Access: Access{Readers: []string{"a@x"}}},
		"regrant": {Hash: contenthash.String("# Regrant"), Access: Access{Readers: []string{"a@x"}}},
	}, rows: map[string][]Chunk{}, made: map[string]provenance.Block{}}
	embedder := &fakeEmbedder{}
	synced, err := NewSemanticIndex(vectors, embedder).Upsert(t.Context(), []Indexable{
		indexable("arrived", "# Arrived", "a@x"), indexable("same", "# Same", "a@x"), indexable("regrant", "# Regrant", "b@x"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := (Synced{Embedded: 1, Unchanged: 1, Regranted: 1}); synced != want || len(embedder.calls) != 1 {
		t.Fatalf("Upsert = %+v after %d model calls, want %+v after one", synced, len(embedder.calls), want)
	}
	if vectors.held["arrived"].Hash != contenthash.String("# Arrived") || len(vectors.removed) != 0 || vectors.flushed != 1 {
		t.Fatalf("held %v, removed %v, flushed %d: want the arrival embedded, nothing removed, one flush", vectors.held, vectors.removed, vectors.flushed)
	}
}

func TestSyncStopsAtARefusal(t *testing.T) {
	vectors := &fakeVectors{held: map[string]Held{}, rows: map[string][]Chunk{}, made: map[string]provenance.Block{}}
	embedder := &fakeEmbedder{err: ErrNotGranted}
	_, err := NewSemanticIndex(vectors, embedder).Sync(t.Context(), []Indexable{indexable("a", "# A"), indexable("b", "# B")})
	if !errors.Is(err, ErrNotGranted) || len(embedder.calls) != 1 || len(vectors.held) != 0 {
		t.Fatalf("Sync = %v after %d calls, %d held: a refusal stops the pass and writes nothing", err, len(embedder.calls), len(vectors.held))
	}
	if vectors.flushed != 1 {
		t.Fatalf("Flush called %d times, want once: what was embedded before a failure is still written", vectors.flushed)
	}
}

func TestSyncWithinALimitEmbedsThePassagesThatLimitCuts(t *testing.T) {
	vectors := &fakeVectors{held: map[string]Held{}, rows: map[string][]Chunk{}, made: map[string]provenance.Block{}}
	embedder := &fakeEmbedder{}
	markdown := "# One\n\n" + strings.Repeat("a", 900) + "\n\n# Two\n\n" + strings.Repeat("b", 900)
	if _, err := NewSemanticIndex(vectors, embedder).Within(1000).Sync(t.Context(), []Indexable{indexable("doc", markdown)}); err != nil {
		t.Fatal(err)
	}
	want := domain.ChunksWithin(markdown, 1000)
	if len(want) != 2 || len(embedder.calls) != 1 || !slices.Equal(embedder.calls[0], want) {
		t.Fatalf("the model was asked %q, want the 1000-byte passages %q", embedder.calls, want)
	}
	if rows := vectors.rows["doc"]; len(rows) != 2 || rows[1].Ordinal != 1 {
		t.Fatalf("rows = %+v, want one per 1000-byte passage", rows)
	}
}
