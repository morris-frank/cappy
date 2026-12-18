package app

import (
	"context"
	"errors"
	"io"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// SliceInstruction is appended to the prompt of a launch handed its owner's
// slice, so the agent knows the directory exists and what is in it.
const SliceInstruction = "Your owner's meetings and the captures they cite, as cappy's corpus holds them for them alone, " +
	"are files under $" + domain.SliceEnv + ", removed when this run ends."

// SliceSource stages one owner's slice of identity-scoped custody, as
// `cappy-corpus serve`'s /slice answers the worker's own identity, in a fresh
// 0700 directory of the worker's under its data root.
type SliceSource interface {
	StageSlice(ctx context.Context, owner string) (StagedSlice, error)
}

// StagedSlice is a slice the worker holds: its files, their bytes back to back
// in that order, read as the owner's launch takes them, and Remove, which
// deletes the staging however the launch ended.
type StagedSlice struct {
	Files  []domain.SliceFile
	Bytes  io.Reader
	Remove func()
}

// errNoSliceSource is a worker with no corpus route configured.
var errNoSliceSource = errors.New("no corpus route is configured to fetch it from")

// slice stages req's owner's slice where req is an attributed saved task's
// launch run as its owner's user; every other launch — a shared task, a loop
// lane, a review, a chat dispatch, a workstation's — gets none, and nil.
// A fetch that failed is nil too, with the words its Notice says, so the task
// still launches and no empty directory reads as nothing found.
func (s Service) slice(ctx context.Context, req SessionRequest) (*StagedSlice, string) {
	if s.AsOwner == nil || req.SavedTask == "" || req.Owner == "" {
		return nil, ""
	}
	err := errNoSliceSource
	if s.AsOwner.Slices != nil {
		var staged StagedSlice
		if staged, err = s.AsOwner.Slices.StageSlice(ctx, req.Owner); err == nil {
			return &staged, ""
		}
	}
	return nil, "slice not fetched: " + err.Error()
}
