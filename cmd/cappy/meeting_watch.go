package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/morris-frank/cappy/internal/platform/config"
)

// meetingPollFloor is how often the desk asks serve for new meetings at
// most, whatever [fetch] poll_seconds says: each ask can start a whole-vault
// render, and desks polling every minute or less held Cloud SQL near full
// CPU through every working day (2026-12-08).
const meetingPollFloor = 15 * time.Minute

// serveMeetings brings a new hosted meeting or note to this desk while it
// runs: every interval it is `cappy capture render`'s sync, as the signed-in
// dev, so serve's MayRead alone decides what arrives, and only what changed
// since the last pass is sent. No new transport and no credential of the
// worker's: a serve that is unreachable or a dev not signed in is one log
// line a pass, and the desk runs on.
func serveMeetings(ctx context.Context, getenv func(string) string) {
	tick := time.NewTicker(meetingPollEvery())
	defer tick.Stop()
	for {
		pollVault(ctx, getenv)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// pollVault is one sync, logged in one line when it writes, removes or fails.
func pollVault(ctx context.Context, getenv func(string) string) {
	result, err := func() (vaultResult, error) {
		root, err := projectionRoot()
		if err != nil {
			return vaultResult{}, err
		}
		return accountVault(ctx, root, getenv, 0)
	}()
	switch {
	case ctx.Err() != nil:
	case err != nil:
		slog.InfoContext(ctx, "desk: the vault was not synced this pass", "err", err)
	case len(result.Written)+len(result.Removed)+len(result.Failed) > 0:
		slog.InfoContext(ctx, "desk: vault synced", "summary", result.summary())
	}
}

// meetingPollEvery is [fetch] poll_seconds, never under meetingPollFloor.
func meetingPollEvery() time.Duration {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return meetingPollFloor
	}
	return max(meetingPollFloor, time.Duration(cfg.Fetch.PollSeconds)*time.Second)
}
