package hostload

import (
	"context"
	"errors"
	"testing"
)

func TestTheCPUShareIsTheBusyTicksBetweenTwoReadings(t *testing.T) {
	for _, tc := range []struct {
		prev, cur ticks
		want      float64
		ok        bool
	}{
		{ticks{100, 1000}, ticks{150, 1100}, 0.5, true},
		{ticks{100, 1000}, ticks{100, 1100}, 0, true},
		{ticks{100, 1000}, ticks{100, 1000}, 0, false},
		{ticks{100, 1000}, ticks{50, 900}, 0, false},
	} {
		if got, ok := busyShare(tc.prev, tc.cur); got != tc.want || ok != tc.ok {
			t.Errorf("busyShare(%v, %v) = %v, %v; want %v, %v", tc.prev, tc.cur, got, ok, tc.want, tc.ok)
		}
	}
}

func TestAMemoryTotalNothingReportedIsNoShare(t *testing.T) {
	if got, ok := usedShare(3, 4); got != 0.75 || !ok {
		t.Errorf("usedShare(3, 4) = %v, %v", got, ok)
	}
	if _, ok := usedShare(3, 0); ok {
		t.Error("a zero total gave a share")
	}
}

// On this machine the first CPU reading is no interval, never a zero, and the
// second is a share; memory is a share at once.
func TestTheHostMeasuresOrSaysItCannot(t *testing.T) {
	h := &Host{}
	_, err := h.CPU(context.Background())
	if !measurable {
		if err == nil || errors.Is(err, ErrNoInterval) {
			t.Fatalf("without macOS and cgo the first reading is %v, want unavailable", err)
		}
		return
	}
	if !errors.Is(err, ErrNoInterval) {
		t.Fatalf("the first CPU reading is %v, want ErrNoInterval", err)
	}
	mem, err := h.Memory(context.Background())
	if err != nil || mem <= 0 || mem > 1 {
		t.Errorf("memory = %v, %v", mem, err)
	}
}
