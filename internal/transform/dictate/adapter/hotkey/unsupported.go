//go:build !darwin || !cgo

package hotkey

import (
	"errors"
	"runtime"

	"github.com/morris-frank/cappy/internal/transform/dictate/domain"
)

// This file is what every build that is not macOS-with-cgo links, and it exists
// so that `go build ./...` and `go vet ./...` pass on the Linux runner without
// anybody having to remember a build tag. It carries the same exported shape as
// the real adapter, so cmd/cappy-worker has one code path rather than two.
//
// It is deliberately not a silent no-op listener. A hotkey that appears to
// register and never fires is a worse failure than one that says why — and on
// the hosted daemon, which has no desk at all, saying why is the correct
// answer rather than a degradation.

// ErrNoHotkey is returned by Open. On this platform there is no Carbon, so
// there is never a hotkey.
var ErrNoHotkey = errors.New("hotkey: a hotkey needs macOS with cgo (built for " + runtime.GOOS + ")")

// ErrAlreadyOpen exists to match the darwin build's surface. It is never
// returned here, because Open never succeeds.
var ErrAlreadyOpen = errors.New("hotkey: that chord is already registered in this process")

// Listener matches the darwin type's shape. No value of it is ever produced.
type Listener struct{}

// Open always fails on this platform.
func Open(domain.Chord) (*Listener, error) { return nil, ErrNoHotkey }

func (*Listener) Presses() <-chan struct{} { return nil }
func (*Listener) Run()                     {}
func (*Listener) Close() error             { return nil }
