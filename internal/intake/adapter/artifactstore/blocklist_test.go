package artifactstore_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// Every source stores through Put, so a blocked one is refused there however
// it was fetched, and a purge takes what is kept beside the capture with it.
func TestABlockedSourceIsNeverStoredAndAPurgeTakesWhatIsBesideIt(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := artifactstore.New(localfs.New(root), []byte("pepper"))
	held, err := store.Put(ctx, request("WEBVTT"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, held.Key+".proposal.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Block(ctx, request("").Source); err != nil {
		t.Fatal(err)
	}
	fresh := artifactstore.New(localfs.New(root), []byte("pepper"))
	if _, err := fresh.Put(ctx, request("WEBVTT\n\nchanged")); !errors.Is(err, artifactstore.ErrBlocked) {
		t.Fatalf("Put of a blocked source = %v, want ErrBlocked", err)
	}
	if err := fresh.Purge(ctx, held.Key); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(root, "intake", "teams", "*"))
	if len(left) != 0 {
		t.Errorf("left after purge: %v", left)
	}
	if _, err := artifactstore.New(localfs.New(root), nil).Put(ctx, request("x")); !errors.Is(err, domain.ErrNoPepper) {
		t.Errorf("Put with entries and no pepper = %v, want ErrNoPepper", err)
	}
}
