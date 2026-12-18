package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// The fixtures are testdata/agentrun-unavailable's, inline because a domain
// test reads no file; app's tests read the files themselves.
var fixtures = map[string]string{
	"no-seat.txt":     "Your organization has disabled Claude subscription access for Claude Code · Use an Anthropic API key instead, or ask your admin to enable access\n",
	"spend-limit.txt": "You've hit your individual spend limit · … resets 3am\n",
	"logged-out.txt":  "Not logged in · Please run /login\n",
}

// The three fixtures are the lines Claude Code printed, copied verbatim; the
// rest are the variants the same refusal is worded in.
func TestAnUnavailableSubscriptionIsToldApartFromALimit(t *testing.T) {
	now := time.Date(2026, 9, 26, 14, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, text, reason string
		until              time.Time
	}{
		{"seat fixture", fixtures["no-seat.txt"], domain.ReasonNoSeat, now.Add(domain.UnavailableRest)},
		{"spend fixture", fixtures["spend-limit.txt"], domain.ReasonSpendLimit, time.Date(2026, 9, 27, 3, 0, 0, 0, time.UTC)},
		{"logged-out fixture", fixtures["logged-out.txt"], domain.ReasonNoLogin, now.Add(domain.UnavailableRest)},
		{"access disabled", "Error: subscription access disabled for this organization", domain.ReasonNoSeat, now.Add(domain.UnavailableRest)},
		{"no seat", "This account has no seat in its organization", domain.ReasonNoSeat, now.Add(domain.UnavailableRest)},
		{"individual limit", "individual limit reached · resets 4:30pm", domain.ReasonSpendLimit, time.Date(2026, 9, 26, 16, 30, 0, 0, time.UTC)},
		{"spend limit, zoned", "You've hit your spend limit · resets 3am (Europe/Berlin)", domain.ReasonSpendLimit, time.Date(2026, 9, 27, 1, 0, 0, 0, time.UTC)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := domain.Unavailability(tc.text, now)
			if !ok {
				t.Fatalf("%q was not read as an unavailable subscription", tc.text)
			}
			if got.Reason != tc.reason || !got.Until.Equal(tc.until) {
				t.Fatalf("got %q until %v, want %q until %v", got.Reason, got.Until, tc.reason, tc.until)
			}
			if domain.Exhausted(tc.text) {
				t.Fatalf("%q also reads as a limit; it is the credential, not the window", tc.text)
			}
		})
	}
	for _, text := range []string{"Claude usage limit reached. Your limit will reset at 3pm.", "overloaded_error", ""} {
		if _, ok := domain.Unavailability(text, now); ok {
			t.Fatalf("%q read as unavailable", text)
		}
	}
}

// The marks on disk are this value as it is, and older marks still read.
func TestAnUnavailableIsItsOwnMarkOnDisk(t *testing.T) {
	u := domain.Unavailable{Name: "personal", Reason: domain.ReasonNoSeat, Until: time.Date(2026, 9, 26, 9, 30, 0, 0, time.UTC)}
	body, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"name":"personal","reason":"no seat","until":"2026-09-26T09:30:00Z"}`
	if string(body) != want {
		t.Fatalf("marshalled %s, want %s", body, want)
	}
	var back domain.Unavailable
	if err := json.Unmarshal([]byte(want), &back); err != nil || back != u {
		t.Fatalf("read back %+v, %v; want %+v", back, err, u)
	}
}
