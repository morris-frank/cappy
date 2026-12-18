package main

import (
	"encoding/json"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
)

// The stream is a Notifier like every other push surface: a Notice is a
// notice event, and a wave is the NOTIFY event it always was, its words as
// they are.
func TestTheStreamCarriesANoticeAndAWaveThroughTheNotifierPort(t *testing.T) {
	events := surfaceapi.NewBroker(8)
	_, _, live, stop := events.Subscribe(0)
	defer stop()
	var surface agentrun.Notifier = apiNotices{events: events}
	_ = surface.Notify(t.Context(), agentrun.Notice{Status: agentrun.NoticeConcluded, Title: "done"})
	_ = surface.Notify(t.Context(), agentrun.WaveNotice("Lane J - done\n"))

	backlog := []surfaceapi.Event{<-live, <-live}
	if len(backlog) != 2 || backlog[0].Kind != surfaceapi.EventNotice || backlog[1].Kind != surfaceapi.EventNotify {
		t.Fatalf("published %+v, want a notice and then a notify", backlog)
	}
	var wave struct{ Text string }
	if err := json.Unmarshal(backlog[1].Data, &wave); err != nil || wave.Text != "Lane J - done\n" {
		t.Errorf("the notify event carries %s (%v), want NOTIFY's words", backlog[1].Data, err)
	}
}

// An operator's hold set and lifted is one Notice each, carrying its length
// and why, and a state read again unchanged says nothing.
func TestAHoldSetAndLiftedIsOneNoticeEach(t *testing.T) {
	events := surfaceapi.NewBroker(8)
	_, _, live, stop := events.Subscribe(0)
	defer stop()
	now := time.Now()
	var open workloopdomain.Pacing
	held := open.OperatorHold(now, 30*time.Minute, "deploying")
	seen := eventState{}
	for _, p := range []workloopdomain.Pacing{open, open, held, held, held.Lift(), held.Lift()} {
		seen.hold(t.Context(), events, p, now)
	}

	var notices []map[string]string
	for len(live) > 0 {
		event := <-live
		var n map[string]string
		_ = json.Unmarshal(event.Data, &n)
		notices = append(notices, n)
	}
	if len(notices) != 2 {
		t.Fatalf("published %v, want one notice for the hold and one for its lift", notices)
	}
	if notices[0]["status"] != "hold" || notices[0]["body"] != "held for 30m: deploying" {
		t.Errorf("the hold's notice is %v, want its length and why", notices[0])
	}
	if notices[1]["status"] != "hold" || notices[1]["title"] != "Loop hold lifted" {
		t.Errorf("the lift's notice is %v, want the hold lifted", notices[1])
	}
}
