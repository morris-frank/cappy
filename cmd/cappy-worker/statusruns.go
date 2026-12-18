package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter/transcript"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// The board's agent-runs screen, bound to the one thing it reads that the wave
// does not: the session transcript behind a recorded launch.
//
// The launches themselves are the wave's port and not a second one. Two
// readers over the run log would be free to disagree about which launches are
// recent, and the screen the operator turned to would be describing a
// different twenty runs from the one they turned from.

// runsTranscriptTurns is how much of a session the pane is handed. A screenful
// is tens of lines and a turn is usually several, so this is generous without
// being the whole file — which for a long session is tens of megabytes of
// somebody's working conversation held in memory for a pane.
const runsTranscriptTurns = 40

// runsTranscripts is tui.Transcripts over the profile directories the burn is
// already counted from.
//
// The same roots, for the same reason: those are the directories launches
// actually run under. A screen reading the vendor default while the rotation
// wrote somewhere else would find nothing and report every launch as having no
// transcript, which is the failure burnRoots exists to have stopped once.
type runsTranscripts struct{ reader *transcript.Reader }

func newRunsTranscripts() (runsTranscripts, bool) {
	roots := burnRoots(os.Getenv)
	if len(roots) == 0 {
		return runsTranscripts{}, false
	}
	return runsTranscripts{reader: transcript.New(roots...)}, true
}

// Transcript is the sessions tab's pane for a desk, by the session's id alone:
// the vendor names a session's file after it in whichever directory it ran,
// so no directory or window is asked for. None filed is an empty path.
func (apiWorker) Transcript(ctx context.Context, session string) (surfaceapi.Answer, error) {
	transcripts, ok := newRunsTranscripts()
	if !ok {
		return surfaceapi.Answer{}, fmt.Errorf("%w: this worker has no profile directory to read a transcript from", surfaceapi.ErrUnavailable)
	}
	path, found := transcripts.reader.Locate(agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: session}, "", time.Time{}, time.Time{})
	if !found {
		return surfaceapi.Answer{
			Summary: "no transcript is filed under " + session,
			Data:    map[string]any{surfaceapi.TranscriptPath: "", surfaceapi.TranscriptTurns: []agentlog.Turn{}},
		}, nil
	}
	tail, err := tailOf(path)
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	return surfaceapi.Answer{
		Summary: fmt.Sprintf("%d turns of %s", len(tail.Turns), session),
		Data:    map[string]any{surfaceapi.TranscriptPath: tail.Path, surfaceapi.TranscriptTurns: tail.Turns},
	}, nil
}

// tailOf reads a transcript's tail into the pane's shape.
func tailOf(path string) (tui.Transcript, error) {
	turns, err := transcript.Tail(path, runsTranscriptTurns)
	if err != nil {
		return tui.Transcript{}, err
	}
	return tui.Transcript{Path: path, Turns: turns}, nil
}

// loopPassOf reports which of the work loop's passes a launch was, from the
// About its run records, and nothing for a launch recorded before that field
// existed: unknown, never read out of the summary.
//
// What it cannot report is the thing a reader most wants: whether a launch was
// a WAVE's. A wave's lanes carry no About at all — deliberately, and argued in
// AGENTS.md at the wave screen — so a lane, a chat dispatch and a board review
// are indistinguishable here. Marking only the passes is the honest half; the
// alternative is a screen that calls everything unmarked "not the work loop",
// which is a claim nothing measured.
func loopPassOf(launch *runlogdomain.Launch) string {
	if launch == nil {
		return ""
	}
	for _, agent := range workloopdomain.PassAgents() {
		if launch.About == agent {
			return agent
		}
	}
	return ""
}
