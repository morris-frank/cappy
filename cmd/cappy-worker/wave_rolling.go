package main

import (
	"context"
	"os"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	workloopadapter "github.com/morris-frank/cappy/internal/workloop/adapter"
	workloop "github.com/morris-frank/cappy/internal/workloop/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
)

// The supervisor's two bindings here: the run log as its Ends, and the refill
// `wave --refill` is. The supervisor itself is wave_chain.go's Chain.

// runEnds is workloop's Ends over the run log's agent launches: one End per
// branch a launch's git refs name, which is how a lane's exit is learnt
// without being its parent.
type runEnds struct{ reader runlogapp.Reader }

func newRunEnds() (runEnds, error) {
	store, err := dataStore()
	if err != nil {
		return runEnds{}, err
	}
	return runEnds{reader: runstore.New(store)}, nil
}

func (r runEnds) Ends(ctx context.Context) ([]workloopdomain.End, error) {
	runs, err := r.reader.ListRuns(ctx)
	if err != nil {
		return nil, err
	}
	var ends []workloopdomain.End
	for _, run := range runs {
		if run.Tool != agentrun.ToolAgentLaunch {
			continue
		}
		for _, ref := range run.GitRefs {
			if ref.Branch != "" {
				ends = append(ends, workloopdomain.End{Branch: ref.Branch, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt})
			}
		}
	}
	return ends, nil
}

// waveRefill fills the free slots beside the ledger's live flights, each with
// a one-lane wave of this binary detached into its own session.
func waveRefill(ctx context.Context, service workloop.Service, project, plan, from string) (workloop.Wave, error) {
	self, err := os.Executable()
	if err != nil {
		return workloop.Wave{}, err
	}
	logDir := loopLogDir()
	lanes := workloopadapter.LaneStarter{
		Argv:   append([]string{self, "loop", "start", "batch", "--project", project, "--plan", plan}, fromFlag(from)...),
		Dir:    project,
		LogDir: logDir,
	}
	return service.Refill(ctx, workloopadapter.FlightFile{Dir: logDir}, lanes)
}
