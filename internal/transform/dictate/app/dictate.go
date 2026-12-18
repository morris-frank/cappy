// Package app holds dictate's use case and the port it needs. There is no
// domain package: a dictation's whole result is the words, and a string has
// no invariant worth a package of its own.
//
// It is a sibling of internal/transform/transcribe and not a flag on it,
// because the two answer different questions. A transcript says who said
// what and when, over a recording of several people; a dictation is one
// person talking to a microphone on purpose, and what they want back is the
// text they would otherwise have typed. Speaker labels, timestamps and a
// diarized note are all noise in that answer, and the provider is asked a
// different question to avoid producing them.
//
// The dictation is the capability: what happens to the words afterwards — a
// correction pass, a task list, a lane — is decided elsewhere.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/morris-frank/cappy/internal/platform/progress"
)

// Backend dictates one recording. audio is a reader over the file's raw
// bytes as found on disk — nothing is extracted or transcoded first, so a
// video file's bytes are passed through exactly as read. filename is a hint
// for provider-side diagnostics and is not interpreted here.
//
// reporter is never nil. A backend reports the stages it can actually
// observe and stays silent about the rest.
//
// Implemented by internal/transform/dictate/adapter/assemblyai.
type Backend interface {
	Dictate(ctx context.Context, audio io.Reader, filename string, reporter progress.Stages) (string, error)
}

// ErrRefused is the provider refusing the recording or the request itself,
// not a fault: its words say why, so a caller may pass them on where it
// would otherwise say only that the operation failed.
var ErrRefused = errors.New("the dictation provider refused the recording")

// Dictator is dictate's use case: hand a recording's bytes to a backend and
// return what was said.
type Dictator struct {
	backend Backend
}

func NewDictator(backend Backend) *Dictator {
	return &Dictator{backend: backend}
}

// Dictate runs audio through the backend and returns the text unrendered.
// It writes nothing and decides no rendering — a dictation is already the
// words, so where they go is the caller's half, exactly as transcribe leaves
// its renderings to its callers.
//
// reporter may be nil, in which case updates are discarded.
func (d *Dictator) Dictate(ctx context.Context, audio io.Reader, filename string, reporter progress.Stages) (string, error) {
	if reporter == nil {
		reporter = progress.Nop{}
	}

	text, err := d.backend.Dictate(ctx, audio, filename, reporter)
	if err != nil {
		return "", fmt.Errorf("dictate: %s: %w", filename, err)
	}
	return text, nil
}
