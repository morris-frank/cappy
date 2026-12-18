package sharestore_test

import (
	"context"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/surface/corpus/adapter/sharestore"
)

// The latest record for an item stands: a later unshare takes a share back,
// and a share after that restores it.
func TestTheLatestShareRecordStands(t *testing.T) {
	ctx := context.Background()
	store := sharestore.New(localfs.New(t.TempDir()))
	at := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	for _, s := range []sharestore.Share{
		{By: "ada@acme.example", Locator: "claude-code/a", Shared: true, RecordedAt: at},
		{By: "ada@acme.example", Locator: "claude-code/a", Shared: false, RecordedAt: at.Add(time.Minute)},
		{By: "ada@acme.example", Locator: "claude-code/b", Shared: false, RecordedAt: at},
		{By: "ada@acme.example", Locator: "claude-code/b", Shared: true, RecordedAt: at.Add(time.Minute)},
	} {
		if err := store.Put(ctx, s); err != nil {
			t.Fatalf("Put(%+v) = %v", s, err)
		}
	}
	shared, err := store.Shared(ctx)
	if err != nil || len(shared) != 1 || !shared["claude-code/b"] {
		t.Errorf("Shared = %v, %v; want claude-code/b alone", shared, err)
	}
	if err := store.Put(ctx, sharestore.Share{By: " ", Locator: "claude-code/a"}); err == nil {
		t.Error("a share naming nobody was recorded")
	}
}
