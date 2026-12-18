package theme

import (
	"testing"
	"time"
)

func TestFrameCountsHowLongALabelHasStood(t *testing.T) {
	t.Parallel()
	// The seconds are the whole point of LabelSince: one fetch can hold the line
	// for minutes, and a label that never changes reads as a hang.
	start := time.Unix(0, 0).UTC()

	if got := frameLabel("fetching 2/99 artifacts", start, start.Add(95*time.Second)); got != "fetching 2/99 artifacts (1m35s)" {
		t.Errorf("frameLabel() = %q, want the elapsed time appended", got)
	}
	// A counter-carrying label is rewritten constantly and must not grow a clock.
	if got := frameLabel("reading 7/38 accounts", time.Time{}, start); got != "reading 7/38 accounts" {
		t.Errorf("frameLabel() = %q, want the label unchanged", got)
	}
}
