package app

import (
	"bytes"
	"errors"
	"io"
	"sync"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// ErrSessionOver is Send's answer once nothing reads the session's input: its
// turn ended or its process exited. The caller's next move is a resume.
var ErrSessionOver = errors.New("agentrun: the session is over; nothing reads its input")

// Steer is a running session's stdin, held open for the life of its turn: a
// message sent is the session's next user input, taken at its next step.
// It is the process's stdin as an io.Reader, and it never blocks a sender.
type Steer struct {
	mu     sync.Mutex
	ready  *sync.Cond
	queued []byte
	closed bool
}

func newSteer() *Steer {
	s := &Steer{}
	s.ready = sync.NewCond(&s.mu)
	return s
}

// Send writes text to the session as its next user input, or answers
// ErrSessionOver where the session has stopped reading.
func (s *Steer) Send(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSessionOver
	}
	s.queued = append(s.queued, domain.StreamUserMessage(text)...)
	s.ready.Broadcast()
	return nil
}

// Read is the process's side. What was sent before the close is still read,
// so a Send that answered nil is never lost to the result racing it.
func (s *Steer) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.queued) == 0 && !s.closed {
		s.ready.Wait()
	}
	if len(s.queued) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.queued)
	s.queued = s.queued[n:]
	return n, nil
}

func (s *Steer) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.ready.Broadcast()
}

// resultOutput turns a steered session's stream-json stdout back into what
// the text format printed — each turn's result — and closes its input on the
// first one, since the CLI otherwise outlives its result waiting for more.
// A line that is not stream-json passes through, so nothing an agent printed
// is dropped for being unexpected.
type resultOutput struct {
	dst     io.Writer
	steer   *Steer
	pending []byte
}

func (r *resultOutput) Write(p []byte) (int, error) {
	r.pending = append(r.pending, p...)
	for {
		i := bytes.IndexByte(r.pending, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := r.pending[:i]
		if text, ok := domain.StreamResult(line); ok {
			_, _ = io.WriteString(r.dst, text+"\n")
			r.steer.close()
		} else if len(line) > 0 && line[0] != '{' {
			_, _ = r.dst.Write(r.pending[:i+1])
		}
		r.pending = r.pending[i+1:]
	}
}
