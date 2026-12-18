// Package idgen mints UUIDv7 (RFC 9562) identifiers: the leading bits encode
// a millisecond timestamp, so lexicographic string sort matches creation
// order. Chosen so that if an identifier ever ends up as a bare filename or
// directory entry sitting next to content-hash-named artifacts, it still
// sorts chronologically instead of effectively at random.
//
// This lives in platform, not in any one context's domain package: minting
// an ID needs a clock and randomness, which domain packages must not reach
// for directly (see .golangci.yml's depguard rule barring domain from
// importing platform) — an app-layer port, implemented by an adapter that
// calls New, is how a context is expected to consume this.
package idgen

import (
	"crypto/rand"
	"fmt"
	"io"
	"time"
)

// New mints a UUIDv7 string from the current time and crypto/rand.
func New() (string, error) {
	return newV7(time.Now(), rand.Reader)
}

// newV7 builds a UUIDv7 string from an explicit time and randomness source
// so the encoding itself is testable without depending on the wall clock or
// global randomness.
func newV7(now time.Time, random io.Reader) (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(random, b[:]); err != nil {
		return "", fmt.Errorf("idgen: read randomness: %w", err)
	}

	ms := uint64(now.UnixMilli())
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)

	b[6] = (b[6] & 0x0F) | 0x70 // version 7
	b[8] = (b[8] & 0x3F) | 0x80 // variant 10 (RFC 9562)

	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
