package app

import (
	"context"
	"errors"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// Reading how fast this machine has been spending, from the agent CLI's own
// transcripts. It is the counterpart of the rotation's measurement and
// deliberately not part of it: that asks the usage endpoint what one account has left, and
// this reads files already on disk and
// says what this desk has been doing. Joining them would make a board that
// cannot draw either half when the other is unavailable.
//
// Nothing here decides anything. The work loop's pacing reads these numbers
// and chooses, because the right answer on a Tuesday afternoon and on an empty
// weekend are different and no threshold knows which one it is looking at.

// ErrNoTranscriptSource reports a caller with nowhere to read transcripts
// from. It is an error rather than an empty reading for ReadBurn's reason: a
// caller handed zero units would pace as though the machine were free.
var ErrNoTranscriptSource = errors.New("agentrun: no transcript source")

// TranscriptSource is where the usage records come from. The implementation is
// internal/agentrun/adapter/transcript; it is declared here because this
// context is the consumer.
//
// It takes the moment to read back to rather than a duration, so the caller's
// clock is the only clock in the sentence — the domain's window and the
// source's are then provably the same one.
type TranscriptSource interface {
	Usage(ctx context.Context, since time.Time) ([]domain.Usage, error)
}

// ReadBurn reports the burn the transcripts imply at now.
//
// A source that failed is an error and never a zero: an unreadable transcript
// directory and an idle week produce the same count, and a caller handed zero
// would pace as though the machine were free. That is the same asymmetry
// Measure draws — no reading is not a reading of nothing.
func ReadBurn(ctx context.Context, source TranscriptSource, now time.Time) (domain.Burn, error) {
	if source == nil {
		return domain.Burn{}, ErrNoTranscriptSource
	}
	usage, err := source.Usage(ctx, now.Add(-domain.BurnWindow))
	if err != nil {
		return domain.Burn{}, err
	}
	return domain.BurnOf(usage, now), nil
}
