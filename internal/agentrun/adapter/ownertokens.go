package adapter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// StoredClaudeTokens implements app.OwnerTokens: every stored Claude token,
// each with a 0700 config directory of its own under Root, made on read.
// Store is the concrete store claude_token.go writes; rejected: an interface
// over its List and Access, with one implementation and no test double.
type StoredClaudeTokens struct {
	Store *secrets.SecretManager
	Root  string
}

func (s StoredClaudeTokens) OwnerTokens(ctx context.Context) ([]app.OwnerToken, error) {
	ids, err := s.Store.List(ctx, domain.ClaudeTokenSecretPrefix)
	if err != nil {
		return nil, err
	}
	var out []app.OwnerToken
	for _, id := range ids {
		owner, ok := domain.ClaudeTokenOwner(id)
		if !ok {
			continue
		}
		token, err := s.Store.Access(ctx, id)
		switch {
		case errors.Is(err, secrets.ErrNotFound):
			// Deleted between the list and the read: gone, as the next read says.
			continue
		case err != nil:
			return nil, err
		}
		dir := filepath.Join(s.Root, strings.TrimPrefix(id, domain.ClaudeTokenSecretPrefix))
		if err := ownerOnlyDir(dir); err != nil {
			return nil, err
		}
		out = append(out, app.OwnerToken{Owner: owner, Token: token, ConfigDir: dir})
	}
	return out, nil
}

// ownerOnlyDir makes dir and its parent 0700, tightening either if it exists.
func ownerOnlyDir(dir string) error {
	for _, d := range []string{filepath.Dir(dir), dir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("agentrun: config directory: %w", err)
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return fmt.Errorf("agentrun: config directory: %w", err)
		}
	}
	return nil
}
