package main

import (
	"context"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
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

// describeInput names the file a run read, so the run becomes a derivation edge
// rather than an orphaned output.
//
// A file that cannot be hashed yields no inputs rather than an error. Being
// unable to describe the input is usually *why* the run failed, and a run must
// still be recordable when it is. A cancelled context is the same answer for
// the same reason, and it is checked rather than ignored because this used to
// go through a reader that checked it: an interrupted run still records, and
// hashing a file the operator has stopped waiting for is work nobody asked for.
func describeInput(ctx context.Context, path string) []runlogapp.Artifact {
	if ctx.Err() != nil {
		return nil
	}

	hash, err := contenthash.File(path)
	if err != nil {
		return nil
	}

	kind, mediaType, recognized := artifact.ByExtension(path)
	if !recognized {
		kind, mediaType = artifact.FallbackKind, artifact.FallbackMediaType
	}

	return []runlogapp.Artifact{{
		Ref: artifact.Ref{Kind: kind, Location: path, ContentHash: hash, MediaType: mediaType},
	}}
}
