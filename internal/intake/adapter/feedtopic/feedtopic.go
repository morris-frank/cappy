// Package feedtopic keeps the topic a model sorted each feed entry under:
// derived data beside custody, never in it, one index replaced only at the
// generation it was read at.
package feedtopic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// indexKey is where the sortings are kept, in the data root.
const indexKey = "feedtopics/index.json"

// Sorting is one entry's sorting: Topic empty for none, the model's
// confidence, why none where it is, and how it came to be.
type Sorting struct {
	Topic         string    `json:"topic,omitempty"`
	Confidence    float64   `json:"confidence"`
	Reason        string    `json:"reason,omitempty"`
	Model         string    `json:"model,omitempty"`
	PromptVersion string    `json:"promptVersion"`
	Inputs        []string  `json:"inputs,omitempty"`
	SortedAt      time.Time `json:"sortedAt"`
}

// Store reads the sortings in a data root.
type Store struct{ data objectstore.Reader }

// NewStore reads sortings from data.
func NewStore(data objectstore.Reader) Store { return Store{data: data} }

// All is every sorting by feed entry's locator, empty where none is held.
func (s Store) All(ctx context.Context) (map[string]Sorting, error) {
	all, _, err := s.read(ctx)
	return all, err
}

func (s Store) read(ctx context.Context) (map[string]Sorting, *objectstore.Generation, error) {
	object, err := s.data.Get(ctx, indexKey)
	if errors.Is(err, objectstore.ErrNotFound) {
		return map[string]Sorting{}, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("feedtopic: read %s: %w", indexKey, err)
	}
	all := map[string]Sorting{}
	if err := json.Unmarshal(object.Data, &all); err != nil {
		return nil, nil, fmt.Errorf("feedtopic: parse %s: %w", indexKey, err)
	}
	return all, &object.Generation, nil
}

// Writer is a Store that may write.
type Writer struct {
	Store
	data objectstore.Store
}

// NewWriter reads and writes sortings in data.
func NewWriter(data objectstore.Store) Writer { return Writer{Store: Store{data: data}, data: data} }

// Merge records sorted over what is held, keeping every other entry's.
func (w Writer) Merge(ctx context.Context, sorted map[string]Sorting) error {
	if len(sorted) == 0 {
		return nil
	}
	all, generation, err := w.read(ctx)
	if err != nil {
		return err
	}
	for locator, sorting := range sorted {
		all[locator] = sorting
	}
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if generation == nil {
		err = w.data.Create(ctx, indexKey, bytes.NewReader(data))
	} else {
		err = w.data.Replace(ctx, indexKey, data, *generation)
	}
	if err != nil {
		return fmt.Errorf("feedtopic: write %s: %w", indexKey, err)
	}
	return nil
}
