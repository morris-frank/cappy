// Package idgen implements internal/runlog/app.IDGenerator by wrapping
// internal/platform/idgen.
package idgen

import (
	"fmt"

	platformidgen "github.com/morris-frank/cappy/internal/platform/idgen"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

type Generator struct{}

func New() Generator { return Generator{} }

func (Generator) NewRunID() (domain.RunID, error) {
	id, err := platformidgen.New()
	if err != nil {
		return "", fmt.Errorf("runlog: %w", err)
	}
	return domain.RunID(id), nil
}

func (Generator) NewArtifactRefID() (domain.ArtifactRefID, error) {
	id, err := platformidgen.New()
	if err != nil {
		return "", fmt.Errorf("runlog: %w", err)
	}
	return domain.ArtifactRefID(id), nil
}
