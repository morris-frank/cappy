package entra

import "time"

// WithKeysURL points at a key set other than the tenant's, which is how the
// tests sign a token this verifier trusts.
func WithKeysURL(raw string) Option { return func(v *Verifier) { v.keysURL = raw } }

// WithClock replaces the clock exp and nbf are read against.
func WithClock(now func() time.Time) Option { return func(v *Verifier) { v.now = now } }
