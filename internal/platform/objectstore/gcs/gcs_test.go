package gcs_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs/gcstest"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

// The whole point of the store is that it behaves like the one the rest of
// cappy is written against, so it is put through the same cases the in-memory
// implementation is.
func TestGCSHonoursTheContract(t *testing.T) {
	objectstoretest.Contract(t, func(t *testing.T) objectstore.Store {
		return newStore(t, gcstest.NewBucket(t, "fixture-bucket"))
	})
}

// A prefix is how one bucket holds more than one cappy. It belongs in the key
// the bucket sees and nowhere else — a caller asks for the key it wrote.
func TestThePrefixIsAppliedToTheBucketAndNotToTheCaller(t *testing.T) {
	bucket := gcstest.NewBucket(t, "fixture-bucket")
	store := newStore(t, bucket, gcs.WithPrefix("mario/"))

	if err := store.Create(context.Background(), "meetings.watermark", strings.NewReader("first")); err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}

	if _, ok := bucket.Object("mario/meetings.watermark"); !ok {
		t.Errorf("the bucket holds %v, want the key under the prefix", bucket.Keys())
	}
	got, err := store.Get(context.Background(), "meetings.watermark")
	if err != nil {
		t.Fatalf("Get() error = %v, want nil", err)
	}
	if string(got.Data) != "first" {
		t.Errorf("Data = %q, want %q", got.Data, "first")
	}
}

// cappy's keys have slashes in them, and a GCS object name is one path segment:
// an unescaped slash addresses a different object than the one that was
// written, so the write succeeds and the read 404s.
func TestAKeyWithSlashesAddressesOneObject(t *testing.T) {
	bucket := gcstest.NewBucket(t, "fixture-bucket")
	store := newStore(t, bucket)

	if err := store.Create(context.Background(), "meetings/store/abc.meeting.json", strings.NewReader("doc")); err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}

	got, err := store.Get(context.Background(), "meetings/store/abc.meeting.json")
	if err != nil {
		t.Fatalf("Get() error = %v, want nil: the key did not round-trip", err)
	}
	if string(got.Data) != "doc" {
		t.Errorf("Data = %q, want %q", got.Data, "doc")
	}
}

// GCS answers 412 both for "somebody else moved it" and for "it is not there",
// but the contract distinguishes them and callers branch on the difference.
func TestReplacingAVanishedObjectIsNotFoundRatherThanStale(t *testing.T) {
	store := newStore(t, gcstest.NewBucket(t, "fixture-bucket"))

	err := store.Replace(context.Background(), "gone", []byte("mine"), objectstore.Generation("7"))
	if !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Replace() error = %v, want ErrNotFound", err)
	}
}

// The convention every adapter that leaves the process inherits.
func TestTheStoreDoesNotUseTheDefaultHTTPClient(t *testing.T) {
	if newStore(t, gcstest.NewBucket(t, "fixture-bucket")).HTTPClient() == http.DefaultClient {
		t.Error("the store holds http.DefaultClient")
	}
}

// Nothing in the bucket is readable without one, so a token source that cannot
// answer must fail the operation rather than let it go out unauthenticated and
// come back as a confusing 401.
func TestAFailingTokenSourceFailsTheOperation(t *testing.T) {
	store := newStore(t, gcstest.NewBucket(t, "fixture-bucket"), gcs.WithTokenSource(brokenTokens{}))

	err := store.Create(context.Background(), "any", strings.NewReader("body"))
	if err == nil || !strings.Contains(err.Error(), "no metadata server") {
		t.Errorf("Create() error = %v, want the token source's failure", err)
	}
}

func TestTheTokenIsSentOnEveryRequest(t *testing.T) {
	bucket := gcstest.NewBucket(t, "fixture-bucket")
	store := newStore(t, bucket, gcs.WithTokenSource(staticTokens("fixture-token")))

	if err := store.Create(context.Background(), "one", strings.NewReader("body")); err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}
	if _, err := store.Get(context.Background(), "one"); err != nil {
		t.Fatalf("Get() error = %v, want nil", err)
	}

	for _, seen := range bucket.Authorizations() {
		if seen != "Bearer fixture-token" {
			t.Errorf("Authorization = %q, want the token source's token", seen)
		}
	}
	if len(bucket.Authorizations()) != 2 {
		t.Errorf("saw %d requests, want the create and the get", len(bucket.Authorizations()))
	}
}

func newStore(t *testing.T, b *gcstest.Bucket, opts ...gcs.Option) *gcs.Store {
	t.Helper()

	return gcs.New("fixture-bucket", append([]gcs.Option{gcs.WithBaseURL(b.URL)}, opts...)...)
}

type staticTokens string

func (s staticTokens) Token(context.Context) (string, error) { return string(s), nil }

type brokenTokens struct{}

func (brokenTokens) Token(context.Context) (string, error) {
	return "", errors.New("gcs: no metadata server")
}
