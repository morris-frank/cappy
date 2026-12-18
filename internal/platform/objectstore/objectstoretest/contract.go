// Package objectstoretest holds the objectstore contract as a test any
// implementation can be put through.
//
// It lives in its own package rather than in objectstore's test files because
// the point of it is to be run against implementations that live elsewhere: the
// in-memory one here, and the GCS one against an emulator. A contract only one
// implementation is ever checked against is not a contract.
package objectstoretest

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// Contract runs every implementation-independent expectation against the store
// newStore returns. newStore is called once per case and must return an empty
// store, so a case cannot see what an earlier one wrote.
func Contract(t *testing.T, newStore func(t *testing.T) objectstore.Store) {
	t.Helper()

	for _, test := range []struct {
		name string
		run  func(t *testing.T, store objectstore.Store)
	}{
		{"a key that holds nothing is not found", missingIsNotFound},
		{"create then get returns the bytes and a generation", createThenGet},
		{"a second create is refused and changes nothing", duplicateCreate},
		{"replace at the generation read succeeds and moves it", replaceAtGeneration},
		{"replace at a stale generation is refused and changes nothing", staleReplace},
		{"replace of a key that holds nothing is not found", replaceMissing},
		{"every key has its own location, written or not", locations},
		{"list returns the keys under a prefix, sorted", listing},
		{"digests name each key under a prefix with its bytes' digest", digests},
		{"create leaves the body open for the caller to send again", createLeavesTheBodyOpen},
		{"remove takes one key and leaves its neighbours", removeOne},
		{"open streams the bytes from wherever it is sought", openSeeks},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.run(t, newStore(t))
		})
	}
}

// openSeeks pins the stream a range is served from: its size up front, and a
// read after any seek starting exactly there.
func openSeeks(t *testing.T, store objectstore.Store) {
	ctx := context.Background()
	opener := store.(objectstore.Opener)
	if _, err := opener.Open(ctx, "absent"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Open(absent) error = %v, want ErrNotFound", err)
	}
	if err := store.Create(ctx, "media", strings.NewReader("0123456789")); err != nil {
		t.Fatal(err)
	}
	blob, err := opener.Open(ctx, "media")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blob.Close() }()
	if blob.Size != 10 {
		t.Errorf("Size = %d, want 10", blob.Size)
	}
	for _, seek := range []struct {
		offset int64
		whence int
		want   string
	}{
		{0, io.SeekStart, "0123456789"},
		{3, io.SeekStart, "3456789"},
		{-2, io.SeekEnd, "89"},
		{10, io.SeekStart, ""},
	} {
		if _, err := blob.Seek(seek.offset, seek.whence); err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(blob)
		if err != nil || string(got) != seek.want {
			t.Errorf("read after Seek(%d, %d) = %q, %v; want %q", seek.offset, seek.whence, got, err, seek.want)
		}
	}
	if _, err := blob.Seek(4, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	part := make([]byte, 3)
	if _, err := io.ReadFull(blob, part); err != nil || string(part) != "456" {
		t.Errorf("three bytes from 4 = %q, %v; want 456", part, err)
	}
}

// createLeavesTheBodyOpen pins who owns the body.
//
// The caller does, and it has to: a create that is refused because the name is
// taken is answered by sending the same bytes to a different name, which is only
// possible if what they are being read from still works. A backend that closes
// the body breaks that on the second write and nowhere else, which is as quiet
// as a bug gets — a filesystem backend that ignores Close hides it entirely.
func createLeavesTheBodyOpen(t *testing.T, store objectstore.Store) {
	body := &watchedReader{Reader: strings.NewReader("first")}

	if err := store.Create(context.Background(), "one", body); err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}
	if body.closed {
		t.Error("Create closed the body; the caller cannot send those bytes again")
	}
}

// watchedReader reports whether it was closed. It is a ReadCloser on purpose:
// an io.Reader that happens to be closeable — os.File is the one that matters —
// is exactly what a backend can quietly hand to something that closes it.
type watchedReader struct {
	io.Reader
	closed bool
}

func (w *watchedReader) Close() error {
	w.closed = true
	return nil
}

func missingIsNotFound(t *testing.T, store objectstore.Store) {
	if _, err := store.Get(context.Background(), "absent"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Get() error = %v, want ErrNotFound", err)
	}
}

func createThenGet(t *testing.T, store objectstore.Store) {
	create(t, store, "notes/one", "first")

	got := get(t, store, "notes/one")
	if string(got.Data) != "first" {
		t.Errorf("Data = %q, want %q", got.Data, "first")
	}
	// Without one there is nothing to compare-and-swap against, so an
	// implementation that returns the empty string here has not implemented the
	// only operation the caller needs generations for.
	if got.Generation == "" {
		t.Error("Generation is empty; a read object must be replaceable")
	}
}

func duplicateCreate(t *testing.T, store objectstore.Store) {
	create(t, store, "notes/one", "first")

	err := store.Create(context.Background(), "notes/one", strings.NewReader("second"))
	if !errors.Is(err, objectstore.ErrExists) {
		t.Fatalf("Create() error = %v, want ErrExists", err)
	}
	// A refused write that still wrote is the failure this whole contract
	// exists to prevent: cappy's captures are immutable, and the second create
	// is what a retried run does.
	if got := get(t, store, "notes/one"); string(got.Data) != "first" {
		t.Errorf("Data = %q, want the refused create to have left %q", got.Data, "first")
	}
}

