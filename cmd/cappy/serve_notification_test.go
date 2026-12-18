package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	notificationapp "github.com/morris-frank/cappy/internal/surface/notification/app"
)

type fakePoster struct {
	cards []notificationapp.Card
	err   error
}

func (f *fakePoster) Post(_ context.Context, c notificationapp.Card) error {
	f.cards = append(f.cards, c)
	return f.err
}

// Every Notice chat hands over is posted as the card the surface renders.
func TestEveryNoticeIsPostedAsItsCard(t *testing.T) {
	poster := &fakePoster{}
	sink := &noticeSink{desk: notificationapp.Notifier{Poster: poster}}
	notice := agentrun.Notice{Status: agentrun.NoticeSubmitted, Title: "submitted", Scope: "morris-frank/cappy", Body: "fix it"}
	_ = sink.Notify(context.Background(), notice)

	if len(poster.cards) != 1 || poster.cards[0] != notificationapp.Render(notice) {
		t.Errorf("posted %+v, want the one card Render draws", poster.cards)
	}
}

// A desk that refuses every card is one log line, however many runs follow.
func TestANotificationCentreThatRefusesIsSaidOnce(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	poster := &fakePoster{err: errors.New("refused")}
	sink := &noticeSink{desk: notificationapp.Notifier{Poster: poster}}
	for range 3 {
		_ = sink.Notify(context.Background(), agentrun.Notice{Status: agentrun.NoticeConcluded, Title: "done"})
	}

	if len(poster.cards) != 3 {
		t.Errorf("posted %d cards, want every notice still tried", len(poster.cards))
	}
	if got := strings.Count(buf.String(), "could not be posted"); got != 1 {
		t.Errorf("logged the refusal %d times, want once:\n%s", got, buf.String())
	}
}
