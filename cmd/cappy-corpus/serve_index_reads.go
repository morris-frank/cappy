package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// corpusReadsKey is where the hosted pass leaves the bytes it read of what
// custody does not rewrite, for the next pass to read instead: a sidecar and
// an agent session's, created once and only ever removed, a meeting document,
// named by its content hash, and each projection note with its digest, since
// `corpus rebuild` and extract rewrite one in place.
//
// Its own object, since serve has no use for the bytes the corpus was
// projected from. Only a cache: absent or unreadable, the pass reads custody
// whole.
const corpusReadsKey = "index/reads.json.gz"

// projectionNotes is the prefix every projection note is kept under
// (artifact.ProjectionKey).
const projectionNotes = "extractions/"

// heldRead is one object's bytes as a pass read them, and a projection note's
// digest.
type heldRead struct {
	Data   string             `json:"data"`
	Digest objectstore.Digest `json:"digest,omitempty"`
}

// passReads is the data store as one corpus pass reads it: each object custody
// does not rewrite is read once, and every reader after the first, the
// projectors' and heldCustody's alike, handed that one read.
//
// On a bucket it also carries what the last pass held, read again never, and
// reads a projection note only where the listing's digest is not the one
// carried, a note the listing does not name being absent. On a directory it
// carries nothing and reads every note, the full gather projectedCorpus also
// keeps there: Digests on a directory hash every file under the prefix,
// recordings included, which is a read of everything (projectedCorpus's doc).
// What is kept is only what this pass read, so a key gone from custody
// leaves the next pass's reads as it leaves the index.
type passReads struct {
	objectstore.Store
	carry   bool
	notes   map[string]objectstore.Digest
	carried map[string]heldRead

	mu   sync.Mutex
	read map[string]heldRead
}

// readsFor is the passReads one pass over data reads through.
func readsFor(ctx context.Context, data objectstore.Store, stderr io.Writer) (*passReads, error) {
	reads := &passReads{Store: data, read: map[string]heldRead{}}
	if _, directory := data.(localfs.Store); directory {
		return reads, nil
	}
	notes, err := data.Digests(ctx, projectionNotes)
	if err != nil {
		return nil, err
	}
	reads.carry, reads.notes, reads.carried = true, notes, carriedReads(ctx, data, stderr)
	return reads, nil
}

// carriedReads is what the last pass left at corpusReadsKey, none where it
// left nothing or what it left will not read, which is said.
func carriedReads(ctx context.Context, data objectstore.Store, stderr io.Writer) map[string]heldRead {
	object, err := data.Get(ctx, corpusReadsKey)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil
	}
	var carried map[string]heldRead
	if err == nil {
		var unzipped *gzip.Reader
		if unzipped, err = gzip.NewReader(bytes.NewReader(object.Data)); err == nil {
			err = json.NewDecoder(unzipped).Decode(&carried)
		}
	}
	if err != nil {
		cli.Writef(stderr, "%s carries nothing, so this pass reads custody whole: %v\n", data.Location(corpusReadsKey), err)
		return nil
	}
	return carried
}

// Get reads key once per pass, and on a bucket once while it is unchanged.
// What it holds is only what JSON carries unchanged, valid UTF-8, the rest
// read each pass.
func (p *passReads) Get(ctx context.Context, key string) (objectstore.Object, error) {
	note := p.carry && strings.HasPrefix(key, projectionNotes)
	if !note && !unrewritten(key) {
		return p.Store.Get(ctx, key)
	}
	var listed objectstore.Digest
	if note {
		var ok bool
		if listed, ok = p.notes[key]; !ok {
			return objectstore.Object{}, objectstore.ErrNotFound
		}
	}
	p.mu.Lock()
	held, ok := p.read[key]
	if !ok {
		held, ok = p.carried[key]
		ok = ok && held.Digest == listed
		if ok {
			p.read[key] = held
		}
	}
	p.mu.Unlock()
	if ok {
		return objectstore.Object{Data: []byte(held.Data)}, nil
	}

	object, err := p.Store.Get(ctx, key)
	if err != nil || !utf8.Valid(object.Data) {
		return object, err
	}
	held = heldRead{Data: string(object.Data)}
	if note {
		held.Digest = objectstore.DigestOf(object.Data)
	}
	p.mu.Lock()
	p.read[key] = held
	p.mu.Unlock()
	return object, nil
}

// unrewritten reports whether key holds bytes custody never rewrites: a
// capture's sidecar, an agent session's, or a stored meeting document.
func unrewritten(key string) bool {
	return strings.HasSuffix(key, artifactstore.SidecarKey("")) ||
		strings.HasSuffix(key, artifactstore.AgentSessionKey("")) ||
		docstore.Stored(key)
}

// store leaves this pass's reads at corpusReadsKey for the next, on a bucket
// alone.
func (p *passReads) store(ctx context.Context) error {
	if !p.carry {
		return nil
	}
	return storeGzipped(ctx, p.Store, corpusReadsKey, p.read)
}
