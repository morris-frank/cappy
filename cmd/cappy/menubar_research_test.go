package main

import (
	"context"
	"strings"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

type heldNotices []agentrun.Notice

func (h *heldNotices) Notify(_ context.Context, n agentrun.Notice) error {
	*h = append(*h, n)
	return nil
}

// Research… is the worker's workspace-research row with the question as
// typed, and says how it went in a notification: the session it runs as, or
// the worker's words for why it did not start.
func TestResearchStartsTheWorkersRowAndNotifiesEitherWay(t *testing.T) {
	f := newFakeWorker(t)
	f.answer("workspace-research", map[string]any{surfaceapi.ResearchSession: "s-42", surfaceapi.ResearchScope: "acme/notes"})
	var notices heldNotices
	start := deskResearch{w: f.worker, notices: &notices}.with(func() menubar.Desk { return menubar.Desk{} })().Research.Start

	start(t.Context(), "who sells biologicals in Kenya?")
	if got := f.calls("workspace-research"); len(got) != 1 || !strings.Contains(string(got[0].body), `"who sells biologicals in Kenya?"`) {
		t.Fatalf("workspace-research heard %+v, want the question", got)
	}
	if len(notices) != 1 || notices[0].Status != agentrun.NoticeSubmitted || notices[0].Scope != "acme/notes" || !strings.Contains(notices[0].Body, "s-42") {
		t.Errorf("notified %+v, want the run's session in acme/notes", notices)
	}

	f.refuse("workspace-research", 503, "knowledge_repository is unset")
	start(t.Context(), "soil carbon markets")
	if len(notices) != 2 || notices[1].Status != agentrun.NoticeRefused || !strings.Contains(notices[1].Body, "knowledge_repository is unset") {
		t.Errorf("notified %+v, want the worker's refusal in words", notices)
	}
}
