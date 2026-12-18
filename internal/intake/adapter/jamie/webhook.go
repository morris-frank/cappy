package jamie

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// The headers a webhook delivery carries (Jamie's "Signature Verification"
// mode, docs.meetjamie.ai/developers/webhooks/security-verification).
const (
	SignatureHeader = "x-jamie-signature"
	EventHeader     = "jamie-event"
	DeliveryHeader  = "jamie-delivery"
)

// EventMeetingCompleted is the one event a delivery starts a pass for.
const EventMeetingCompleted = "meeting.completed"

// SignatureTolerance is how far a delivery's t may stand from now, either
// way: Jamie's recommended five minutes. A retry is signed afresh.
const SignatureTolerance = 300 * time.Second

// webhookSecretNames is the signing secret under its own name. It is never
// CAPPY_JAMIE_API_KEY: that key reads every meeting, and a secret Jamie also
// holds for signing must not be one.
var webhookSecretNames = []string{"CAPPY_JAMIE_WEBHOOK_SECRET"}

// WebhookSecret reads the signing secret Jamie's webhook settings show once.
func WebhookSecret() (string, error) { return secrets.Resolve(webhookSecretNames...) }

// ErrUnsigned is every reason a delivery is not believed. The reasons are not
// told apart to the sender.
var ErrUnsigned = errors.New("jamie webhook: unverified delivery")

// Signature is a delivery's x-jamie-signature, parsed and fresh, not yet
// checked against the body.
type Signature struct {
	// t is the timestamp as sent: the signed message holds these bytes, not
	// a reformatting of them.
	t   string
	mac []byte
}

// ParseSignature reads header, "t=<unix seconds>,v0=<hex HMAC-SHA256>", in
// either order, refusing a missing or malformed one and one whose t is more
// than SignatureTolerance from now. It needs no body, so a stale or absent
// signature is refused before one is read.
//
// Jamie's default "API Key" mode sends a static key in a header of the
// owner's choosing and no signature: it is refused here by having none,
// because a key that never changes proves nothing about the bytes it came
// with and replays forever.
func ParseSignature(header string, now time.Time) (Signature, error) {
	var sig Signature
	var v0 string
	for part := range strings.SplitSeq(header, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			return Signature{}, ErrUnsigned
		}
		switch key {
		case "t":
			sig.t = value
		case "v0":
			v0 = value
		}
	}
	if sig.t == "" || v0 == "" {
		return Signature{}, ErrUnsigned
	}
	unix, err := strconv.ParseInt(sig.t, 10, 64)
	if err != nil {
		return Signature{}, ErrUnsigned
	}
	if skew := now.Sub(time.Unix(unix, 0)); skew > SignatureTolerance || skew < -SignatureTolerance {
		return Signature{}, ErrUnsigned
	}
	if sig.mac, err = hex.DecodeString(v0); err != nil || len(sig.mac) != sha256.Size {
		return Signature{}, ErrUnsigned
	}
	return sig, nil
}

// Verifies reports whether the signature is the HMAC-SHA256 of "<t>.<body>"
// under secret, compared in constant time. An empty secret verifies nothing.
func (s Signature) Verifies(secret, body []byte) bool {
	if len(secret) == 0 || len(s.mac) == 0 {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(s.t))
	mac.Write([]byte{'.'})
	mac.Write(body)
	return hmac.Equal(s.mac, mac.Sum(nil))
}
