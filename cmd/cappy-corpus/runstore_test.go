package main

import (
	"os"
	"testing"

	"github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
)

// TestMain points CAPPY_DATA_DIR at a throwaway directory for the whole
// package.
//
// This is a backstop, not the mechanism: tests that read their records call
// clitest.IsolatedStore. It exists because the alternative failure is silent and
// lands outside the repository — without it, a test that records a run and
// never inspects it writes into the developer's real
// ~/.local/share/mario/runs. That happened exactly once, during the run-store
// migration, and left fifty records behind. A backstop that costs one
// function is worth more than remembering.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "cappy-corpus-runstore-backstop")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("CAPPY_DATA_DIR", dir); err != nil {
		panic(err)
	}
	// The same backstop for the model: a test that extracts and never asks about
	// cleaning must not spend a key a developer keeps in ~/.env.
	newCompleter = func(string) llmapp.Completer { return refusingCompleter{} }
	// And for the feeds pass's topic sorting, which asks about every entry.
	newFeedTopicDecider = func(string) llmapp.Decider { return refusingDecider{} }
	// Tests opt into a bucket, pepper and hosted identity themselves.
	for _, key := range []string{envBucket, envBlocklistPepper, envIAPAudience, envIAPWorkforcePool, envEntraTenant, envEntraAudience} {
		if err := os.Unsetenv(key); err != nil {
			panic(err)
		}
	}
	// And for corpus.env: run reads $HOME's, and a developer's keys must
	// not reach a test.
	home, err := os.MkdirTemp("", "cappy-corpus-home-backstop")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("HOME", home); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// refsOfKind is the refs of one kind, each checked to name a file whose bytes
// hash to the ref's own hash: an edge pointing at bytes that are not there, or
// are other bytes, is no edge.
func refsOfKind(t *testing.T, refs []runenvelope.ArtifactRef, kind string) map[string]string {
	t.Helper()

	byHash := map[string]string{}
	for _, ref := range refs {
		if ref.Kind != kind {
			continue
		}
		data, err := os.ReadFile(mirroredPath(t, ref.Location))
		if err != nil {
			t.Errorf("%s ref names %s, which does not read: %v", kind, ref.Location, err)
			continue
		}
		if got := contenthash.String(string(data)); got != ref.ContentHash {
			t.Errorf("%s ref says %s holds %s, but its bytes hash to %s", kind, ref.Location, ref.ContentHash, got)
		}
		byHash[ref.ContentHash] = mirroredPath(t, ref.Location)
	}
	return byHash
}
