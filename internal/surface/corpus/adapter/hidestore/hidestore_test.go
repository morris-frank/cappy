package hidestore_test

import (
	"context"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/surface/corpus/adapter/hidestore"
)

// A hide is its reader's alone, however their address is spelled, and
// hiding twice is still one hidden item.
func TestHidesAreEachReadersOwn(t *testing.T) {
	ctx := context.Background()
	store := hidestore.New(localfs.New(t.TempDir()))
	at := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	for _, h := range []hidestore.Hide{
		{Reader: "Ada@Acme.example", Locator: "sha256:aa", RecordedAt: at},
		{Reader: "ada@acme.example", Locator: "sha256:aa", RecordedAt: at.Add(time.Minute)},
		{Reader: "bob@acme.example", Locator: "sha256:bb", RecordedAt: at},
	} {
		if err := store.Put(ctx, h); err != nil {
			t.Fatalf("Put(%+v) = %v", h, err)
		}
	}
	hidden, err := store.Hidden(ctx, " ada@acme.example")
	if err != nil || len(hidden) != 1 || !hidden["sha256:aa"] {
		t.Errorf("ada's hidden = %v, %v; want sha256:aa alone", hidden, err)
	}
	if err := store.Put(ctx, hidestore.Hide{Reader: " ", Locator: "sha256:aa"}); err == nil {
		t.Error("a hide naming nobody was recorded")
	}
}
