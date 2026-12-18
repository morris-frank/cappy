package main

import (
	runlogidgen "github.com/morris-frank/cappy/internal/runlog/adapter/idgen"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
)

// newRecorder wires the run recorder every recording command shares. The store
// directory is resolved here rather than inside the adapter because reading the
// environment is a composition-root job, and because it is the one place that
// can fail before any work has been done — a command that cannot record should
// find that out before it spends a network round trip, not after.
func newRecorder() (*runlogapp.Recorder, error) {
	store, err := dataStore()
	if err != nil {
		return nil, err
	}
	return runlogapp.NewRecorder(runlogidgen.New(), runstore.New(store)), nil
}
