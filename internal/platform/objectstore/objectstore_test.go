package objectstore_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

func TestMemoryHonoursTheContract(t *testing.T) {
	objectstoretest.Contract(t, func(*testing.T) objectstore.Store {
		return objectstoretest.NewMemory()
	})
}

// The store is what several organizers' captures are written through at once,
// so a create that races another create must still refuse one of them. Run this
// under -race, which mise run check does.
func TestConcurrentCreatesLeaveExactlyOneWinner(t *testing.T) {
	store := objectstoretest.NewMemory()

	var wg sync.WaitGroup
	won := make([]error, 8)
	for i := range won {
		wg.Add(1)
		go func() {
			defer wg.Done()
			won[i] = store.Create(context.Background(), "contended", strings.NewReader("body"))
		}()
	}
	wg.Wait()

	winners := 0
	for _, err := range won {
		switch {
		case err == nil:
			winners++
		case !errors.Is(err, objectstore.ErrExists):
			t.Errorf("Create() error = %v, want nil or ErrExists", err)
		}
	}
	if winners != 1 {
		t.Errorf("%d creates succeeded, want exactly 1", winners)
	}
}

// A body that fails halfway is a truncated download, and cappy's captures are
// immutable: publishing the prefix would make a partial recording permanent.
func TestACreateWhoseBodyFailsWritesNothing(t *testing.T) {
	store := objectstoretest.NewMemory()

	err := store.Create(context.Background(), "truncated", failingReader{})
	if err == nil {
		t.Fatal("Create() error = nil, want the body's failure")
	}
	if _, err := store.Get(context.Background(), "truncated"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Get() error = %v, want ErrNotFound: a failed create left an object behind", err)
	}
}

// Handing a caller the store's own slice would let it edit an object in place,
// which is the one thing an immutable capture must not permit.
func TestGetReturnsBytesTheCallerCannotEdit(t *testing.T) {
	store := objectstoretest.NewMemory()
	if err := store.Create(context.Background(), "notes/one", strings.NewReader("first")); err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}

	got, err := store.Get(context.Background(), "notes/one")
	if err != nil {
		t.Fatalf("Get() error = %v, want nil", err)
	}
	got.Data[0] = 'X'

	again, err := store.Get(context.Background(), "notes/one")
	if err != nil {
		t.Fatalf("Get() error = %v, want nil", err)
	}
	if string(again.Data) != "first" {
		t.Errorf("Data = %q, want %q: the caller edited the store", again.Data, "first")
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
