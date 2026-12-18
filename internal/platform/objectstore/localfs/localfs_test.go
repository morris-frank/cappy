package localfs_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

func TestLocalHonoursTheContract(t *testing.T) {
	objectstoretest.Contract(t, func(t *testing.T) objectstore.Store {
		return localfs.New(t.TempDir())
	})
}

// A key is a path under the root and the directories it implies are the store's
// to create. Requiring a caller to make them first would put the layout in two
// places.
func TestAKeyWithSlashesBecomesDirectories(t *testing.T) {
	root := t.TempDir()
	store := localfs.New(root)

	if err := store.Create(context.Background(), "meetings/store/abc.meeting.json", strings.NewReader("doc")); err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}

	if _, err := os.Stat(filepath.Join(root, "meetings", "store", "abc.meeting.json")); err != nil {
		t.Errorf("stat: %v, want the key to be a path under the root", err)
	}
}

// The whole point of a root is that nothing escapes it. A key is data — it comes
// from a locator, and a locator comes from a tenant.
func TestAKeyCannotEscapeTheRoot(t *testing.T) {
	root := t.TempDir()
	store := localfs.New(filepath.Join(root, "inside"))

	for _, key := range []string{"../outside", "a/../../outside", "/etc/passwd"} {
		err := store.Create(context.Background(), key, strings.NewReader("escaped"))
		if err == nil {
			t.Errorf("Create(%q) error = nil, want a refusal", key)
		}
		if _, statErr := os.Stat(filepath.Join(root, "outside")); statErr == nil {
			t.Fatalf("Create(%q) wrote outside the root", key)
		}
	}
}

// The filesystem has no generation of its own, so this backend derives one from
// the bytes. That has a consequence GCS does not: rewriting identical bytes
// leaves the generation where it was. It is stated here because it is a real
// difference between the backends, and because a caller relying on the
// generation to detect "somebody wrote something" rather than "somebody changed
// something" would be wrong on this one.
func TestIdenticalBytesKeepTheirGeneration(t *testing.T) {
	store := localfs.New(t.TempDir())

	if err := store.Create(context.Background(), "watermark", strings.NewReader("same")); err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}
	before := get(t, store, "watermark").Generation

	if err := store.Replace(context.Background(), "watermark", []byte("same"), before); err != nil {
		t.Fatalf("Replace() error = %v, want nil", err)
	}
	if after := get(t, store, "watermark").Generation; after != before {
		t.Errorf("Generation moved from %q to %q for identical bytes", before, after)
	}
}

// A create that fails halfway must leave no name behind: the store's captures
// are immutable, so a truncated one would be permanent.
func TestAFailedCreateLeavesNothing(t *testing.T) {
	root := t.TempDir()
	store := localfs.New(root)

	if err := store.Create(context.Background(), "truncated", failingReader{}); err == nil {
		t.Fatal("Create() error = nil, want the body's failure")
	}
	if _, err := store.Get(context.Background(), "truncated"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Get() error = %v, want ErrNotFound", err)
	}
}

func get(t *testing.T, store objectstore.Store, key string) objectstore.Object {
	t.Helper()

	got, err := store.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("Get(%q) error = %v, want nil", key, err)
	}
	return got
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("truncated download") }

// Open streams what Create wrote, and an absent key is ErrNotFound, as Get's is.
func TestOpenStreamsWhatWasCreated(t *testing.T) {
	store := localfs.New(t.TempDir())
	if err := store.Create(t.Context(), "intake/a/recording.mp4", strings.NewReader("recorded")); err != nil {
		t.Fatal(err)
	}
	body, err := store.Open(t.Context(), "intake/a/recording.mp4")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer func() { _ = body.Close() }()
	if read, err := io.ReadAll(body); err != nil || string(read) != "recorded" {
		t.Errorf("Open() read %q, %v; want %q", read, err, "recorded")
	}
	if _, err := store.Open(t.Context(), "absent"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Open(absent) error = %v, want ErrNotFound", err)
	}
}
