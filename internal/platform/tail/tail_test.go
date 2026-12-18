package tail_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/tail"
)

func TestOutputInsideTheWindowIsReturnedVerbatim(t *testing.T) {
	w := tail.New(64)
	mustWrite(t, w, "first line\n")
	mustWrite(t, w, "second line\n")

	if got, want := w.Text(), "first line\nsecond line\n"; got != want {
		t.Errorf("Text() = %q, want %q", got, want)
	}
	if w.Dropped() {
		t.Error("Dropped() is true for output that fitted; a caller would tell the reader lines are missing that are not")
	}
}

func TestTheWindowKeepsTheENDOfTheStream(t *testing.T) {
	// An agent's failure is on its last lines, so a tail that kept the first
	// bytes would report the part nobody needs and drop the part they do.
	w := tail.New(20)
	for i := 1; i <= 20; i++ {
		mustWrite(t, w, fmt.Sprintf("line %d\n", i))
	}

	got := w.Text()
	if !strings.Contains(got, "line 20") {
		t.Errorf("Text() = %q, want it to end with the most recent output", got)
	}
	if strings.Contains(got, "line 1\n") {
		t.Errorf("Text() = %q, want the oldest output dropped, not the newest", got)
	}
	if len(got) > 20 {
		t.Errorf("Text() is %d bytes, want at most the 20-byte window", len(got))
	}
}

func TestDroppingIsReported(t *testing.T) {
	w := tail.New(8)
	mustWrite(t, w, "12345678")
	if w.Dropped() {
		t.Error("Dropped() is true for a stream that exactly filled the window and lost nothing")
	}
	mustWrite(t, w, "9")
	if !w.Dropped() {
		t.Error("Dropped() is false after the window overran; a partial tail presented as whole reads as an agent that did nothing")
	}
}

func TestATruncatedTailStartsAtALineBoundary(t *testing.T) {
	w := tail.New(16)
	mustWrite(t, w, "a long first line that will not survive\nkept\n")

	if got, want := w.Text(), "kept\n"; got != want {
		t.Errorf("Text() = %q, want %q: the fragment of a dropped line reads as a whole line", got, want)
	}
}

func TestOneLineLongerThanTheWindowIsStillReported(t *testing.T) {
	// Dropping to the first newline would leave nothing here, and "no output"
	// is a different claim from "a lot of output, none of it on a line break".
	w := tail.New(8)
	mustWrite(t, w, strings.Repeat("x", 40))

	if got, want := w.Text(), strings.Repeat("x", 8); got != want {
		t.Errorf("Text() = %q, want %q", got, want)
	}
	if !w.Dropped() {
		t.Error("Dropped() is false for a line the window could not hold")
	}
}

func TestNothingWrittenIsEmptyAndUndropped(t *testing.T) {
	w := tail.New(32)
	if got := w.Text(); got != "" {
		t.Errorf("Text() = %q, want empty for a stream that never wrote", got)
	}
	if w.Dropped() {
		t.Error("Dropped() is true for a stream that never wrote")
	}
}

func TestWriteNeverFailsAndAlwaysConsumesTheWholeChunk(t *testing.T) {
	// A short write or an error is what a pipe copier reports as a broken
	// pipe, which would kill the agent over the size of its own logs.
	w := tail.New(4)
	chunk := []byte("far more than four bytes")
	n, err := w.Write(chunk)
	if err != nil {
		t.Errorf("Write returned %v, want nil: a log sink must not be able to stop the work it describes", err)
	}
	if n != len(chunk) {
		t.Errorf("Write consumed %d of %d bytes; a pipe copier reads a short write as a failure", n, len(chunk))
	}
}

func TestTheCallersBufferIsNotAliased(t *testing.T) {
	// os/exec reuses one read buffer for every chunk it copies off the pipe,
	// so retaining the caller's slice would rewrite the tail behind us.
	w := tail.New(16)
	chunk := []byte("kept\n")
	mustWriteBytes(t, w, chunk)
	copy(chunk, "GONE\n")

	if got, want := w.Text(), "kept\n"; got != want {
		t.Errorf("Text() = %q, want %q", got, want)
	}
}

func TestConcurrentWritesAndReadsAreSafe(t *testing.T) {
	// Run under -race: os/exec drains the pipe from its own goroutine while
	// the process-exit callback reads the tail.
	w := tail.New(128)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := range 32 {
				_, _ = fmt.Fprintf(w, "writer %d chunk %d\n", i, j)
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 64 {
			_ = w.Text()
			_ = w.Dropped()
		}
	}()
	wg.Wait()

	if len(w.Text()) > 128 {
		t.Errorf("Text() is %d bytes after concurrent writes, want at most the 128-byte window", len(w.Text()))
	}
}

func mustWrite(t *testing.T, w *tail.Writer, s string) {
	t.Helper()
	mustWriteBytes(t, w, []byte(s))
}

func mustWriteBytes(t *testing.T, w *tail.Writer, p []byte) {
	t.Helper()
	if _, err := w.Write(p); err != nil {
		t.Fatalf("Write(%q): %v", p, err)
	}
}
