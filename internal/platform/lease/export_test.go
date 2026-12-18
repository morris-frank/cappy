package lease

import "time"

// WithClock replaces the source of now, so a test can move time rather than
// wait for it.
func WithClock(now func() time.Time) Option {
	return func(l *Lease) { l.now = now }
}
