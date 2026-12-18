package app

import (
	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// DateClaim is the kind of claim a meeting's date is: what a source or the
// operator stated is measured, and what a rule read off a name is derived. No
// model resolves a meeting's date, so none is inferred; an unknown source is
// no claim.
func DateClaim(source domain.DateSource) provenance.Claim {
	switch source {
	case domain.DateSourceProvided, domain.DateSourceAsserted:
		return provenance.Measured
	case domain.DateSourceFilenameParsed:
		return provenance.Derived
	}
	return ""
}
