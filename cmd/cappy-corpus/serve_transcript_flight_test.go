package main

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// slowListing counts the meetings projections built through it, each held
// open a while so overlapping callers overlap it.
type slowListing struct {
	objectstore.Store
	builds atomic.Int32
}

func (s *slowListing) List(ctx context.Context, prefix string) ([]string, error) {
	if strings.HasPrefix(prefix, "meetings/store/") {
		s.builds.Add(1)
		time.Sleep(100 * time.Millisecond)
	}
	return s.Store.List(ctx, prefix)
}

// Overlapping filings share one meetings projection build: on 2026-11-24
// thirteen built one each and ran serve out of memory.
func TestOverlappingTranscriptFilingsBuildOneProjection(t *testing.T) {
	store := &slowListing{Store: localfs.New(t.TempDir())}
	p := pageTranscripts{intake: newTranscriptIntake(store), projections: &projectionFlight{}}
	ctx := corpusapp.WithReader(t.Context(), "ada@acme.example")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := p.attended(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := store.builds.Load(); got != 1 {
		t.Errorf("%d projections built for 8 overlapping filings, want 1", got)
	}
	// Nothing outlives the build: a later filing builds afresh.
	if _, err := p.attended(ctx); err != nil {
		t.Fatal(err)
	}
	if got := store.builds.Load(); got != 2 {
		t.Errorf("%d projections built after a later filing, want 2", got)
	}
}
