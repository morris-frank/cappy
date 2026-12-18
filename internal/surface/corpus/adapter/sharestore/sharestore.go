// Package sharestore keeps the team shares of agent sessions: an append-only
// set of immutable records, one JSON object each, under shares/<item>/ in
// custody, the bucket where serve is hosted.
//
// A share is its owner's assertion that the whole team may read one of their
// sessions; an unshare is a later record saying it no longer may. Neither
// changes the capture. Each record names who and when and is created once,
// never rewritten, so the latest record for an item is what stands.
package sharestore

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
	sharesDir = "shares"
	suffix    = ".share.json"
	// schemaVersion versions the record on disk, as hidestore's does.
	schemaVersion = 1
)

// Share is one owner sharing (Shared) or unsharing one item, by the locator
// serve answers it under.
type Share struct {
	By         string
	Locator    string
	Shared     bool
	RecordedAt time.Time
}

type record struct {
	SchemaVersion int       `json:"schemaVersion"`
	By            string    `json:"by"`
	Locator       string    `json:"locator"`
	Shared        bool      `json:"shared"`
	RecordedAt    time.Time `json:"recordedAt"`
}

// Store reads and appends shares through an object store.
type Store struct{ objects objectstore.Store }

func New(objects objectstore.Store) Store { return Store{objects: objects} }

// Put appends one record. Recording the same assertion twice is no error.
func (s Store) Put(ctx context.Context, share Share) error {
	by := strings.ToLower(strings.TrimSpace(share.By))
	if by == "" || strings.TrimSpace(share.Locator) == "" {
		return errors.New("sharestore: a share names who made it and its item")
	}
	data, err := json.MarshalIndent(record{SchemaVersion: schemaVersion, By: by, Locator: share.Locator, Shared: share.Shared, RecordedAt: share.RecordedAt.UTC()}, "", "  ")
	if err != nil {
		return fmt.Errorf("sharestore: encode: %w", err)
	}
	sum := sha256.Sum256(data)
	key := path.Join(itemDir(share.Locator), hex.EncodeToString(sum[:])+suffix)
	if err := s.objects.Create(ctx, key, bytes.NewReader(data)); err != nil && !errors.Is(err, objectstore.ErrExists) {
		return fmt.Errorf("sharestore: write %s: %w", s.objects.Location(key), err)
	}
	return nil
}

// Shared is every locator whose latest record shares it. A record filed
// under another item than its own is skipped, never believed.
func (s Store) Shared(ctx context.Context) (map[string]bool, error) {
	keys, err := s.objects.List(ctx, sharesDir+"/")
	if err != nil {
		return nil, fmt.Errorf("sharestore: list: %w", err)
	}
	latest := map[string]record{}
	for _, key := range keys {
		if !strings.HasSuffix(key, suffix) {
			continue
		}
		object, err := s.objects.Get(ctx, key)
		if err != nil {
			return nil, fmt.Errorf("sharestore: read %s: %w", s.objects.Location(key), err)
		}
		var stored record
		if err := json.Unmarshal(object.Data, &stored); err != nil || stored.SchemaVersion != schemaVersion {
			return nil, fmt.Errorf("sharestore: decode %s: schema %d, %w", s.objects.Location(key), stored.SchemaVersion, err)
		}
		if path.Dir(key) != itemDir(stored.Locator) {
			continue
		}
		if was, ok := latest[stored.Locator]; !ok || stored.RecordedAt.After(was.RecordedAt) {
			latest[stored.Locator] = stored
		}
	}
	shared := map[string]bool{}
	for locator, r := range latest {
		if r.Shared {
			shared[locator] = true
		}
	}
	return shared, nil
}

// itemDir is an item's directory, named by its locator's digest.
func itemDir(locator string) string {
	sum := sha256.Sum256([]byte(locator))
	return path.Join(sharesDir, hex.EncodeToString(sum[:16]))
}
