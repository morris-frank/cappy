package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
)

// Unavailable keeps one JSON file per subscription whose credential was
// refused, named by the subscription. A later refusal replaces the mark: it is
// a position — until when — and not a history, which the run log holds.
type Unavailable struct {
	Dir string // e.g. DataDir()/unavailable
}

// Mark records u, replacing whatever was marked for its subscription.
func (s Unavailable) Mark(_ context.Context, u domain.Unavailable) error {
	if u.Name == "" || strings.ContainsAny(u.Name, `/\`) || strings.HasPrefix(u.Name, ".") {
		return fmt.Errorf("agentrun: %q is not a subscription name", u.Name)
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Replace(filepath.Join(s.Dir, u.Name+".json"), append(body, '\n'), 0o644)
}

// List reads every mark, expired or not; whether one still holds is the
// reader's clock's question. No directory is no marks.
func (s Unavailable) List(context.Context) ([]domain.Unavailable, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []domain.Unavailable
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		body, err := os.ReadFile(filepath.Join(s.Dir, e.Name()))
		if err != nil {
			return nil, err
		}
		var u domain.Unavailable
		if err := json.Unmarshal(body, &u); err != nil {
			return nil, fmt.Errorf("agentrun: read %s: %w", e.Name(), err)
		}
		out = append(out, u)
	}
	return out, nil
}
