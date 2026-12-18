package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"

	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// newWorkerCmd is `cappy worker [name]`: bare, the workers and which one
// cappy sends to; named, send there from now on. The one write is cappy's
// choice; the worker is only asked whether it is there.
func newWorkerCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "worker")
	cmd.Long = "List config.toml's [[workers]], marking the one cappy sends to, or name one\n" +
		"to send to it from now on — every verb, the desk and an open launch follow.\n" +
		"The switch writes only cappy's choice: it stops no worker and moves no work.\n" +
		"A worker that is not answering is said, and still chosen."
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		w, err := newWorker(os.Getenv)
		if err != nil {
			return err
		}
		out := theme.NewPlainWriter(cmd.OutOrStdout())
		lines := theme.CLI(cmd.Context(), "cappy", cmd.OutOrStdout())
		if len(args) == 0 {
			active := w.workers.active()
			rows := make([][]theme.Cell, 0, len(w.workers.listed))
			for _, t := range w.workers.listed {
				mark := ""
				if t.name == active.name {
					mark = "active"
				}
				rows = append(rows, []theme.Cell{{Text: t.name}, {Text: t.base.String()}, {Text: reachWords(w.probe(cmd.Context(), t))}, {Text: mark}})
			}
			for _, record := range lines.Records(rows, true) {
				cli.Writef(out, "%s\n", record)
			}
			return nil
		}
		t, err := w.workers.switchTo(args[0])
		if err != nil {
			return err
		}
		cli.Writef(out, "%s\n", lines.Note("cappy", switchedWords(t, w.probe(cmd.Context(), t))))
		return nil
	}
	return cmd
}

// probe asks t whether it is there and records the answer: any HTTP answer
// is a worker answering, since the question is reach and not permission.
func (w *worker) probe(ctx context.Context, t workerTarget) launchpadapp.WorkerReach {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.base.String()+surfaceapi.Prefix+"/", nil)
	if err != nil {
		return launchpadapp.ReachUnknown
	}
	resp, err := w.send(req, t)
	if err != nil {
		if errors.Is(err, errWorkerUnreachable) {
			return launchpadapp.ReachSilent
		}
		return launchpadapp.ReachUnknown
	}
	_ = resp.Body.Close()
	return launchpadapp.ReachAnswering
}

func reachWords(r launchpadapp.WorkerReach) string {
	switch r {
	case launchpadapp.ReachAnswering:
		return "answering"
	case launchpadapp.ReachSilent:
		return "not answering"
	}
	return "unknown"
}

func switchedWords(t workerTarget, r launchpadapp.WorkerReach) string {
	switch r {
	case launchpadapp.ReachSilent:
		return fmt.Sprintf("now sending to %s, but %s is not answering at %s", t.name, t.name, t.base)
	case launchpadapp.ReachUnknown:
		return fmt.Sprintf("now sending to %s; whether it answers is unknown", t.name)
	}
	return "now sending to " + t.name
}

// workerSwitch is the switch as the board's header button presses it: each reads where cappy sends without asking the network,
// and a switch moves to the next listed worker, then asks it once.
type workerSwitch struct {
	w      *worker
	boards *boardReader
}

// Workers implements tui.WorkerSwitch.
func (s workerSwitch) Workers(context.Context) (tui.WorkerReading, error) {
	t := s.w.workers.active()
	r := tui.WorkerReading{Active: t.name, Next: s.w.workers.next().name, Pinned: s.w.workers.pinned, Local: t.local(), Reach: tuiReach(s.w.reachOf(t))}
	if len(s.w.workers.listed) < 2 {
		r.Next = ""
	}
	if s.boards != nil {
		if b, err := s.boards.read(context.Background()); err == nil {
			r.Chat = b.Snapshot.Chat
		}
	}
	return r, nil
}

// SwitchTo implements tui.WorkerSwitch.
func (s workerSwitch) SwitchTo(ctx context.Context, name string) (tui.WorkerReading, error) {
	t, err := s.w.workers.switchTo(name)
	if err != nil {
		return tui.WorkerReading{}, err
	}
	s.w.probe(ctx, t)
	if s.boards != nil {
		s.boards.invalidate()
	}
	return s.Workers(ctx)
}

func tuiReach(r launchpadapp.WorkerReach) tui.Reach {
	switch r {
	case launchpadapp.ReachAnswering:
		return tui.ReachAnswering
	case launchpadapp.ReachSilent:
		return tui.ReachSilent
	}
	return tui.ReachUnknown
}
