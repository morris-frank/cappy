package app

import (
	"testing"

	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

func TestDateClaimIsMeasuredWhereStatedAndDerivedWhereReadOffAName(t *testing.T) {
	for source, want := range map[domain.DateSource]provenance.Claim{
		domain.DateSourceProvided:       provenance.Measured,
		domain.DateSourceAsserted:       provenance.Measured,
		domain.DateSourceFilenameParsed: provenance.Derived,
		"":                              "",
		"something-new":                 "",
	} {
		if got := DateClaim(source); got != want {
			t.Errorf("DateClaim(%q) = %q, want %q", source, got, want)
		}
	}
}
