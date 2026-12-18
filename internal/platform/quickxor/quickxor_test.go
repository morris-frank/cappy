package quickxor_test

import (
	"io"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/quickxor"
)

// The expected value is Graph's own, not one this package computed: a
// shapefile's five-byte .cpg sidecar reading "UTF-8", as file.hashes.quickXorHash
// answered it in a real drive's delta page on 2026-09-25. Three copies of that
// file sat in one drive and all three carried this value.
func TestTheHashIsTheValueGraphPublishesForTheSameBytes(t *testing.T) {
	if got, want := quickxor.String("UTF-8"), "VaCCEVqAAwAAAAAABQAAAAAAAAA="; got != want {
		t.Errorf("quickxor(%q) = %q, want Graph's %q", "UTF-8", got, want)
	}
}

// No bytes XOR nothing into the state and a zero length into its tail.
func TestNoBytesIsTwentyZeroBytes(t *testing.T) {
	if got, want := quickxor.String(""), "AAAAAAAAAAAAAAAAAAAAAAAAAAA="; got != want {
		t.Errorf("quickxor(\"\") = %q, want %q", got, want)
	}
}

// A recording arrives as a stream in arbitrary chunks, and the position a byte
// is folded in at is its offset in the whole stream, never in the chunk.
func TestChunkingDoesNotChangeTheHash(t *testing.T) {
	text := strings.Repeat("the quick brown fox jumps over the lazy dog ", 97)

	hasher := quickxor.New()
	reader := strings.NewReader(text)
	buffer := make([]byte, 7)
	for {
		n, err := reader.Read(buffer)
		_, _ = hasher.Write(buffer[:n])
		if err == io.EOF {
			break
		}
	}

	if got, want := hasher.Sum(), quickxor.String(text); got != want {
		t.Errorf("chunked = %q, whole = %q, want them equal", got, want)
	}
}
