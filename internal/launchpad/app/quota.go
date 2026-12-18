package app

// WindowReading is one of a subscription's windows.
type WindowReading struct {
	// Known is whether the reading carried this window. Remaining means
	// nothing when it is false.
	Known bool
	// Remaining is the share of the window still unspent, 0..1.
	Remaining float64
}

// SubscriptionReading is one stored subscription as a pad sees it. It has no
// field a credential or a vendor's error text fits in, which is the whole of
// why neither can reach a frame or a description.
type SubscriptionReading struct {
	// Name is the slot the subscription is stored under.
	Name string
	// Owner is whose seat the entry is (agentrun's Holders), empty where the
	// worker cannot tell: a desk draws an entry for its owner alone, so an
	// empty one for nobody, and no pad reads it.
	Owner string
	// Agent is "codex" for a codex home, "" for a Claude account; State is
	// rotationLines' word where the entry is no room — "unmeasured", or why
	// the rotation skips it — and empty otherwise. A word, never the reason's
	// text. A desk's menu draws both, and no pad reads either.
	Agent, State string
	// Measured is whether its usage endpoint answered. Everything below
	// means nothing when it is false.
	Measured bool
	// Spent is whether any window is out, which is what rests the slot in the
	// rotation until the vendor's stated refill.
	Spent bool
	// FiveHour is the session window; SevenDay the fullest weekly one.
	FiveHour, SevenDay WindowReading
}

// BurnReading is how fast this machine has been spending, in weighted units.
type BurnReading struct {
	// Known is whether any transcript was read. A false one is absent, never
	// zero.
	Known bool
	// LastFiveHours and MedianFiveHours are units; Ratio is the first over the
	// second, and zero where there is no median to compare against.
	LastFiveHours, MedianFiveHours int64
	Ratio                          float64
}

// QuotaStatus is what the feed reads.
type QuotaStatus struct {
	Subscriptions []SubscriptionReading
	Burn          BurnReading
}
