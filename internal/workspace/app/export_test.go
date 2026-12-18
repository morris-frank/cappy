package app

import "time"

// SetClock reads k's clock from now.
func SetClock(k *KeptPullRequests, now func() time.Time) { k.now = now }

// SetRepoClock reads k's clock from now.
func SetRepoClock(k *KeptRepos, now func() time.Time) { k.kept.now = now }
