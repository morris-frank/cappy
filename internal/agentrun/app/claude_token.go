package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// ClaudeTokenStore is where a person's Claude token is kept on the hosted
// worker: Secret Manager, wired by cmd/cappy-worker alone, because a model key is
// cappy-worker's. Unlike secretstore's directory it is written, and only through these
// use cases.
type ClaudeTokenStore interface {
	// Created is when the secret's latest version was made, an error matching
	// secrets.ErrNotFound where there is none. It reads no value.
	Created(ctx context.Context, id string) (time.Time, error)
	// Put makes value the secret's latest version, creating it if absent.
	Put(ctx context.Context, id string, value secrets.Value) error
	// Delete destroys every version of the secret; an absent one is deleted.
	Delete(ctx context.Context, id string) error
}

// StoredClaudeToken is whether a person has a Claude token kept, and since
// when: never the token, which ShowClaudeToken does not read.
type StoredClaudeToken struct {
	Stored bool
	Since  time.Time
}

// ShowClaudeToken says whether owner has a Claude token kept, and since when.
func ShowClaudeToken(ctx context.Context, store ClaudeTokenStore, owner string) (StoredClaudeToken, error) {
	id, err := domain.ClaudeTokenSecretID(owner)
	if err != nil {
		return StoredClaudeToken{}, err
	}
	since, err := store.Created(ctx, id)
	switch {
	case errors.Is(err, secrets.ErrNotFound):
		return StoredClaudeToken{}, nil
	case err != nil:
		return StoredClaudeToken{}, fmt.Errorf("agentrun: read whether %s keeps a Claude token: %w", owner, err)
	}
	return StoredClaudeToken{Stored: true, Since: since}, nil
}

// SetClaudeToken keeps token as owner's Claude token, replacing any before it.
// The token's shape is checked before anything is written, and it travels
// only as a secrets.Value: no error or record here can spell it.
func SetClaudeToken(ctx context.Context, store ClaudeTokenStore, owner string, token secrets.Value) error {
	id, err := domain.ClaudeTokenSecretID(owner)
	if err != nil {
		return err
	}
	if err := domain.CheckClaudeToken(string(token)); err != nil {
		return err
	}
	if err := store.Put(ctx, id, token); err != nil {
		return fmt.Errorf("agentrun: keep %s's Claude token: %w", owner, err)
	}
	slog.InfoContext(ctx, "agentrun: kept a Claude token", "owner", owner, "secret", id)
	return nil
}

// DeleteClaudeToken destroys owner's Claude token.
func DeleteClaudeToken(ctx context.Context, store ClaudeTokenStore, owner string) error {
	id, err := domain.ClaudeTokenSecretID(owner)
	if err != nil {
		return err
	}
	if err := store.Delete(ctx, id); err != nil {
		return fmt.Errorf("agentrun: delete %s's Claude token: %w", owner, err)
	}
	slog.InfoContext(ctx, "agentrun: deleted a Claude token", "owner", owner, "secret", id)
	return nil
}
