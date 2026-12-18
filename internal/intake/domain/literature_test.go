package domain_test

import (
	"testing"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

func TestPaperOfFullTextInvertsFullTextLocator(t *testing.T) {
	const paper = "literature/doi/10.1/a"
	if got, ok := domain.PaperOfFullText(domain.FullTextLocator(paper)); !ok || got != paper {
		t.Fatalf("PaperOfFullText = %q, %v", got, ok)
	}
	for _, locator := range []string{paper, "/fulltext", "literature/doi/10.1/fulltext-x"} {
		if _, ok := domain.PaperOfFullText(locator); ok {
			t.Errorf("%q named a paper's full text", locator)
		}
	}
}
