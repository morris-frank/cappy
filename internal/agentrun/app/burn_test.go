package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

type transcripts struct {
	since time.Time
	usage []domain.Usage
	err   error
}

func (t *transcripts) Usage(_ context.Context, since time.Time) ([]domain.Usage, error) {
	t.since = since
	return t.usage, t.err
}

// A source that failed is an error and never a zero: zero units and an
// unreadable transcript directory would pace identically, and only one of them
// means the machine is free.
func TestAFailedReadingIsNotAnIdleDesk(t *testing.T) {
	_, err := agentrun.ReadBurn(context.Background(), &transcripts{err: errors.New("denied")}, time.Now())
	if err == nil {
		t.Fatal("a source that failed produced a reading")
	}
	if _, err := agentrun.ReadBurn(context.Background(), nil, time.Now()); !errors.Is(err, agentrun.ErrNoTranscriptSource) {
		t.Errorf("err = %v, want the missing source named", err)
	}
}

// The window the source is asked for and the window the arithmetic uses are
// the same one, from the caller's own clock.
func TestTheSourceIsAskedForExactlyTheWindowTheBurnIsAbout(t *testing.T) {
	now := time.Date(2026, 9, 18, 12, 0, 0, 0, time.UTC)
	source := &transcripts{usage: []domain.Usage{{At: now.Add(-time.Minute), InputTokens: 10}}}

	burn, err := agentrun.ReadBurn(context.Background(), source, now)
	if err != nil {
		t.Fatalf("ReadBurn: %v", err)
	}
	if !source.since.Equal(now.Add(-domain.BurnWindow)) {
		t.Errorf("asked for records since %v, want %v", source.since, now.Add(-domain.BurnWindow))
	}
	if burn.LastHour != 10 {
		t.Errorf("last hour = %d, want the one record", burn.LastHour)
	}
}
