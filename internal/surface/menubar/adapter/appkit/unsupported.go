//go:build !darwin || !cgo

package appkit

import (
	"context"
	"errors"
	"runtime"

	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// ErrUnsupported is what Run answers where there is no AppKit.
var ErrUnsupported = errors.New("menubar: the menu bar item needs macOS with cgo (built for " + runtime.GOOS + ")")

// Run shows nothing: there is no menu bar here.
func Run(context.Context, <-chan menubar.Bar, <-chan menubar.Key) error { return ErrUnsupported }
