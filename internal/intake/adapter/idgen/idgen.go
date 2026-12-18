// Package idgen implements internal/intake/app.IDGenerator by wrapping
// internal/platform/idgen.
package idgen

import (
	"fmt"

	"github.com/morris-frank/cappy/internal/intake/domain"
	platformidgen "github.com/morris-frank/cappy/internal/platform/idgen"
)

type Generator struct{}

func New() Generator { return Generator{} }

func (Generator) NewIntakeID() (domain.IntakeID, error) {
	id, err := platformidgen.New()
	if err != nil {
		return "", fmt.Errorf("intake: %w", err)
	}
	return domain.IntakeID(id), nil
}
