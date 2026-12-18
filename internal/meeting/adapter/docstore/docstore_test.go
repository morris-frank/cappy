package docstore_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

func TestPutNamesADocumentForItsOwnHash(t *testing.T) {
	root := t.TempDir()

	result, err := docstore.New(localfs.New(root)).Put(context.Background(), []byte(`{"schemaVersion":1}`))
	if err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}
	if !result.Created {
		t.Error("Created = false, want true on a first write")
	}
	if !strings.HasPrefix(result.Hash, "sha256:") {
		t.Errorf("Hash = %q, want an algorithm-prefixed digest", result.Hash)
	}

	// The bare hex, under <root>/meetings/store.
	want := filepath.Join(root, "meetings", "store", strings.TrimPrefix(result.Hash, "sha256:")+".meeting.json")
	if result.Path != want {
		t.Errorf("Path = %q, want %q", result.Path, want)
	}
	stored, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("read stored document: %v", err)
	}
	if string(stored) != `{"schemaVersion":1}` {
		t.Errorf("stored = %q, want the document verbatim", stored)
	}
}

// Re-assembling an unchanged meeting produces the same bytes, which land on the
// same name. That is a success with nothing to do, not a conflict — and it is
// what makes a second run of `cappy-corpus meetings` write nothing.
func TestPuttingTheSameDocumentTwiceCreatesItOnce(t *testing.T) {
	store := docstore.New(localfs.New(t.TempDir()))
	document := []byte(`{"schemaVersion":1,"title":"Weekly standup"}`)

	first, err := store.Put(context.Background(), document)
	if err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}
	second, err := store.Put(context.Background(), document)
	if err != nil {
		t.Fatalf("second Put() error = %v, want nil: identical bytes are the same object", err)
	}

	if second.Created {
		t.Error("Created = true on the second write, want false")
	}
	if second.Path != first.Path || second.Hash != first.Hash {
		t.Errorf("second = %+v, want the same address as %+v", second, first)
	}
}

func TestDifferentDocumentsGetDifferentAddresses(t *testing.T) {
	store := docstore.New(localfs.New(t.TempDir()))

	first, err := store.Put(context.Background(), []byte(`{"title":"Weekly standup"}`))
	if err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}
	second, err := store.Put(context.Background(), []byte(`{"title":"Trial review"}`))
	if err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}

	if second.Path == first.Path {
		t.Errorf("two meetings share the path %q; one of them was lost", first.Path)
	}
}

func TestListNamesEveryStoredDocument(t *testing.T) {
	store := docstore.New(localfs.New(t.TempDir()))

	first, err := store.Put(context.Background(), []byte(`{"schemaVersion":2,"title":"Weekly standup"}`))
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	second, err := store.Put(context.Background(), []byte(`{"schemaVersion":2,"title":"Trial review"}`))
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	hashes, err := store.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(hashes) != 2 {
		t.Fatalf("List() = %v, want both documents", hashes)
	}
	for _, want := range []string{first.Hash, second.Hash} {
		if !slices.Contains(hashes, want) {
			t.Errorf("List() = %v, want it to name %s", hashes, want)
		}
	}
}

// A store nothing has written to is an ordinary state and not an error: the
// first `cappy-corpus corpus rebuild` on a new machine indexes nothing.
func TestListOfAnEmptyStoreIsEmpty(t *testing.T) {
	hashes, err := docstore.New(localfs.New(t.TempDir())).List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v, want an empty list", err)
	}
	if len(hashes) != 0 {
		t.Errorf("List() = %v, want nothing", hashes)
	}
}

func TestReadReturnsTheDocumentItWasGiven(t *testing.T) {
	store := docstore.New(localfs.New(t.TempDir()))
	document := []byte(`{"schemaVersion":2,"title":"Weekly standup"}`)

	stored, err := store.Put(context.Background(), document)
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	read, err := store.Read(context.Background(), stored.Hash)
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if string(read) != string(document) {
		t.Errorf("Read() = %q, want the document verbatim", read)
	}
}

// The name is derived from the content and nothing else, so the two disagreeing
// means one of them is wrong. A reader that trusted the name would index the
// record under an identity it does not have.
func TestReadRefusesADocumentThatIsNotItsName(t *testing.T) {
	root := t.TempDir()
	store := docstore.New(localfs.New(root))

	stored, err := store.Put(context.Background(), []byte(`{"schemaVersion":2}`))
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if err := os.WriteFile(stored.Path, []byte(`{"schemaVersion":2,"title":"edited by hand"}`), 0o600); err != nil {
		t.Fatalf("overwrite stored document: %v", err)
	}

	if _, err := store.Read(context.Background(), stored.Hash); err == nil {
		t.Error("Read() error = nil, want the hash mismatch reported")
	}
}

func TestReadOfAMissingDocumentSaysSo(t *testing.T) {
	store := docstore.New(localfs.New(t.TempDir()))

	_, err := store.Read(context.Background(), "sha256:"+strings.Repeat("ab", 32))
	if !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Read() error = %v, want ErrNotFound", err)
	}
}

func TestStoredNamesWherePutKeepsADocumentAndNothingBeside(t *testing.T) {
	root := t.TempDir()
	result, err := docstore.New(localfs.New(root)).Put(context.Background(), []byte(`{"schemaVersion":1}`))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := localfs.New(root).List(context.Background(), "")
	if err != nil || len(keys) != 1 {
		t.Fatalf("Put left %v (%v), want one key", keys, err)
	}
	if !docstore.Stored(keys[0]) {
		t.Errorf("Stored(%q) = false for the document %s", keys[0], result.Hash)
	}
	for _, key := range []string{"meetings/index.jsonl", "meetings/overrides/a.json", "meetings/store/notes.md", "meetings/store/old/a.meeting.json"} {
		if docstore.Stored(key) {
			t.Errorf("Stored(%q) = true, want only a document", key)
		}
	}
}
