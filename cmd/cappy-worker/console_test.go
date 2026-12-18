package main

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// TestTheCommandTreeConformsToTheCatalogue is cappy-worker's conformance walk: its
// command tree and the catalogue's cappy-worker rows must name the same set, each
// row the source of its command's summary, usage line and arity. Each other
// surface's half is the same check from the other side, beside that surface,
// because nothing may import a surface.
//
// The direction that matters most is a command registered without a catalogue
// entry: a capability no other surface can discover, and how the estate came
// to have three lists of what cappy answers to.
func TestTheCommandTreeConformsToTheCatalogue(t *testing.T) {
	if err := clitest.Conformance(console.Default(), console.SurfaceWorker, newRootCmd()); err != nil {
		t.Error(err)
	}
}
