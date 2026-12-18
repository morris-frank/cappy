package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
)

// eventsPoll is how often the files the stream reports on are read again.
// NOTIFY, the questions and the header move on the scale of agent turns.
const eventsPoll = 5 * time.Second

// apiNotices is the stream as agentrun's Notifier port: chat's notices
// beside the board's flashes, and the wave as its own NOTIFY event, the
// words as they are.
type apiNotices struct{ events *surfaceapi.Broker }

func (s apiNotices) Notify(_ context.Context, n agentrun.Notice) error {
	if n.Status == agentrun.NoticeWave {
		if s.events != nil {
			s.events.Publish(surfaceapi.EventNotify, map[string]string{"text": n.Body})
		}
		return nil
	}
	publishNotice(s.events, n)
	return nil
}

// publishNotice draws a Notice as the stream carries it: what a toast says,
// and the session it is about where one is known, with what a client resumes
// it by — its directory, its tool and the profile directory it ran under, as
// the board's row already names them. Never the rest of the environment a
// resume carries.
func publishNotice(events *surfaceapi.Broker, n agentrun.Notice) {
	if events == nil {
		return
	}
	data := map[string]any{"status": n.Status, "title": n.Title, "scope": n.Scope, "body": n.Body}
	if r := n.Resume; r.Session != "" {
		data["session"] = r.Session
		if r.Dir != "" {
			data["dir"] = r.Dir
		}
		if len(r.Argv) > 0 {
			data["tool"] = r.Argv[0]
		}
		for _, kv := range r.Env {
			if dir, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok {
				data["config_dir"] = dir
			}
		}
	}
	if n.Question.Text != "" {
		data["question"] = n.Question.Text
	}
	events.Publish(surfaceapi.EventNotice, data)
}

// watchEvents publishes, until the returned stop, every log record this
// process writes and every change to NOTIFY, the open questions and the
// header's indicators. Each is read where the board reads it; the stream
// adds only "it changed".
func watchEvents(ctx context.Context, events *surfaceapi.Broker, burns *burnSources) (stop func()) {
	previous := slog.Default()
	slog.SetDefault(slog.New(logTee{Handler: previous.Handler(), events: events}))

	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		seen := eventState{questions: map[string]bool{}, burns: burns}
		seen.poll(ctx, events, true)
		ticker := time.NewTicker(eventsPoll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				seen.poll(ctx, events, false)
			}
		}
	}()
	return func() {
		cancel()
		<-done
		slog.SetDefault(previous)
	}
}

// eventState is what the stream last said, so it says only a change.
type eventState struct {
	notify     []byte
	questions  map[string]bool
	indicators []byte
	// pacing is the loop's state last read; nil is not read yet.
	pacing *workloopdomain.Pacing
	// burns are the burn's readers, kept across polls; nil reads afresh.
	burns *burnSources
}

// poll reads each source once. The first pass only learns what is there:
// a client connecting fetches the reads, and the stream is what happens
// after.
func (s *eventState) poll(ctx context.Context, events *surfaceapi.Broker, first bool) {
	if body, err := os.ReadFile(filepath.Join(workspaceapp.Root(), workloopdomain.NotifyFile)); err == nil && !bytes.Equal(body, s.notify) {
		if !first {
			_ = apiNotices{events: events}.Notify(ctx, agentrun.WaveNotice(string(body)))
		}
		s.notify = body
	}

	if p, err := pacingState().Read(ctx); err == nil {
		s.hold(ctx, events, p, time.Now())
	}

	if dirs, err := agentRunDirs(); err == nil {
		if open, err := newBoardQuestions(dirs.dataDir, nil, nil).OpenQuestions(ctx); err == nil {
			for _, q := range open {
				if !s.questions[q.ID] && !first {
					events.Publish(surfaceapi.EventQuestion, q)
				}
				s.questions[q.ID] = true
			}
		}
	}

	if reading, err := (boardBurn{read: func(ctx context.Context) burnReading { return burnRowsFrom(ctx, os.Getenv, s.burns) }}).Burn(ctx); err == nil || reading.PacingKnown {
		body, _ := json.Marshal(reading)
		if !bytes.Equal(body, s.indicators) {
			events.Publish(surfaceapi.EventIndicators, json.RawMessage(body))
			s.indicators = body
		}
	}
}

// hold says the operator's hold set or lifted, once, as the Notice every
// surface draws, whoever wrote it: `loop start batch --hold`, the header's
// button or the API's pacing row. The first reading only learns what is there.
func (s *eventState) hold(ctx context.Context, events *surfaceapi.Broker, p workloopdomain.Pacing, now time.Time) {
	if s.pacing != nil {
		if held, why, ok := p.HoldChange(*s.pacing, now); ok {
			_ = apiNotices{events: events}.Notify(ctx, agentrun.HoldNotice(held, why))
		}
	}
	s.pacing = &p
}

// logTee is the watch log on the stream: every record this process writes,
// as the log tab tails it, still written where it was going.
type logTee struct {
	slog.Handler
	events *surfaceapi.Broker
}

func (t logTee) Handle(ctx context.Context, r slog.Record) error {
	attrs := map[string]any{}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	t.events.Publish(surfaceapi.EventLog, map[string]any{
		"time": r.Time.UTC(), "level": r.Level.String(), "message": r.Message, "attrs": attrs,
	})
	return t.Handler.Handle(ctx, r)
}

func (t logTee) WithAttrs(attrs []slog.Attr) slog.Handler {
	return logTee{Handler: t.Handler.WithAttrs(attrs), events: t.events}
}

func (t logTee) WithGroup(name string) slog.Handler {
	return logTee{Handler: t.Handler.WithGroup(name), events: t.events}
}
