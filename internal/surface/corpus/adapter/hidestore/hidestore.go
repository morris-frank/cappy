// Package hidestore keeps each reader's hides: an append-only set of
// immutable records, one JSON object each, under hides/<reader>/ in custody,
// the bucket where serve is hosted.
//
// A hide is an assertion by the reader who made it, about what they are
// shown and nobody else: it changes no capture, no meeting and no other
// reader's corpus. Each record names who and when, and is created once and
// never rewritten, so a later record is the only thing that could take one
// back; none does yet, and no reader is offered one.
package hidestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

const (
	hidesDir = "hides"
	suffix   = ".hide.json"
	// schemaVersion versions the record on disk, as overridestore's does.
	schemaVersion = 1
)

// Hide is one reader's hiding of one item, by the locator serve answers it
// under.
type Hide struct {
	Reader     string
	Locator    string
	RecordedAt time.Time
}

type record struct {
	SchemaVersion int       `json:"schemaVersion"`
	Reader        string    `json:"reader"`
	Locator       string    `json:"locator"`
	RecordedAt    time.Time `json:"recordedAt"`
}

// Store reads and appends hides through an object store.
type Store struct{ objects objectstore.Store }

func New(objects objectstore.Store) Store { return Store{objects: objects} }

// Put appends one hide. Hiding what the reader already hid is no error:
// the bytes differ only by the instant, and the item stays hidden either way.
func (s Store) Put(ctx context.Context, hide Hide) error {
	reader := normal(hide.Reader)
	if reader == "" || strings.TrimSpace(hide.Locator) == "" {
		return errors.New("hidestore: a hide names its reader and its item")
	}
	data, err := json.MarshalIndent(record{SchemaVersion: schemaVersion, Reader: reader, Locator: hide.Locator, RecordedAt: hide.RecordedAt.UTC()}, "", "  ")
	if err != nil {
		return fmt.Errorf("hidestore: encode: %w", err)
	}
	sum := sha256.Sum256(data)
	key := path.Join(readerDir(reader), hex.EncodeToString(sum[:])+suffix)
	if err := s.objects.Create(ctx, key, bytes.NewReader(data)); err != nil && !errors.Is(err, objectstore.ErrExists) {
		return fmt.Errorf("hidestore: write %s: %w", s.objects.Location(key), err)
	}
	return nil
}

// Hidden is every locator reader has hidden. A record naming another reader
// than its directory says is skipped, never believed.
func (s Store) Hidden(ctx context.Context, reader string) (map[string]bool, error) {
	reader = normal(reader)
	if reader == "" {
		return nil, nil
	}
	keys, err := s.objects.List(ctx, readerDir(reader)+"/")
	if err != nil {
		return nil, fmt.Errorf("hidestore: list: %w", err)
	}
	hidden := map[string]bool{}
	for _, key := range keys {
		if !strings.HasSuffix(key, suffix) {
			continue
		}
		object, err := s.objects.Get(ctx, key)
		if err != nil {
			return nil, fmt.Errorf("hidestore: read %s: %w", s.objects.Location(key), err)
		}
		var stored record
		if err := json.Unmarshal(object.Data, &stored); err != nil || stored.SchemaVersion != schemaVersion {
			return nil, fmt.Errorf("hidestore: decode %s: schema %d, %w", s.objects.Location(key), stored.SchemaVersion, err)
		}
		if normal(stored.Reader) == reader {
			hidden[stored.Locator] = true
		}
	}
	return hidden, nil
}

// readerDir is a reader's directory, named by their address's digest so no
// key spells an address.
func readerDir(reader string) string {
	sum := sha256.Sum256([]byte(reader))
	return path.Join(hidesDir, hex.EncodeToString(sum[:16]))
}

// normal is an address as MayRead compares it.
func normal(reader string) string { return strings.ToLower(strings.TrimSpace(reader)) }
