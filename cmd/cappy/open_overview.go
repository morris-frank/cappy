package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// overviewNotice is a notice about the overview, with what its session is
// resumed by.
type overviewNotice struct {
	Status, Session, Dir, Tool, Body string
	ConfigDir                        string `json:"config_dir"`
}

// overviewWaits hands every overview notice on the worker's stream to whoever
// is waiting for one: the overview runs on the worker, and the end of its
// first turn is said only there.
type overviewWaits struct {
	mu      sync.Mutex
	waiting map[chan overviewNotice]struct{}
}

// event is the launch's stream handler's share of an event.
func (o *overviewWaits) event(e event) {
	if e.Kind != surfaceapi.EventNotice {
		return
	}
	var n struct {
		overviewNotice
		Title string
	}
	if err := json.Unmarshal(e.Data, &n); err != nil || n.Title != "overview" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for c := range o.waiting {
		select {
		case c <- n.overviewNotice:
		default:
		}
	}
}

// listen answers the notices from now on, until stop closes them.
func (o *overviewWaits) listen() (<-chan overviewNotice, func()) {
	c := make(chan overviewNotice, 16)
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.waiting == nil {
		o.waiting = map[chan overviewNotice]struct{}{}
	}
	o.waiting[c] = struct{}{}
	return c, func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if _, open := o.waiting[c]; open {
			delete(o.waiting, c)
			close(c)
		}
	}
}

// overviewSession is the session the first running notice names, once a
// notice says its turn ended: resumed only then, because resuming a turn
// still running is two agents in one session. Nil where the stream closed
// first.
func overviewSession(notices <-chan overviewNotice) (*workspacedomain.AgentSession, error) {
	id := ""
	for n := range notices {
		switch {
		case n.Session == "":
		case id == "" && n.Status == string(agentrun.NoticeRunning):
			id = n.Session
		case n.Session != id:
		case n.Status == string(agentrun.NoticeFailed):
			return nil, fmt.Errorf("the overview's first turn failed on the worker")
		case n.Status == string(agentrun.NoticeConcluded):
			return &workspacedomain.AgentSession{
				Identity: agentlog.Identity{Harness: harnessOf(n.Tool), SessionID: n.Session}, Path: n.Dir, Dir: n.Dir,
				ConfigDir: n.ConfigDir, Live: workspacedomain.LivenessDead,
			}, nil
		}
	}
	return nil, nil
}

// harnessOf is the harness the agent tool a notice names writes its sessions
// with, the tool's own name where the registry binds none.
func harnessOf(tool string) agentlog.Harness {
	if h := agentrundomain.DefaultRegistry().Lookup(tool).Harness; h != "" {
		return h
	}
	return agentlog.Harness(tool)
}

// Overview asks the worker for one and, once its first turn has ended there,
// hands the board its session to open as e opens one. A desk with no stream
// to wait on hands it none, and the board says where it runs.
func (a workerActs) Overview(ready func(*workspacedomain.AgentSession, error)) error {
	if a.overviews == nil {
		go func() {
			_, err := a.w.write(context.Background(), "workspace-summarize")
			ready(nil, err)
		}()
		return nil
	}
	notices, stop := a.overviews.listen()
	go func() {
		defer stop()
		if _, err := a.w.write(context.Background(), "workspace-summarize"); err != nil {
			ready(nil, err)
			return
		}
		ready(overviewSession(notices))
	}()
	return nil
}
