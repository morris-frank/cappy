package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// Semantic is the semantic index, read for the reader the context carries as
// Corpus is, through a filter the index applies itself.
type Semantic interface {
	// Semantic answers the passages nearest query the context may read,
	// within within, nearest first, or a NotConsulted where the index was
	// not asked. An index that can apply within only beside the reader's
	// filter, never in its place, applies it; one that cannot ignores it,
	// since the page's own rule narrows what comes back either way.
	Semantic(ctx context.Context, query string, within Narrowing) ([]Passage, error)
}

// Narrowing is a search's filter as an index applies it: no fewer documents
// than the page's own rule keeps (filter.narrowing), so the index spends its
// cap on the reader's narrowing and the page, judging after, drops what the
// index could not. Each NarrowSet and each date bound is ANDed.
type Narrowing struct {
	Sets []NarrowSet
	// After and Before are days, YYYY-MM-DD, "" none: on or after After,
	// before Before. A document of no day the index knows passes either.
	After, Before string
}

// NarrowSet keeps the documents whose Field is one of Values, or with
// Negated those whose Field is none of them; an empty Values keeps none.
type NarrowSet struct {
	Field   string
	Values  []string
	Negated bool
}

// The fields a NarrowSet names: a document's locator, and its source as
// Entry.Source holds it.
const (
	NarrowLocator = "locator"
	NarrowSource  = "source"
)

// NotConsulted is an index not asked, the semantic index or the corpus
// index — unconfigured, ungranted, not answering, or never written — which
// an answer says in Reason and never as no passages or no hits.
type NotConsulted struct{ Reason string }

func (n NotConsulted) Error() string { return "the index was not consulted: " + n.Reason }

// Passage is one semantic hit: the document a fetch takes by its locator, the
// passage that came near, and its provenance — an inferred claim naming the
// embedding model, which a reader weighs as a model's reading, not a match.
type Passage struct {
	Source     string           `json:"source"`
	Title      string           `json:"title"`
	Locator    string           `json:"locator"`
	Passage    string           `json:"passage"`
	Distance   float64          `json:"distance"`
	Provenance provenance.Block `json:"provenance"`
}

// SemanticResult is document-search-semantic's payload. Hits is absent, and
// never empty, where Consulted is false.
type SemanticResult struct {
	SchemaVersion int       `json:"schemaVersion"`
	Scope         string    `json:"scope"`
	Query         string    `json:"query"`
	Consulted     bool      `json:"consulted"`
	Reason        string    `json:"reason,omitempty"`
	Hits          []Passage `json:"hits,omitzero"`
}

// WithSemantic answers document-search-semantic from semantic; without it
// the row answers not consulted.
func (a *Answers) WithSemantic(semantic Semantic) *Answers {
	a.semantic = semantic
	return a
}

// Semantic answers document-search-semantic, narrowed by nothing.
func (a *Answers) Semantic(ctx context.Context, query string) (console.Result, error) {
	return a.semanticWithin(ctx, query, Narrowing{})
}

// semanticWithin is Semantic within within, so the page and the row cannot
// disagree about an index not consulted.
func (a *Answers) semanticWithin(ctx context.Context, query string, within Narrowing) (console.Result, error) {
	if strings.TrimSpace(query) == "" {
		return console.Result{}, ErrInvalidArgument
	}
	result := SemanticResult{SchemaVersion: resultVersion, Scope: scopeOf(ctx), Query: query}
	var hits []Passage
	var err error
	if a.semantic == nil {
		err = NotConsulted{Reason: "this listener has no semantic index"}
	} else {
		hits, err = a.semantic.Semantic(ctx, query, within)
	}
	var notConsulted NotConsulted
	switch {
	case errors.As(err, &notConsulted):
		result.Reason = notConsulted.Reason
		return console.Result{Operation: "document-search-semantic", Status: console.StatusOK, Summary: notConsulted.Error(), Data: result}, nil
	case err != nil:
		return console.Result{}, fmt.Errorf("search the semantic index: %w", err)
	}
	result.Consulted, result.Hits = true, hits
	if result.Hits == nil {
		// Consulted and empty is an empty list, never the absence above.
		result.Hits = []Passage{}
	}
	return console.Result{
		Operation: "document-search-semantic",
		Status:    console.StatusOK,
		Summary:   fmt.Sprintf("%d passages in %s", len(hits), result.Scope),
		Data:      result,
	}, nil
}
