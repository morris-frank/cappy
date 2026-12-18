package main

import (
	"context"
	"encoding/json"
	"log/slog"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// deskResearch is the menu's Research…: the question is the active worker's
// workspace-research row, which answers once the agent is running, and the
// answer is a notification on this desk — the session it runs as, or the
// worker's words for why it would not start. Nothing is said about the run
// after that here; its end is the worker's notice, as every run's is.
type deskResearch struct {
	w *worker
	// notices posts the card; nil is a desk with no notification centre,
	// where the log line is all there is.
	notices agentrun.Notifier
}

func (r deskResearch) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		d := desk()
		d.Research = menubar.Research{Start: r.start}
		return d
	}
}

func (r deskResearch) start(ctx context.Context, question string) {
	n := agentrun.Notice{Status: agentrun.NoticeSubmitted, Title: "research"}
	ans, err := r.w.write(ctx, "workspace-research", question)
	if err != nil {
		slog.WarnContext(ctx, "desk: research not started", "err", err)
		n.Status, n.Body = agentrun.NoticeRefused, err.Error()
	} else {
		var data map[string]any
		_ = json.Unmarshal(ans.Data, &data)
		session, _ := data[surfaceapi.ResearchSession].(string)
		n.Scope, _ = data[surfaceapi.ResearchScope].(string)
		n.Body = ans.Summary
		if session != "" {
			n.Body = "session " + session
		}
	}
	if r.notices != nil {
		_ = r.notices.Notify(ctx, n)
	}
}
