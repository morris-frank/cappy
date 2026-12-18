// Package quickxor computes QuickXorHash, the hash OneDrive for Business states
// for every file as file.hashes.quickXorHash.
//
// Cappy records it beside its own sha256 for one reason: it is the only hash
// Graph states for a drive item before its bytes are downloaded, so it is the
// only way to recognise a recording cappy already holds without fetching it
// again. sha256 stays the identity of the bytes; this is a lookup key.
//
// Pure Go, following Microsoft's published description: each byte is XORed
// into a 160-bit state at a bit offset that advances by 11 per byte and wraps,
// and the stream's length is XORed little-endian into the state's last eight
// bytes. The result is the state, base64-encoded.
package quickxor

import (
	"encoding/base64"
	"encoding/binary"
)

const (
	widthBits = 160
	shift     = 11
	size      = widthBits / 8
)

// Hasher folds bytes into the hash as they stream past.
type Hasher struct {
	state  [size]byte
	bit    int
	length uint64
}

// New returns an empty Hasher.
func New() *Hasher { return &Hasher{} }

// Write implements io.Writer, so a Hasher can sit in an io.TeeReader. It never
// fails.
func (h *Hasher) Write(p []byte) (int, error) {
	for _, b := range p {
		at, offset := h.bit/8, uint(h.bit%8)
		folded := uint16(b) << offset
		h.state[at] ^= byte(folded)
		// The width is a whole number of bytes, so a byte straddling the end
		// wraps onto the first.
		h.state[(at+1)%size] ^= byte(folded >> 8)
		h.bit = (h.bit + shift) % widthBits
	}
	h.length += uint64(len(p))
	return len(p), nil
}

// Sum returns the hash of everything written so far, base64-encoded as Graph
// spells it.
func (h *Hasher) Sum() string {
	out := h.state
	var length [8]byte
	binary.LittleEndian.PutUint64(length[:], h.length)
	for i, b := range length {
		out[size-len(length)+i] ^= b
	}
	return base64.StdEncoding.EncodeToString(out[:])
}

// String hashes s. For a short value already in memory, never artifact bytes.
func String(s string) string {
	h := New()
	_, _ = h.Write([]byte(s))
	return h.Sum()
}
