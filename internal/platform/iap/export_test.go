package iap

import "time"

// WithClock replaces the clock exp and iat are read against.
func WithClock(now func() time.Time) Option { return func(v *Verifier) { v.now = now } }
