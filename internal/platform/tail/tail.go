// Package tail keeps the last of a stream nobody is watching go past.
//
// It exists for the case where a process writes more than a reader can be
// given and the end is the part that matters: an agent's output reported back
// into a chat message, where the interesting lines are the ones nearest the
// exit. The alternative cappy shipped until now was to discard the stream
// entirely — internal/agentrun/app's SessionRequest documents a nil writer as
// "what a daemon wants" — which is how a chat-launched agent came to answer
// with one emoji and nothing else.
//
// It is here rather than in the surface that needed it first because retaining
// the end of a stream is a technical capability and knows nothing about chat,
// agents or projects: a Writer is an io.Writer and a string, and the caller
// owns every decision about what to do with either.
package tail

import "sync"

// Writer is an io.Writer that retains at most the last max bytes written to
// it and discards the rest.
//
// Write never fails and never blocks on anything but its own lock. That is the
// point rather than a convenience: this sits under a subprocess's stdout, and
// an error returned from here would surface as a broken pipe in the agent
// rather than as a shorter report — a log sink must not be able to kill the
// work it is describing.
//
// It is safe for concurrent use. A caller reads it from the goroutine that
// observes the process's exit while os/exec may still be draining the pipe,
// so the two really can overlap.
type Writer struct {
	mu      sync.Mutex
	max     int
	buf     []byte
	dropped bool
}

// New returns a Writer retaining the last max bytes. A max of zero or less
// retains nothing and still reports what it dropped, so a caller that has
// switched the tail off says "output discarded" rather than "no output".
func New(max int) *Writer {
	if max < 0 {
		max = 0
	}
	return &Writer{max: max}
}

// Write implements io.Writer. It always reports the whole of p consumed,
// whether or not the bytes were kept: the caller is a pipe copier, and a short
// write is an error to it.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if len(p) >= w.max {
		// This write alone fills the window, so nothing already held can
		// survive it.
		if len(w.buf) > 0 || len(p) > w.max {
			w.dropped = true
		}
		// Copied rather than aliased: p belongs to the caller, and os/exec
		// reuses its read buffer for the next chunk off the pipe.
		w.buf = append(w.buf[:0], p[len(p)-w.max:]...)
		return len(p), nil
	}

	w.buf = append(w.buf, p...)
	if overrun := len(w.buf) - w.max; overrun > 0 {
		w.buf = append(w.buf[:0], w.buf[overrun:]...)
		w.dropped = true
	}
	return len(p), nil
}

// Text returns the retained tail, starting at a line boundary.
//
// A window that overran begins mid-line, and a fragment reads as a whole line
// to anyone who was not counting bytes — so the partial first line is dropped,
// but only while doing so leaves something behind. A single line longer than
// the window is reported as its own tail rather than as nothing at all.
func (w *Writer) Text() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.dropped {
		return string(w.buf)
	}
	for i, b := range w.buf {
		if b == '\n' && i+1 < len(w.buf) {
			return string(w.buf[i+1:])
		}
	}
	return string(w.buf)
}

// Dropped reports whether anything written was discarded, so a caller can say
// so. A tail presented as if it were the whole output is a worse answer than
// no output: it invites a reader to conclude the agent did nothing before the
// lines they can see.
func (w *Writer) Dropped() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dropped
}
