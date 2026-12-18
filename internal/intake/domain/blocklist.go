package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// ErrNoPepper is a blocklist with entries and no pepper to test them by: it
// cannot say what it blocks, so a pass reading it must not run.
var ErrNoPepper = errors.New("a blocklist holds entries but no pepper was given to test them by")

// Blocklist names the sources cappy must never fetch, store or process, each
// by BlockDigest, so the list names nothing without the pepper — not even
// beside the source's own listing. Rejected: a salt per entry, as a password
// store keeps. The pass must test every listed locator against every entry,
// and whoever held the list and a source key could run that same test.
type Blocklist struct {
	pepper  []byte
	digests map[string]bool
}

// NewBlocklist is digests under pepper. Entries without a pepper are
// ErrNoPepper; no entries need none.
func NewBlocklist(pepper []byte, digests []string) (Blocklist, error) {
	if len(digests) > 0 && len(pepper) == 0 {
		return Blocklist{}, ErrNoPepper
	}
	set := make(map[string]bool, len(digests))
	for _, d := range digests {
		set[d] = true
	}
	return Blocklist{pepper: pepper, digests: set}, nil
}

// Blocks reports whether source is listed.
func (b Blocklist) Blocks(source Source) bool {
	return len(b.digests) > 0 && b.digests[BlockDigest(b.pepper, source)]
}

// BlockDigest is source's entry: HMAC-SHA256 under pepper of its kind and
// locator, hex.
func BlockDigest(pepper []byte, source Source) string {
	mac := hmac.New(sha256.New, pepper)
	mac.Write([]byte(string(source.Kind) + "\x00" + source.Locator))
	return hex.EncodeToString(mac.Sum(nil))
}
