package main

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// TestTheCommandTreeConformsToTheCatalogue is cappy-corpus's conformance walk,
// and it is why the split needed a new Surface rather than a binary sharing
// SurfaceWorker: Conformance compares sets in both directions, so two
// binaries both reporting themselves as one surface would each be told they
// claim every verb the other routes, permanently.
//
// It is also the gate that catches the failure cli.OperationCmd's own comment
// calls unreachable: that function panics at construction on an operation the
// catalogue does not carry, and "unreachable" is true only while a conformance
// walk exists to fail first.
func TestTheCommandTreeConformsToTheCatalogue(t *testing.T) {
	if err := clitest.Conformance(console.Default(), console.SurfaceCorpus, newRootCmd()); err != nil {
		t.Error(err)
	}
}
