package gcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// chunkSize is how much of an object travels in one request, and how much of it
// a failure costs. GCS requires every chunk but the last to be a multiple of
// 256 KiB; 8 MiB is that, a buffer small enough to hold on a 512 MiB Cloud Run
// task, and large enough that a 900 MB recording is ~110 requests rather than
// thousands.
const chunkSize = 8 << 20

// resumeLimit is how many times one chunk may be re-sent before the upload is
// called failed. Each attempt re-asks the session how much it actually holds,
// so a retry resends only what did not arrive.
const resumeLimit = 5

// statusResumeIncomplete is GCS saying "I have some of it, keep going".
const statusResumeIncomplete = 308

// errPreconditionFailed marks a 412 answered to a chunk, so uploadResumable can
// give it the contract's name once. It never leaves the package: a caller sees
// ErrExists, which is what a refused ifGenerationMatch=0 means wherever it is
// refused.
var errPreconditionFailed = errors.New("gcs: precondition failed")

// uploadResumable sends an object in chunks over a session that survives a
// dropped connection.
//
// The single-shot path this replaces for large bodies is one PUT that either
// completes or is worth nothing: a 900 MB recording over a home connection, or
// an access token expiring mid-object, throws away everything already sent. A
// session lets the next attempt ask how much arrived and send the rest, which is
// the difference between a backfill that finishes and one that is re-run until
// it happens to survive.
//
// The total length is not known up front — bodies arrive as readers — so each
// chunk states `bytes X-Y/*` until the reader runs short, and that last chunk
// states the total. That is the same protocol a caller with a known length uses,
// minus the ability to say the size in advance.
func (s *Store) uploadResumable(ctx context.Context, key, ifGenerationMatch string, first []byte, rest io.Reader) (*http.Response, error) {
	session, err := s.beginSession(ctx, key, ifGenerationMatch)
	if err != nil {
		return nil, err
	}

	chunk := first
	var offset int64
	for {
		// Read one ahead, because a chunk is the last one when nothing follows
		// it — not when the read that produced it was short. A short read still
		// carries bytes, and treating it as the end drops them.
		next, readErr := readChunk(rest)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, readErr
		}
		last := len(next) == 0

		resp, err := s.sendChunk(ctx, session, chunk, offset, last)
		if err != nil {
			// GCS evaluates the precondition twice: when the session opens, and
			// again when the last chunk commits the object. beginSession answers
			// the first; this answers the second, which is the one an object
			// that appeared while the bytes were in flight fails. Both mean the
			// same single thing under ifGenerationMatch=0 — the name is taken —
			// and reporting only the first as ErrExists is what left
			// artifactstore unable to recognise bytes it already held, so a
			// recording already in the bucket failed a sweep instead of being a
			// no-op.
			if errors.Is(err, errPreconditionFailed) && ifGenerationMatch == createPrecondition {
				return nil, fmt.Errorf("%q: %w", key, objectstore.ErrExists)
			}
			return nil, err
		}
		if last {
			return resp, nil
		}
		if resp != nil {
			_ = resp.Body.Close()
		}

		offset += int64(len(chunk))
		chunk = next
	}
}

// readChunk fills a chunk, treating a short read as the end of the body.
// io.ReadFull reports ErrUnexpectedEOF for a partial read and EOF for none at
// all; both mean the same thing here.
func readChunk(r io.Reader) ([]byte, error) {
	buffer := make([]byte, chunkSize)
	n, err := io.ReadFull(r, buffer)
	switch {
	case err == nil:
		return buffer, nil
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return buffer[:n], io.EOF
	default:
		return nil, fmt.Errorf("gcs: read body: %w", err)
	}
}

