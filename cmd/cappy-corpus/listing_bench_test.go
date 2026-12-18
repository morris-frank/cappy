package main

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// listingRoutes are the page's routes a reader lists the corpus by.
var listingRoutes = []string{"/", "/meetings", "/inbox", "/feeds", "/literature", "/library"}

// BenchmarkListingPages is each listing route's server time over a corpus of
// 20,000 entries as ada and as a corpus admin, warm, each read of the data
// store paying a bucket's 20 ms: steptrace's ms at the median, as
// the deployment logs it.
func BenchmarkListingPages(b *testing.B) {
	rig := newListingRig(b, 20_000, 40, 20*time.Millisecond)
	for _, reader := range []string{fixtureAda, fixtureAdmin} {
		for _, route := range listingRoutes {
			b.Run(fmt.Sprintf("%s%s", reader[:3], route), func(b *testing.B) {
				rig.get(route, reader) // warm
				var took []float64
				for b.Loop() {
					if rec := rig.get(route, reader); rec.Code != http.StatusOK {
						b.Fatalf("%s as %s: %d", route, reader, rec.Code)
					}
					took = append(took, rig.lastSteps()["total"])
				}
				slices.Sort(took)
				b.ReportMetric(took[len(took)/2], "ms/p50")
				b.ReportMetric(float64(len(rig.get(route, reader).Body.Bytes()))/1024, "KiB")
			})
		}
	}
}

// A warm listing route asks the index nothing and reads nothing from the
// data store: rows are serve's own documents, and its hides, the summary's
// access check, icon index and topics are held until the index reloads. The
// summary itself is read afresh (summaries_test.go), from CAPPY_DATA_DIR
// and not the counted store. A hide recorded is listed away at once.
func TestWarmListingPagesAskNeitherTheIndexNorTheStore(t *testing.T) {
	rig := newListingRig(t, 2_000, 2, 0)
	for _, reader := range fixtureReaders {
		for _, route := range listingRoutes {
			rig.get(route, reader)
			before := rig.store.reads()
			if rec := rig.get(route, reader); rec.Code != http.StatusOK {
				t.Fatalf("%s as %q: %d", route, reader, rec.Code)
			}
			if read := rig.store.reads() - before; read != 0 {
				t.Errorf("%s as %q, warm, read the data store %d times, want none", route, reader, read)
			}
		}
	}
	if asked := rig.tripped.Load(); asked != 0 {
		t.Errorf("the listing routes asked the index %d times, want never", asked)
	}

	entries, err := rig.corpus.List(corpusapp.WithReader(t.Context(), fixtureAda))
	if err != nil {
		t.Fatal(err)
	}
	newest := entries[0].Locator
	if _, err := rig.corpus.Hide(corpusapp.WithReader(t.Context(), fixtureAda), newest); err != nil {
		t.Fatal(err)
	}
	if after, _ := rig.corpus.List(corpusapp.WithReader(t.Context(), fixtureAda)); len(after) == 0 || after[0].Locator == newest {
		t.Errorf("after hiding %s, ada's listing still leads with it", newest)
	}
}
