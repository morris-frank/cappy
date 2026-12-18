package main

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// TestTheCommandTreeConformsToTheCatalogue is cappy's conformance walk: its
// command tree and the catalogue's cappy rows must name the same set, each row
// the source of its command's summary, usage line and arity, so `cappy --help`
// and a chat menu cannot describe one operation two ways.
func TestTheCommandTreeConformsToTheCatalogue(t *testing.T) {
	if err := clitest.Conformance(console.Default(), console.SurfaceCappy, newRootCmd()); err != nil {
		t.Error(err)
	}
}
