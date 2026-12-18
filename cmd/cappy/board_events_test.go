package main

import (
	"testing"
	"time"

	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
)

// The worker streams every line it logs, and a board read is a walk of every
// worktree it watches, seconds long: read again on each line, the worker read
// its board continuously (2026-10-14). A line is no change to the board.
func TestALogLineDoesNotMakeTheBoardReadAgain(t *testing.T) {
	r := &boardReader{taken: time.Now()}
	r.saw(event{Kind: surfaceapi.EventLog})
	if r.taken.IsZero() {
		t.Fatal("a log line invalidated the board")
	}
	r.saw(event{Kind: surfaceapi.EventNotice})
	if !r.taken.IsZero() {
		t.Fatal("a notice did not invalidate the board")
	}
	// GitHub is read behind the worker's board, and this is its saying so.
	r.taken = time.Now()
	r.saw(event{Kind: surfaceapi.EventBoard})
	if !r.taken.IsZero() {
		t.Fatal("a pull-request reading did not invalidate the board")
	}
}
