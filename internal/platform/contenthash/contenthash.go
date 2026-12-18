// Package contenthash computes the content-addressed hash cappy records for
// every artifact, in one place and with one error prefix.
//
// It exists because the same hash had two implementations: one in
// cmd/cappy-worker/speak.go, owned by speak but called by transcribe — so a transcribe
// failure reported itself as "speak: hash ..." — and one inlined in
// internal/intake/adapter/localfile. Hashing is a shared technical capability,
// not a capability of whichever command happened to need it first.
//
// The extraction only migrated the two cmd/cappy-worker callers; localfile kept its
// inlined copy for a while afterwards, so "in one place" was aspirational
// rather than true. It became true on 2026-08-09, when localfile was moved onto
// Reader. Recorded because the gap was invisible: nothing failed, and the
// package doc asserted a consolidation that had half happened.
package contenthash

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
)

// prefix names the algorithm inside the hash string, so a stored hash stays
// self-describing if cappy ever adds a second one.
const prefix = "sha256:"

// File hashes the contents of path.
func File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("contenthash: open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	sum, err := Reader(f)
	if err != nil {
		return "", fmt.Errorf("contenthash: read %s: %w", path, err)
	}
	return sum, nil
}

// Reader hashes everything r yields. Callers that already hold an open file
// use this rather than reopening it by path.
func Reader(r io.Reader) (string, error) {
	hasher := NewHasher()
	if _, err := io.Copy(hasher, r); err != nil {
		return "", fmt.Errorf("contenthash: %w", err)
	}
	return hasher.Sum(), nil
}

// String hashes s. It is for hashing a short value that is already in memory —
// a locator being projected onto a filename — never for artifact bytes, which
// arrive as a stream and may be gigabytes.
func String(s string) string {
	sum := sha256.Sum256([]byte(s))
	return prefix + hex.EncodeToString(sum[:])
}

// Hasher hashes bytes as they stream past to somewhere else. It exists for the
// one case Reader cannot serve: the artifact store writes fetched bytes to disk
// and needs their hash, and reading them twice would double the I/O on a
// recording — or, for a network body, be impossible.
type Hasher struct{ hash hash.Hash }

func NewHasher() *Hasher { return &Hasher{hash: sha256.New()} }

// Write implements io.Writer, so a Hasher can sit in an io.TeeReader.
func (h *Hasher) Write(p []byte) (int, error) { return h.hash.Write(p) }

// Sum returns the hash of everything written so far, in the same
// self-describing form as File and Reader.
func (h *Hasher) Sum() string {
	return prefix + hex.EncodeToString(h.hash.Sum(nil))
}
