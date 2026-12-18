package main

import (
	"context"
	"log/slog"
	"sync"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/surface/notification/adapter/usernotifications"
	notificationapp "github.com/morris-frank/cappy/internal/surface/notification/app"
)

// desktopNotices is the notification surface over the worker's notice
// events: every Notice the worker publishes is drawn on this desk's notification
// centre, a wave as its card. A desk with no macOS is one
// log line and a nil Notifier, which agentrun's Notifiers skips.
func desktopNotices(ctx context.Context) agentrun.Notifier {
	poster, err := usernotifications.New()
	if err != nil {
		slog.InfoContext(ctx, "desk: no macOS notification centre", "err", err)
		return nil
	}
	return &noticeSink{desk: notificationapp.Notifier{Poster: poster}}
}

// noticeSink posts each Notice, a wave included, and says once, never per notice, that posting
// failed: a card nobody saw costs the desk nothing, and a log line per agent run
// would bury the lines that matter. A withheld permission reaches here from
// Cappy.app and never from osascript, which reports it as success (argued at
// each adapter).
type noticeSink struct {
	desk   notificationapp.Notifier
	failed sync.Once
}

func (s *noticeSink) Notify(ctx context.Context, n agentrun.Notice) error {
	if err := s.desk.Notify(ctx, n); err != nil {
		s.failed.Do(func() {
			slog.WarnContext(ctx, "desk: a notification could not be posted", "err", err)
		})
	}
	return nil
}
