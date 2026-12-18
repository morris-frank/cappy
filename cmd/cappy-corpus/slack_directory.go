package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// slackDirectoryKey is the last directory the Slack sweep read, beside its
// watermark: derived custody, replaced whole each run and never a capture —
// the captures keep ids, and a name is drawn from here when a conversation is
// rendered (internal/intake/adapter/slack's package doc).
const slackDirectoryKey = "messages/slack.directory.json"

// slackDirectory is the snapshot as stored: the names, when Slack was asked,
// and what kind of claim they are.
type slackDirectory struct {
	Provenance provenance.Block `json:"provenance"`
	ReadAt     time.Time        `json:"readAt"`
	intakedomain.SlackNames
}

// writeSlackDirectory replaces the stored snapshot with names, read at at.
func writeSlackDirectory(ctx context.Context, data objectstore.Store, names intakedomain.SlackNames, at time.Time, runID string) error {
	block := provenance.Block{Claim: provenance.Derived, RunID: runID}.Stamped()
	encoded, err := json.Marshal(slackDirectory{Provenance: block, ReadAt: at.UTC(), SlackNames: names})
	if err != nil {
		return err
	}
	held, err := data.Get(ctx, slackDirectoryKey)
	switch {
	case errors.Is(err, objectstore.ErrNotFound):
		return data.Create(ctx, slackDirectoryKey, bytes.NewReader(encoded))
	case err != nil:
		return err
	}
	return data.Replace(ctx, slackDirectoryKey, encoded, held.Generation)
}

// readSlackNames is the stored snapshot's names, or none where no sweep has
// written one — every id then drawn alone.
func readSlackNames(ctx context.Context, data objectstore.Reader) (intakedomain.SlackNames, error) {
	held, err := data.Get(ctx, slackDirectoryKey)
	if errors.Is(err, objectstore.ErrNotFound) {
		return intakedomain.SlackNames{}, nil
	}
	if err != nil {
		return intakedomain.SlackNames{}, err
	}
	var snapshot slackDirectory
	if err := json.Unmarshal(held.Data, &snapshot); err != nil {
		return intakedomain.SlackNames{}, fmt.Errorf("%s: %w", data.Location(slackDirectoryKey), err)
	}
	return snapshot.SlackNames, nil
}
