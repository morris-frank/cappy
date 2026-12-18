// Package hostload measures this machine's CPU and memory use for the
// Launchpad's load pads.
//
// The readings are Mach's own counters — host_statistics for processor ticks,
// host_statistics64 for pages — read through a few lines of cgo in
// hostload_darwin.go, because macOS offers neither through sysctl: there is no
// kern.cp_time, and the vm.* sysctls do not carry the compressor's pages. That
// is the pattern the hotkey already follows, and it adds no module.
// The arithmetic is here, untagged, so the Linux runner tests it.
package hostload

import (
	"context"
	"errors"
	"sync"
)

// ErrNoInterval is the first CPU reading: a tick count is a total since boot,
// and a share needs two of them. It is an error rather than a zero so the pad
// draws unknown until there is an interval to measure over.
var ErrNoInterval = errors.New("hostload: no interval yet to measure CPU use over")

// ticks is the processor's cumulative time, in scheduler ticks.
type ticks struct{ busy, total uint64 }

// busyShare is the share of the ticks between prev and cur that were busy, and
// false when no tick passed or the counters went backwards.
func busyShare(prev, cur ticks) (float64, bool) {
	if cur.total <= prev.total || cur.busy < prev.busy {
		return 0, false
	}
	return min(1, float64(cur.busy-prev.busy)/float64(cur.total-prev.total)), true
}

// usedShare is used bytes over total, and false for a total nothing reported.
func usedShare(used, total uint64) (float64, bool) {
	if total == 0 {
		return 0, false
	}
	return min(1, float64(used)/float64(total)), true
}

// Host implements app.CPULoad and app.MemoryLoad. It holds the previous tick
// reading, so one Host should serve one CPU pad.
type Host struct {
	mu   sync.Mutex
	prev ticks
	have bool
}

// CPU implements app.CPULoad.
func (h *Host) CPU(context.Context) (float64, error) {
	cur, err := readTicks()
	if err != nil {
		return 0, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	prev, had := h.prev, h.have
	h.prev, h.have = cur, true
	if !had {
		return 0, ErrNoInterval
	}
	share, ok := busyShare(prev, cur)
	if !ok {
		return 0, ErrNoInterval
	}
	return share, nil
}

// Memory implements app.MemoryLoad: memory in use as Activity Monitor counts
// it — app memory, wired and compressed — over physical memory.
func (h *Host) Memory(context.Context) (float64, error) {
	used, total, err := readMemory()
	if err != nil {
		return 0, err
	}
	share, ok := usedShare(used, total)
	if !ok {
		return 0, errors.New("hostload: physical memory size unreported")
	}
	return share, nil
}
