package app

import (
	"context"
	"time"
)

// CorpusReading is serve's corpus-status row as the Corpus card reads it:
// the hosted sweep's last pass and how many of its sources failed; the
// sources themselves are the corpus page's. The zero value is unread, drawn
// "?", never zero.
type CorpusReading struct {
	Read bool
	// Swept is when the last sweep finished, in the zone it is drawn in; zero
	// is no sweep read.
	Swept   time.Time
	Sources []CorpusSource
	// Open opens the corpus page, whatever serve's row says; nil leaves the
	// Corpus card unpressable, OpenWhy its tooltip.
	Open    func(context.Context)
	OpenWhy string
}

// CorpusSource is one source in the sweep and its state, the row's words:
// ok, failed, off or unknown.
type CorpusSource struct {
	Name, State string
}
