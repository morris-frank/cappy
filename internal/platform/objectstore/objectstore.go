// Package objectstore is the narrow write contract cappy's persistence needs
// from a remote object store, and nothing more.
//
// Four operations: read an object with its generation, create one only if
// nothing is there, replace one only if it is still the generation that was
// read, and enumerate the keys under a prefix. The first three are the whole of
// what cappy's writers do — publish immutable bytes, or compare-and-swap a
// small mutable record. The fourth is there for one reader, the run log, which
// answers "what has cappy done" and cannot do it from a key it already knows.
// Nothing moves, and one thing deletes: Remover, outside Store, for the drive
// twin a Teams capture already holds (internal/intake/adapter/artifactstore's
// Remove). A writer handed a Store cannot delete.
//
// This is deliberately not a generic repository or a filesystem. A filesystem
// API over an object store invites the operations an object store cannot make
// atomic, and the reason cappy can be hosted at all is that it never needed
// them.
package objectstore

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"errors"
	"io"
	"time"
)

// The three ways a write can be refused. All are ordinary outcomes rather than
// failures: a caller that creates something already present has nothing left to
// do, and a caller whose replace goes stale lost a race it must re-read to
// resolve.
//
// ErrExists and ErrStale are both precondition failures — the operation says
// which precondition. They are separate sentinels because the callers branch on
// them differently, and reading errors.Is(err, ErrExists) after Create says what
// happened where a shared name would not.
var (
	ErrNotFound = errors.New("objectstore: object not found")
	ErrExists   = errors.New("objectstore: object already exists")
	ErrStale    = errors.New("objectstore: object changed since it was read")
)

// Generation identifies one version of one object. It is opaque: a backend
// mints it however it can prove a version, and a caller only ever reads one and
// hands it back. GCS has a generation number of its own; a filesystem has to
// derive one from the bytes.
type Generation string

// Object is an object's contents and the generation those contents are.
type Object struct {
	Data       []byte
	Generation Generation
}

// Store is the contract. Implementations must be safe for concurrent use.
//
// Get returns whole bytes rather than a reader, which is a real bound: it says
// cappy never reads back anything large. It does not — the objects it reads are
// transcripts, canonical documents, notes and a watermark, all kilobytes. The
// hundreds of megabytes are recordings, and a recording is written once and
// never read whole, which is why Create takes a reader and Get does not return
// one: Opener streams one back, in ranges, for the callers that send it on.
type Store interface {
	Reader
	Digester

	// Create writes an object only if the key holds nothing, streaming body to
	// avoid holding a recording in memory. It returns ErrExists if the key is
	// already taken, and on any failure the key is left as it was found.
	//
	// The caller owns body and Create never closes it. It has to be that way
	// round: ErrExists is answered by sending the same bytes to a different key,
	// so a body consumed and closed by the refused write leaves the caller with
	// nothing to retry from.
	Create(ctx context.Context, key string, body io.Reader) error

	// Replace overwrites an object only if it is still at generation. It
	// returns ErrStale if it is not, and ErrNotFound if the key holds nothing —
	// a caller replacing what is no longer there also lost the race.
	Replace(ctx context.Context, key string, data []byte, generation Generation) error
}

// Digest is an object's MD5, base64-encoded: the form GCS's listing reports
// for free, so a caller holding a copy learns whether it still matches without
// reading the object. MD5 because that is what the bucket keeps, not as a
// content address — cappy's addresses are sha256.
type Digest string

// DigestOf is the Digest of data, to compare with one Digests listed.
func DigestOf(data []byte) Digest {
	sum := md5.Sum(data) //nolint:gosec // GCS's checksum, compared, never trusted as an address.
	return Digest(base64.StdEncoding.EncodeToString(sum[:]))
}

// Digester lists the keys under prefix with each one's Digest, in as many
// requests as List makes, rather than one read per object.
type Digester interface {
	Digests(ctx context.Context, prefix string) (map[string]Digest, error)
}

// Reader is the half of Store with no write method, for a caller that must be
// unable to write rather than merely not do so: fetch's hosted custody.
type Reader interface {
	// Get reads an object. It returns ErrNotFound if the key holds nothing.
	Get(ctx context.Context, key string) (Object, error)

	// List returns the keys under prefix, sorted. A prefix that matches nothing
	// is an empty list and not an error — a store nothing has been written to
	// yet is an ordinary state.
	List(ctx context.Context, prefix string) ([]string, error)

	// Location renders where a key lives, for records that have to say where an
	// artifact is: a path when the backend is a directory, a gs:// URL when it
	// is a bucket. It asks nothing of the backend and works for a key that
	// holds nothing yet.
	Location(key string) string
}

// Remover deletes one object. It is not part of Store, so the one caller that
// may delete has to ask for it by name; every other writer holds a Store and
// cannot. Unconditional, because what it removes is an immutable capture: its
// bytes were created once and never replaced, so there is no generation a
// removal could lose a race to. It returns ErrNotFound if the key holds nothing.
type Remover interface {
	Remove(ctx context.Context, key string) error
}

// Opener streams an object back without holding it: a recording sent on to a
// browser, which may ask for any range of it, or to hosted custody. It is not
// part of Reader, so a fake Store need not stream; the backends cappy runs on
// all do. It returns ErrNotFound if the key holds nothing.
type Opener interface {
	Open(ctx context.Context, key string) (Blob, error)
}

// URLSigner mints a URL anybody holding it may GET one object through until
// ttl passes: a document handed to a service that fetches it rather than being
// sent its bytes. Not part of Store: only a bucket can, and only with an
// identity allowed to sign.
type URLSigner interface {
	SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// UploadURLSigner mints a URL anybody holding it may PUT one object's bytes
// to until ttl passes: a client's upload that never passes through the
// service that handed the URL out. Whether it may replace what the key holds
// is the signing identity's grant, not the URL's.
type UploadURLSigner interface {
	SignedUploadURL(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// Blob is one generation of an object as a stream. Seeking is free: a backend
// reads only from where the stream is when Read is called, so serving a range
// fetches that range and nothing else.
type Blob struct {
	io.ReadSeekCloser
	Size int64
	// Generation is empty where naming one means reading the whole object:
	// localfs's is a hash of the bytes.
	Generation Generation
	// Modified is when the generation was written, zero where unknown.
	Modified time.Time
}
