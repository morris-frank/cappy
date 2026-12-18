package main

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// The worker's pages link the corpus only at the origin its build was
// stamped with; unstamped, it is left unlinked rather than guessed at.
func TestTheWorkersNavLinksTheCorpusOnlyAtItsStampedOrigin(t *testing.T) {
	stamped := corpusOrigin
	t.Cleanup(func() { corpusOrigin = stamped })
	for origin, want := range map[string]web.Nav{
		"https://corpus.example.com": {Corpus: "https://corpus.example.com/"},
		"":                           {},
		"corpus.example.com":         {},
	} {
		corpusOrigin = origin
		if got := workerNav(); got != want {
			t.Errorf("stamped %q, the worker's nav is %+v, want %+v", origin, got, want)
		}
	}
}
