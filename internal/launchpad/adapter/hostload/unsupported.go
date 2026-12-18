//go:build !darwin || !cgo

package hostload

import (
	"errors"
	"runtime"
)

// Every build that is not macOS-with-cgo measures nothing, and says so: the
// pads draw unknown rather than an idle machine.
var errUnavailable = errors.New("hostload: CPU and memory readings need macOS with cgo (built for " + runtime.GOOS + ")")

const measurable = false

func readTicks() (ticks, error) { return ticks{}, errUnavailable }

func readMemory() (used, total uint64, err error) { return 0, 0, errUnavailable }
