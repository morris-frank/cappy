package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/search/domain"
)

// ErrNotGranted is a store or embedder refusing this identity: the semantic
// index not consulted, which the caller says once and never fails a pass for.
var ErrNotGranted = errors.New("not granted")

// ErrThrottled is an embedder refusing for its quota, 429: retried later and
// a warning, never a failure of the index.
var ErrThrottled = errors.New("throttled")

// Access is what a reader's query will be narrowed by, decided by the
// composition root from the same rules serve reads: a public document is
// anybody's, and any other only the lowercased handles in Readers'.
type Access struct {
	Public  bool
	Readers []string
}

// Indexable is one document the semantic index should hold, who may read
// it, and the facets an index may filter it by.
type Indexable struct {
	domain.Document
	Access Access
	Facets Facets
}

// Facets is what the corpus knows of a document beyond its text: its kind,
// its date as the corpus gives it, a day first where known and empty where
// not, and the names of its participants. An index that filters by none
// ignores them; a change to them alone rewrites nothing until the
// document's markdown changes.
type Facets struct {
	Kind         string
	Date         string
	Participants []string
}

// Held is what the index holds for one document: the hash its chunks were
// embedded from, the access they carry, and Reshape where the fields a store
// derives from their text are of an older shape than it writes now.
type Held struct {
	Hash    string
	Access  Access
	Reshape bool
}

// Chunk is one embedded passage: its ordinal in domain.Chunks of the
// document's markdown, and its vector.
type Chunk struct {
	Ordinal   int
	Embedding []float32
}

// Embedder turns passages into vectors, one per passage in order, and says
// which model did.
type Embedder interface {
	Embed(ctx context.Context, passages []string) ([][]float32, error)
	Provenance() provenance.Block
}

// Vectors holds the chunk rows. Replace swaps one document's rows whole;
// Grant rewrites only their access and what the store derives from their
// text, from doc, keeping each vector. Replace may hold rows back to write many
// documents at once; Flush writes what it holds, and Sync calls it last.
type Vectors interface {
	Held(ctx context.Context) (map[string]Held, error)
	Replace(ctx context.Context, doc Indexable, hash string, chunks []Chunk, made provenance.Block) error
	Grant(ctx context.Context, doc Indexable) error
	Remove(ctx context.Context, locator string) error
	Flush(ctx context.Context) error
}

// SemanticIndex keeps Vectors in step with the corpus a pass projected.
type SemanticIndex struct {
	vectors  Vectors
	embedder Embedder
	limit    int
}

// NewSemanticIndex embeds domain.Chunks' passages, at domain.ChunkLimit.
func NewSemanticIndex(vectors Vectors, embedder Embedder) *SemanticIndex {
	return &SemanticIndex{vectors: vectors, embedder: embedder, limit: domain.ChunkLimit}
}

// Within embeds the passages domain.ChunksWithin cuts at limit bytes, for a
// store whose passages are shorter than ChunkLimit's: Replace's ordinals are
// then that cut's, which the store recuts its text by.
func (s *SemanticIndex) Within(limit int) *SemanticIndex {
	s.limit = limit
	return s
}

// Synced counts what one Sync did to each document.
type Synced struct {
	Embedded, Unchanged, Regranted, Removed int
}

// Sync embeds only the documents whose markdown is new or changed since their
// rows were written, re-embedding a changed one whole; one whose access alone
// changed, or whose rows are of an older shape, is regranted without a model call, and one the corpus no longer
// holds is removed. The first failure stops the pass, so the next resumes
// from what this one left; what was embedded before it is still flushed.
func (s *SemanticIndex) Sync(ctx context.Context, docs []Indexable) (synced Synced, err error) {
	defer func() {
		if flushed := s.vectors.Flush(ctx); flushed != nil {
			err = errors.Join(err, fmt.Errorf("semantic index: flush: %w", flushed))
		}
	}()
	held, err := s.vectors.Held(ctx)
	if err != nil {
		return synced, fmt.Errorf("semantic index: read held rows: %w", err)
	}
	seen := make(map[string]bool, len(docs))
	for _, doc := range docs {
		if seen[doc.Locator] {
			continue
		}
		seen[doc.Locator] = true
		if err := s.put(ctx, held, doc, &synced); err != nil {
			return synced, err
		}
	}
	for locator := range held {
		if !seen[locator] {
			if err := s.vectors.Remove(ctx, locator); err != nil {
				return synced, fmt.Errorf("semantic index: remove %s: %w", locator, err)
			}
			synced.Removed++
		}
	}
	return synced, nil
}

// Upsert writes docs as Sync does, embedding only a new or changed one and
// regranting one whose access alone changed, and removes nothing: what the
// corpus no longer holds is removed by locator (Vectors.Remove).
func (s *SemanticIndex) Upsert(ctx context.Context, docs []Indexable) (synced Synced, err error) {
	defer func() {
		if flushed := s.vectors.Flush(ctx); flushed != nil {
			err = errors.Join(err, fmt.Errorf("semantic index: flush: %w", flushed))
		}
	}()
	held, err := s.vectors.Held(ctx)
	if err != nil {
		return synced, fmt.Errorf("semantic index: read held rows: %w", err)
	}
	for _, doc := range docs {
		if err := s.put(ctx, held, doc, &synced); err != nil {
			return synced, err
		}
	}
	return synced, nil
}

func (s *SemanticIndex) put(ctx context.Context, held map[string]Held, doc Indexable, synced *Synced) error {
	hash := contenthash.String(doc.Markdown)
	last, ok := held[doc.Locator]
	switch {
	case ok && last.Hash == hash && !last.Reshape && sameAccess(last.Access, doc.Access):
		synced.Unchanged++
	case ok && last.Hash == hash:
		if err := s.vectors.Grant(ctx, doc); err != nil {
			return fmt.Errorf("semantic index: regrant %s: %w", doc.Locator, err)
		}
		synced.Regranted++
	default:
		if err := s.embed(ctx, doc, hash); err != nil {
			return err
		}
		synced.Embedded++
	}
	return nil
}

func (s *SemanticIndex) embed(ctx context.Context, doc Indexable, hash string) error {
	passages := domain.ChunksWithin(doc.Markdown, s.limit)
	var chunks []Chunk
	if len(passages) > 0 {
		vectors, err := s.embedder.Embed(ctx, passages)
		if err != nil {
			return fmt.Errorf("semantic index: embed %s: %w", doc.Locator, err)
		}
		if len(vectors) != len(passages) {
			return fmt.Errorf("semantic index: embed %s: %d vectors for %d passages", doc.Locator, len(vectors), len(passages))
		}
		for i, vector := range vectors {
			chunks = append(chunks, Chunk{Ordinal: i, Embedding: vector})
		}
	}
	made := s.embedder.Provenance().Stamped()
	made.Claim = provenance.Inferred
	made.Inputs = []string{hash}
	if err := s.vectors.Replace(ctx, doc, hash, chunks, made); err != nil {
		return fmt.Errorf("semantic index: write %s: %w", doc.Locator, err)
	}
	return nil
}

func sameAccess(a, b Access) bool {
	return a.Public == b.Public && slices.Equal(sorted(a.Readers), sorted(b.Readers))
}

func sorted(readers []string) []string {
	out := slices.Clone(readers)
	slices.Sort(out)
	return slices.Compact(out)
}
