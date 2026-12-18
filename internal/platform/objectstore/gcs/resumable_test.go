package gcs_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
)

// session is a fake GCS resumable upload: it accumulates what it is sent, and
// can be told to keep only part of a chunk and fail, which is the case the whole
// mechanism exists for.
type session struct {
	mu       sync.Mutex
	held     []byte
	chunks   int
	statuses int

	// keep, when set, truncates the next chunk to this many bytes and answers
	// 500 — a connection that died mid-chunk.
	keep    int
	tripped bool

	// refuse answers the session request with a failed precondition.
	refuse bool

	// refuseCommit lets the session open and every chunk land, then refuses the
	// one that commits the object — an object that came into existence while
	// these bytes were in flight.
	refuseCommit bool
}

func (s *session) server(t *testing.T) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()

		// Opening the session.
		if r.Method == http.MethodPost {
			if r.URL.Query().Get("uploadType") != "resumable" {
				t.Errorf("uploadType = %q, want resumable", r.URL.Query().Get("uploadType"))
			}
			if s.refuse {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			w.Header().Set("Location", "http://"+r.Host+"/session")
			w.WriteHeader(http.StatusOK)
			return
		}

		span := r.Header.Get("Content-Range")

		// Asking what the session holds.
		if span == "bytes */*" {
			s.statuses++
			if len(s.held) > 0 {
				w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(s.held)-1))
			}
			w.WriteHeader(308)
			return
		}

		body, err := readAll(r)
		if err != nil {
			t.Errorf("read chunk: %v", err)
		}
		s.chunks++

		// A trailing total rather than "*" means this is the commit, which is
		// where GCS re-evaluates the precondition it already checked once.
		if s.refuseCommit && !strings.HasSuffix(span, "/*") {
			w.WriteHeader(http.StatusPreconditionFailed)
			_, _ = w.Write([]byte(
				`{"error":{"message":"At least one of the pre-conditions you specified did not hold."}}`))
			return
		}

		// A connection that died after the server kept part of the chunk.
		if s.keep > 0 && !s.tripped {
			s.tripped = true
			if s.keep > len(body) {
				s.keep = len(body)
			}
			s.held = append(s.held, body[:s.keep]...)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		start, err := rangeStart(span)
		if err != nil {
			t.Errorf("Content-Range %q: %v", span, err)
		}
		if start != len(s.held) {
			t.Errorf("chunk starts at %d, session holds %d — a resend of the wrong bytes", start, len(s.held))
		}
		s.held = append(s.held, body...)

		// A trailing total rather than "*" means this was the last chunk.
		if strings.HasSuffix(span, "/*") {
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(s.held)-1))
			w.WriteHeader(308)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func rangeStart(span string) (int, error) {
	trimmed := strings.TrimPrefix(span, "bytes ")
	first, _, found := strings.Cut(trimmed, "-")
	if !found {
		return 0, errors.New("no dash")
	}
	return strconv.Atoi(first)
}

func readAll(r *http.Request) ([]byte, error) {
	var buf bytes.Buffer
	_, err := buf.ReadFrom(r.Body)
	return buf.Bytes(), err
}

// payload is bigger than one 8 MiB chunk, so the upload has to be a session.
func payload(size int) []byte {
	body := make([]byte, size)
	for i := range body {
		body[i] = byte(i % 251)
	}
	return body
}

func TestCreateSendsALargeObjectInChunksAndItArrivesWhole(t *testing.T) {
	t.Parallel()

	fake := &session{}
	srv := fake.server(t)
	store := gcs.New("bucket", gcs.WithBaseURL(srv.URL), gcs.WithPrefix(""))

	body := payload(9 << 20)
	if err := store.Create(context.Background(), "recording.mp4", bytes.NewReader(body)); err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}

	if !bytes.Equal(fake.held, body) {
		t.Errorf("stored %d bytes, want the %d sent", len(fake.held), len(body))
	}
	if fake.chunks != 2 {
		t.Errorf("chunks = %d, want 2 for 9 MiB at 8 MiB each", fake.chunks)
	}
}

