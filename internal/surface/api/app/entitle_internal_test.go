package app

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/console"
)

// A table entry naming no catalogue row would grant nothing and read as if it
// did; a renamed row would silently become the operator's.
func TestEveryEntitledRowIsACatalogueRow(t *testing.T) {
	for name := range rowEntitlements {
		if _, ok := console.Default().Lookup(name); !ok {
			t.Errorf("%s is entitled and is no catalogue row", name)
		}
	}
}
