// Package app holds intake's use cases and the ports they need. Time is
// deliberately not one of those ports: the caller reads the clock once at
// the composition root and passes it in.
package app

import "github.com/morris-frank/cappy/internal/intake/domain"

// IDGenerator mints IntakeIDs. Implemented by internal/intake/adapter/idgen,
// which wraps internal/platform/idgen — kept out of this package because
// minting needs randomness, and app ports should stay swappable for tests
// without pulling in a real generator.
type IDGenerator interface {
	NewIntakeID() (domain.IntakeID, error)
}