// The reason the session exists. A chunk dies after the server kept 4 MiB of
// it; the next attempt has to ask what arrived and send only the rest, rather
// than starting the object again.
func TestCreateResumesFromWhatTheSessionAlreadyHolds(t *testing.T) {
	t.Parallel()

	fake := &session{keep: 4 << 20}
	srv := fake.server(t)
	store := gcs.New("bucket", gcs.WithBaseURL(srv.URL), gcs.WithPrefix(""))

	body := payload(9 << 20)
	if err := store.Create(context.Background(), "recording.mp4", bytes.NewReader(body)); err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}

	if !bytes.Equal(fake.held, body) {
		t.Errorf("stored %d bytes, want the %d sent", len(fake.held), len(body))
	}
	if fake.statuses != 1 {
		t.Errorf("status queries = %d, want 1 — a retry asks before it resends", fake.statuses)
	}
	// Three puts: the one that died, the remainder of that chunk, and the last
	// chunk. Not four, which is what starting the object again would cost.
	if fake.chunks != 3 {
		t.Errorf("chunk puts = %d, want 3 — only the missing bytes are resent", fake.chunks)
	}
}

// A refused precondition is worth knowing before 900 MB is sent, which is why
// the session request carries it.
func TestCreateRefusesAnExistingObjectBeforeSendingAnything(t *testing.T) {
	t.Parallel()

	fake := &session{refuse: true}
	srv := fake.server(t)
	store := gcs.New("bucket", gcs.WithBaseURL(srv.URL), gcs.WithPrefix(""))

	err := store.Create(context.Background(), "recording.mp4", bytes.NewReader(payload(9<<20)))
	if !errors.Is(err, objectstore.ErrExists) {
		t.Errorf("Create() error = %v, want ErrExists", err)
	}
	if fake.chunks != 0 {
		t.Errorf("chunks = %d, want none sent", fake.chunks)
	}
}

// The refusal the session request cannot catch. GCS checks ifGenerationMatch
// when the session opens and again when the last chunk commits the object, so an
// object that appeared while a recording was uploading fails at the commit — and
// it fails for the same one reason. Answering that with a bare transport error
// left artifactstore unable to see that the bytes were already held: a
// backfilled recording failed the sweep that met it instead of being a no-op.
func TestCreateRefusesAnObjectThatAppearedWhileTheBytesWereInFlight(t *testing.T) {
	t.Parallel()

	fake := &session{refuseCommit: true}
	srv := fake.server(t)
	store := gcs.New("bucket", gcs.WithBaseURL(srv.URL), gcs.WithPrefix(""))

	err := store.Create(context.Background(), "recording.mp4", bytes.NewReader(payload(9<<20)))
	if !errors.Is(err, objectstore.ErrExists) {
		t.Errorf("Create() error = %v, want ErrExists", err)
	}
	// Two: the full chunk the session accepted, and the commit it refused. A
	// 4xx is not a dropped connection and is not worth five attempts.
	if fake.chunks != 2 {
		t.Errorf("chunk puts = %d, want 2 — a refused precondition is not retried", fake.chunks)
	}
}

// The boundary: a body whose length is exactly the chunk size. The read after
// the only full chunk yields nothing, and a session that mishandles that either
// drops the object's tail or states the wrong total.
func TestCreateSendsABodyThatIsExactlyOneChunk(t *testing.T) {
	t.Parallel()

	fake := &session{}
	srv := fake.server(t)
	store := gcs.New("bucket", gcs.WithBaseURL(srv.URL), gcs.WithPrefix(""))

	body := payload(8 << 20)
	if err := store.Create(context.Background(), "recording.mp4", bytes.NewReader(body)); err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}

	if !bytes.Equal(fake.held, body) {
		t.Errorf("stored %d bytes, want the %d sent", len(fake.held), len(body))
	}
	if fake.chunks != 1 {
		t.Errorf("chunks = %d, want 1", fake.chunks)
	}
}
