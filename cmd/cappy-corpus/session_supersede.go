package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// dropSupersededSessions removes every earlier capture of the agent session
// keep holds, with its projection note and its custody row in the listing,
// and answers how many went. An agent session keeps its latest capture alone
// (artifactstore.RemoveSupersededSession). The listing's row for the session
// itself is its locator's, which keep's arrival already redrew, so only the
// custody rows go; the listing drops them first, as a purge does, so a
// failure leaves nothing listed that custody no longer holds.
func dropSupersededSessions(ctx context.Context, data objectstore.Store, keep string) (int, error) {
	store := artifactstore.New(data, blocklistPepper())
	keys, err := store.SupersededSessions(ctx, keep)
	if err != nil || len(keys) == 0 {
		return 0, err
	}
	kept, err := store.Capture(ctx, keep)
	if err != nil {
		return 0, err
	}
	// A note is its bytes', so one keep's bytes share stays.
	notes := make([]string, 0, len(keys))
	for _, key := range keys {
		capture, err := store.Capture(ctx, key)
		if err != nil {
			return 0, err
		}
		if note, err := artifact.ProjectionKey(capture.Artifact.ContentHash); err == nil && capture.Artifact.ContentHash != kept.Artifact.ContentHash {
			notes = append(notes, note)
		}
	}
	listing, err := listingIn(ctx, false)
	if err != nil {
		return 0, err
	}
	if listing != nil {
		if err := listing.WriteDocuments(ctx, pgprojection.DocumentChange{Remove: keys}); err != nil {
			return 0, fmt.Errorf("corpus listing: %w", err)
		}
	}
	for _, key := range keys {
		if err := store.RemoveSupersededSession(ctx, key, keep); err != nil {
			return 0, err
		}
	}
	if remover, ok := data.(objectstore.Remover); ok {
		for _, note := range notes {
			if err := remover.Remove(ctx, note); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
				return len(keys), fmt.Errorf("remove %s: %w", data.Location(note), err)
			}
		}
	}
	return len(keys), nil
}

// pruneHostedSessions is pruneSupersededSessions over this process's data store.
func pruneHostedSessions(ctx context.Context, stderr io.Writer) error {
	data, err := dataStore()
	if err != nil {
		return err
	}
	return pruneSupersededSessions(ctx, data, stderr)
}

// pruneSupersededSessions is dropSupersededSessions over every agent session
// custody holds more than one capture of, keeping each one's latest by
// capturedAt: the hosted pass's, so captures held before the rule, or by an
// upload whose drop failed, go at the next pass.
func pruneSupersededSessions(ctx context.Context, data objectstore.Store, stderr io.Writer) error {
	store := artifactstore.New(data, blocklistPepper())
	keys, err := store.List(ctx, intakedomain.SourceKindSessions)
	if err != nil {
		return err
	}
	byName := map[string][]string{}
	for _, key := range keys {
		name := artifactstore.SessionName(key)
		byName[name] = append(byName[name], key)
	}
	dropped := 0
	for _, versions := range byName {
		if len(versions) < 2 {
			continue
		}
		var latest string
		var at time.Time
		for _, key := range versions {
			capture, err := store.Capture(ctx, key)
			if err != nil {
				return err
			}
			if latest == "" || capture.CapturedAt.After(at) {
				latest, at = key, capture.CapturedAt
			}
		}
		n, err := dropSupersededSessions(ctx, data, latest)
		if err != nil {
			return err
		}
		dropped += n
	}
	if dropped > 0 {
		cli.Writef(stderr, "%d superseded session captures removed\n", dropped)
	}
	return nil
}
