package idgen

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"testing"
	"time"
)

// uuidV7Pattern mirrors schemas/run-envelope.schema.json's uuidV7 def. Kept
// as a literal here rather than imported: platform must not depend on any
// context's generated contract.
var uuidV7Pattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// zeroReader supplies deterministic "randomness" so tests can assert exact
// bytes instead of only shape.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

func TestNewV7_MatchesUUIDv7Shape(t *testing.T) {
	id, err := newV7(time.Now(), zeroReader{})
	if err != nil {
		t.Fatalf("newV7() error = %v, want nil", err)
	}
	if !uuidV7Pattern.MatchString(id) {
		t.Errorf("newV7() = %q, want a match for %s", id, uuidV7Pattern)
	}
}

func TestNewV7_TimestampOrdersLexicographically(t *testing.T) {
	earlier := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)
	later := earlier.Add(2 * time.Millisecond)

	first, err := newV7(earlier, zeroReader{})
	if err != nil {
		t.Fatalf("newV7(earlier) error = %v, want nil", err)
	}
	second, err := newV7(later, zeroReader{})
	if err != nil {
		t.Fatalf("newV7(later) error = %v, want nil", err)
	}

	if first >= second {
		t.Errorf("first = %q, second = %q; want first < second (string sort should match creation order)", first, second)
	}
}

func TestNewV7_SameMillisecondDiffersOnlyByRandomness(t *testing.T) {
	now := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)

	a, err := newV7(now, bytes.NewReader(bytes.Repeat([]byte{0x00}, 16)))
	if err != nil {
		t.Fatalf("newV7() error = %v, want nil", err)
	}
	b, err := newV7(now, bytes.NewReader(bytes.Repeat([]byte{0xFF}, 16)))
	if err != nil {
		t.Fatalf("newV7() error = %v, want nil", err)
	}

	// "xxxxxxxx-xxxx-Vxxx-..." — the first 13 characters (b[0:6], the full
	// 48-bit timestamp) must match for two IDs minted in the same
	// millisecond; everything from the version nibble onward is random.
	const timestampChars = 13
	if a[:timestampChars] != b[:timestampChars] {
		t.Errorf("timestamp-derived prefix differs between %q and %q", a, b)
	}
	if a == b {
		t.Error("a == b, want distinct randomness to produce distinct IDs")
	}
}

func TestNewV7_VersionAndVariantBits(t *testing.T) {
	id, err := newV7(time.Now(), zeroReader{})
	if err != nil {
		t.Fatalf("newV7() error = %v, want nil", err)
	}

	// xxxxxxxx-xxxx-Vxxx-vxxx-xxxxxxxxxxxx
	version := id[14]
	variant := id[19]

	if version != '7' {
		t.Errorf("version nibble = %q, want '7'", version)
	}
	switch variant {
	case '8', '9', 'a', 'b':
	default:
		t.Errorf("variant nibble = %q, want one of '8', '9', 'a', 'b'", variant)
	}
}

func TestNewV7_PropagatesRandomnessError(t *testing.T) {
	wantErr := errors.New("boom")
	_, err := newV7(time.Now(), errReader{err: wantErr})
	if !errors.Is(err, wantErr) {
		t.Errorf("newV7() error = %v, want it to wrap %v", err, wantErr)
	}
}

func TestNew_ProducesUniqueIDs(t *testing.T) {
	seen := make(map[string]struct{}, 1000)
	for i := 0; i < 1000; i++ {
		id, err := New()
		if err != nil {
			t.Fatalf("New() error = %v, want nil", err)
		}
		if !uuidV7Pattern.MatchString(id) {
			t.Fatalf("New() = %q, want a match for %s", id, uuidV7Pattern)
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("New() produced duplicate id %q", id)
		}
		seen[id] = struct{}{}
	}
}

var _ io.Reader = errReader{}