// beginSession asks for a session URI, carrying the precondition. A refused
// precondition is answered here rather than after the bytes have been sent,
// which is the point of paying for the extra round trip.
func (s *Store) beginSession(ctx context.Context, key, ifGenerationMatch string) (string, error) {
	query := url.Values{
		"uploadType":        {"resumable"},
		"name":              {s.prefix + key},
		"ifGenerationMatch": {ifGenerationMatch},
	}
	address := fmt.Sprintf("%s/upload/storage/v1/b/%s/o?%s",
		s.baseURL, url.PathEscape(s.bucket), query.Encode())

	resp, err := s.do(ctx, http.MethodPost, address, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusPreconditionFailed {
		// The session is refused before a byte is sent, which is the point of
		// paying for this round trip: ifGenerationMatch=0 fails for exactly one
		// reason, and it is worth knowing it before uploading 900 MB.
		return "", fmt.Errorf("%q: %w", key, objectstore.ErrExists)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return "", s.errorFrom(resp, "begin resumable upload of "+key)
	}

	session := resp.Header.Get("Location")
	if session == "" {
		return "", fmt.Errorf("gcs: begin resumable upload of %s: no session URI", key)
	}
	return session, nil
}

// sendChunk puts one chunk, and on a failure asks the session what it holds
// before sending again. Asking is what makes a retry cheap: the session may
// already have the whole chunk, in which case there is nothing to resend.
func (s *Store) sendChunk(ctx context.Context, session string, chunk []byte, offset int64, last bool) (*http.Response, error) {
	for attempt := range resumeLimit {
		resp, err := s.putChunk(ctx, session, chunk, offset, last)
		if err == nil {
			switch {
			case last && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated):
				return resp, nil
			case !last && resp.StatusCode == statusResumeIncomplete:
				return resp, nil
			}
			// A 4xx that is not a resume signal will not improve by being sent
			// again — a refused precondition, a revoked token, a deleted session.
			if resp.StatusCode < http.StatusInternalServerError {
				defer func() { _ = resp.Body.Close() }()
				failure := s.errorFrom(resp, "resumable upload")
				if resp.StatusCode == http.StatusPreconditionFailed {
					// Kept readable as well as classifiable: the caller decides
					// on the sentinel, an operator reads the body GCS sent.
					return nil, fmt.Errorf("%w: %w", errPreconditionFailed, failure)
				}
				return nil, failure
			}
			_ = resp.Body.Close()
		}
		if attempt == resumeLimit-1 {
			if err != nil {
				return nil, fmt.Errorf("gcs: resumable upload: %w", err)
			}
			return nil, fmt.Errorf("gcs: resumable upload: %d attempts on one chunk", resumeLimit)
		}

		received, done, statusErr := s.sessionOffset(ctx, session)
		if statusErr != nil {
			return nil, statusErr
		}
		if done {
			// The chunk arrived and the answer was lost on the way back. Nothing
			// left to send.
			return nil, nil
		}
		// Resend only the part the session is missing.
		if received > offset {
			skip := received - offset
			if skip >= int64(len(chunk)) {
				return nil, fmt.Errorf("gcs: resumable upload: session is ahead of the body")
			}
			chunk = chunk[skip:]
			offset = received
		}
	}
	return nil, errors.New("gcs: resumable upload: exhausted attempts")
}

func (s *Store) putChunk(ctx context.Context, session string, chunk []byte, offset int64, last bool) (*http.Response, error) {
	total := "*"
	if last {
		total = strconv.FormatInt(offset+int64(len(chunk)), 10)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, bytes.NewReader(chunk))
	if err != nil {
		return nil, fmt.Errorf("gcs: build chunk request: %w", err)
	}
	req.ContentLength = int64(len(chunk))
	if len(chunk) == 0 && last {
		// Nothing left to send, only a length to state: an empty object, or a
		// body whose length is an exact multiple of the chunk size, where the
		// read after the final full chunk yields nothing. Either way the range
		// is absent and the total is what has already arrived.
		req.Header.Set("Content-Range", "bytes */"+total)
	} else {
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%s",
			offset, offset+int64(len(chunk))-1, total))
	}
	if s.tokens != nil {
		// Fetched per chunk rather than per object, so an upload that outlives
		// its token keeps going on the refreshed one.
		token, err := s.tokens.Token(ctx)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return s.httpClient.Do(req)
}

// sessionOffset asks how much of the object the session holds. It answers 308
// with a Range header, or a final status if the object is already complete.
func (s *Store) sessionOffset(ctx context.Context, session string) (int64, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, nil)
	if err != nil {
		return 0, false, fmt.Errorf("gcs: build status request: %w", err)
	}
	req.Header.Set("Content-Range", "bytes */*")
	req.ContentLength = 0
	if s.tokens != nil {
		token, err := s.tokens.Token(ctx)
		if err != nil {
			return 0, false, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return 0, false, fmt.Errorf("gcs: ask the session what it holds: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated:
		return 0, true, nil
	case resp.StatusCode != statusResumeIncomplete:
		return 0, false, s.errorFrom(resp, "resumable upload status")
	}

	// No Range at all means the session holds nothing yet, which is a legitimate
	// answer rather than a malformed one.
	span := resp.Header.Get("Range")
	if span == "" {
		return 0, false, nil
	}
	_, end, found := strings.Cut(strings.TrimPrefix(span, "bytes="), "-")
	if !found {
		return 0, false, fmt.Errorf("gcs: resumable upload: unreadable Range %q", span)
	}
	last, err := strconv.ParseInt(end, 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("gcs: resumable upload: unreadable Range %q", span)
	}
	// Range is inclusive: bytes=0-99 means it holds 100.
	return last + 1, false, nil
}
