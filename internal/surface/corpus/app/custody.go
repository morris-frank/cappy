package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// Custody is the custody behind the corpus, as bytes and not as documents:
// what the desk reads through serve. It reads the
// reader from the context exactly as Corpus does, and has no method that
// takes one, so a request can name a key and never whose it is. An agent
// session is answered only to its own account, verified, and never publicly.
type Custody interface {
	// Holdings answers every capture the context may read, and every meeting
	// document it may read with the content hashes of the parts it cites.
	Holdings(ctx context.Context) (Holdings, error)
	// Kept answers Holdings' captures whose content hash is among hashes,
	// without their notes: what a shown meeting was assembled from, looked
	// up rather than listed.
	Kept(ctx context.Context, hashes []string) ([]HeldCapture, error)
	// Object answers the bytes at key — a readable capture's, its sidecar's,
	// its projection note's, or a readable document's by its hash — and false
	// for anything else, which is also what a key nothing holds is.
	Object(ctx context.Context, key string) ([]byte, bool, error)
	// Media answers a readable capture's bytes as a stream, under Object's
	// rule, so a recording is served in ranges and never held whole. The
	// caller closes it.
	Media(ctx context.Context, key string) (Media, bool, error)
}

// Media is a capture's bytes as a stream and the media type its sidecar
// records.
type Media struct {
	objectstore.Blob
	MediaType string
}

// Holdings is capture-list's answer before its envelope.
type Holdings struct {
	Captures  []HeldCapture  `json:"captures"`
	Documents []HeldDocument `json:"documents"`
}

// HeldCapture is one capture as a copy needs it: its key, which also names its
// sidecar, the facts [fetch] narrows by, and Note, the key of the projection
// note derived from its bytes where custody holds one — what a copy carries
// beside them so the desk renders the note the copy button gives, and
// NoteDigest its objectstore.Digest, so a desk holding the note learns whether
// it was restated without asking for it.
type HeldCapture struct {
	Key         string    `json:"key"`
	Source      string    `json:"source"`
	Kind        string    `json:"kind"`
	CapturedAt  time.Time `json:"capturedAt"`
	ContentHash string    `json:"contentHash"`
	Note        string    `json:"note,omitempty"`
	NoteDigest  string    `json:"noteDigest,omitempty"`
}

// HeldDocument is one meeting document the reader attended. Parts are the
// content hashes it cites, so a copier can tell which it may not hold.
type HeldDocument struct {
	Hash  string   `json:"hash"`
	Parts []string `json:"parts"`
}

// CustodyResult is capture-list's payload.
type CustodyResult struct {
	SchemaVersion int    `json:"schemaVersion"`
	Scope         string `json:"scope"`
	Holdings
}

// ObjectResult is capture-read's payload: the bytes as held, base64 in JSON.
type ObjectResult struct {
	SchemaVersion int    `json:"schemaVersion"`
	Key           string `json:"key"`
	Data          []byte `json:"data"`
}

// Holdings answers capture-list. A listener given no custody holds none.
func (a *Answers) Holdings(ctx context.Context, _ string) (console.Result, error) {
	var held Holdings
	if a.custody != nil {
		var err error
		if held, err = a.custody.Holdings(ctx); err != nil {
			return console.Result{}, fmt.Errorf("list the custody: %w", err)
		}
	}
	if held.Captures == nil {
		held.Captures = []HeldCapture{}
	}
	if held.Documents == nil {
		held.Documents = []HeldDocument{}
	}
	scope := scopeOf(ctx)
	return console.Result{
		Operation: "capture-list",
		Status:    console.StatusOK,
		Summary:   fmt.Sprintf("%d captures and %d documents in %s", len(held.Captures), len(held.Documents), scope),
		Data:      CustodyResult{SchemaVersion: resultVersion, Scope: scope, Holdings: held},
	}, nil
}

// Object answers capture-read.
func (a *Answers) Object(ctx context.Context, key string) (console.Result, error) {
	if strings.TrimSpace(key) == "" {
		return console.Result{}, ErrInvalidArgument
	}
	if a.custody == nil {
		return console.Result{}, ErrNotFound
	}
	data, found, err := a.custody.Object(ctx, key)
	if err != nil {
		return console.Result{}, fmt.Errorf("read the custody: %w", err)
	}
	if !found {
		return console.Result{}, ErrNotFound
	}
	return console.Result{
		Operation: "capture-read",
		Status:    console.StatusOK,
		Summary:   fmt.Sprintf("%d bytes", len(data)),
		Data:      ObjectResult{SchemaVersion: resultVersion, Key: key, Data: data},
	}, nil
}
