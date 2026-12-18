package app_test

import (
	"context"
	"errors"
	"testing"

	"github.com/morris-frank/cappy/internal/meeting/app"
)

// A document cappy wrote and cannot read back is reported rather than dropped:
// a reader browsing a corpus with a hole in
// it is entitled to be told there is one.
func TestAnUnreadableDocumentIsNamedRatherThanSkipped(t *testing.T) {
	documents := newDocuments()
	storedDocument(t, documents, assembled(t, capture(hex64("aa"))))
	broken := documents.put([]byte("{not json"))

	projection, err := app.NewProjector(documents, noOverrides{}).Project(context.Background())
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}

	if len(projection.Rows) != 1 {
		t.Errorf("rows = %d, want the one readable document", len(projection.Rows))
	}
	if len(projection.Unreadable) != 1 || projection.Unreadable[0].Hash != broken {
		t.Errorf("Unreadable = %+v, want the broken document named", projection.Unreadable)
	}
}

// A store that will not answer is the store failing, and the pass stops: a
// projection missing meetings for a reason that has nothing to do with them is
// worse than no projection at all.
func TestAStoreThatWillNotReadStopsThePass(t *testing.T) {
	documents := newDocuments()
	storedDocument(t, documents, assembled(t, capture(hex64("aa"))))
	documents.readErr = errors.New("bucket unreachable")

	if _, err := app.NewProjector(documents, noOverrides{}).Project(context.Background()); err == nil {
		t.Fatal("Project() error = nil on a store that could not be read")
	}
}
