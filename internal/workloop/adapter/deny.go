package adapter

import (
	"context"
	"fmt"
	"os"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// DenyFile reads domain.DenyFile. Unlike PlanFile, a file that is not there
// is an error and not an empty list: an absent plan starts nothing, while an
// absent denylist would launch everywhere.
type DenyFile struct{ Path string }

// Denylist reads and parses the file.
func (d DenyFile) Denylist(ctx context.Context) (domain.Denylist, error) {
	if err := ctx.Err(); err != nil {
		return domain.Denylist{}, err
	}
	text, err := os.ReadFile(d.Path)
	if err != nil {
		return domain.Denylist{}, fmt.Errorf("workloop: read %s: %w", d.Path, err)
	}
	return domain.ParseDenylist(string(text))
}