func replaceAtGeneration(t *testing.T, store objectstore.Store) {
	create(t, store, "meetings.watermark", "first")
	before := get(t, store, "meetings.watermark")

	if err := store.Replace(context.Background(), "meetings.watermark", []byte("second"), before.Generation); err != nil {
		t.Fatalf("Replace() error = %v, want nil", err)
	}

	after := get(t, store, "meetings.watermark")
	if string(after.Data) != "second" {
		t.Errorf("Data = %q, want %q", after.Data, "second")
	}
	// A generation that survives a write cannot detect the next race.
	if after.Generation == before.Generation {
		t.Errorf("Generation is still %q after a replace", after.Generation)
	}
}

func staleReplace(t *testing.T, store objectstore.Store) {
	create(t, store, "meetings.watermark", "first")
	stale := get(t, store, "meetings.watermark").Generation

	// Somebody else's run, between this caller's read and its write.
	if err := store.Replace(context.Background(), "meetings.watermark", []byte("theirs"), stale); err != nil {
		t.Fatalf("Replace() error = %v, want nil", err)
	}

	err := store.Replace(context.Background(), "meetings.watermark", []byte("mine"), stale)
	if !errors.Is(err, objectstore.ErrStale) {
		t.Fatalf("Replace() error = %v, want ErrStale", err)
	}
	if got := get(t, store, "meetings.watermark"); string(got.Data) != "theirs" {
		t.Errorf("Data = %q, want the loser of the race to have left %q", got.Data, "theirs")
	}
}

func replaceMissing(t *testing.T, store objectstore.Store) {
	// A real generation, minted by this backend, for a different object. A
	// generation is opaque but not arbitrary: handing a backend a string it
	// never issued tests the backend's parser rather than its preconditions,
	// and every backend is entitled to its own format.
	create(t, store, "elsewhere", "first")
	elsewhere := get(t, store, "elsewhere").Generation

	err := store.Replace(context.Background(), "absent", []byte("mine"), elsewhere)
	if !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Replace() error = %v, want ErrNotFound", err)
	}
}

// A location is recorded in a sidecar and read back by a human much later, so
// it has to exist before the object does — the caller building the record has
// not written the bytes yet — and it has to tell two keys apart.
func locations(t *testing.T, store objectstore.Store) {
	unwritten := store.Location("meetings/store/abc.meeting.json")
	if unwritten == "" {
		t.Error("Location() is empty for a key that holds nothing")
	}
	if other := store.Location("meetings/store/def.meeting.json"); other == unwritten {
		t.Errorf("two keys share the location %q", unwritten)
	}

	create(t, store, "meetings/store/abc.meeting.json", "doc")
	if after := store.Location("meetings/store/abc.meeting.json"); after != unwritten {
		t.Errorf("Location() changed from %q to %q once the object existed", unwritten, after)
	}
}

// The run log asks "what has cappy done", which is the one question it cannot
// answer from keys it already knows.
func listing(t *testing.T, store objectstore.Store) {
	create(t, store, "runs/b.run.json", "second")
	create(t, store, "runs/a.run.json", "first")
	create(t, store, "meetings/store/abc.meeting.json", "elsewhere")

	got, err := store.List(context.Background(), "runs/")
	if err != nil {
		t.Fatalf("List() error = %v, want nil", err)
	}
	// Sorted, because a run id sorts into creation order and the caller relies
	// on that rather than sorting again.
	want := []string{"runs/a.run.json", "runs/b.run.json"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("List() = %v, want %v", got, want)
	}

	// Nothing written under a prefix is an ordinary answer, not a failure: it is
	// what every store says before the first run.
	empty, err := store.List(context.Background(), "nothing/")
	if err != nil {
		t.Errorf("List() error = %v, want nil for a prefix that matches nothing", err)
	}
	if len(empty) != 0 {
		t.Errorf("List() = %v, want nothing", empty)
	}
}

// removeOne pins the one deletion the store offers: the key is gone, a second
// removal is not found, and nothing else moved.
func digests(t *testing.T, store objectstore.Store) {
	create(t, store, "notes/a.md", "first")
	create(t, store, "notes/b.md", "second")
	create(t, store, "other/c.md", "third")
	got, err := store.Digests(context.Background(), "notes/")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]objectstore.Digest{
		"notes/a.md": objectstore.DigestOf([]byte("first")),
		"notes/b.md": objectstore.DigestOf([]byte("second")),
	}
	if len(got) != len(want) || got["notes/a.md"] != want["notes/a.md"] || got["notes/b.md"] != want["notes/b.md"] {
		t.Errorf("Digests(notes/) = %v, want %v", got, want)
	}
}

func removeOne(t *testing.T, store objectstore.Store) {
	remover, ok := store.(objectstore.Remover)
	if !ok {
		t.Fatalf("%T does not implement objectstore.Remover", store)
	}
	create(t, store, "intake/onedrive/twin", "bytes")
	create(t, store, "intake/teams/held", "bytes")

	if err := remover.Remove(context.Background(), "intake/onedrive/twin"); err != nil {
		t.Fatalf("Remove() error = %v, want nil", err)
	}
	if _, err := store.Get(context.Background(), "intake/onedrive/twin"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Get() after Remove error = %v, want ErrNotFound", err)
	}
	if err := remover.Remove(context.Background(), "intake/onedrive/twin"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("second Remove() error = %v, want ErrNotFound", err)
	}
	if got := get(t, store, "intake/teams/held"); string(got.Data) != "bytes" {
		t.Errorf("neighbour holds %q, want it untouched", got.Data)
	}
}

func create(t *testing.T, store objectstore.Store, key, data string) {
	t.Helper()

	if err := store.Create(context.Background(), key, strings.NewReader(data)); err != nil {
		t.Fatalf("Create(%q) error = %v, want nil", key, err)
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
