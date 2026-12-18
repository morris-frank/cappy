package app

import (
	"slices"
	"strings"
)

// TranscriptProposal is what is said about a transcript before it is filed:
// the meeting key read off a meeting's own captures, what Detect said the
// bytes are, and the participants, date and origin a model inferred. Declined
// says why the model proposed nothing, and Refused why the file cannot be
// filed at all. A proposal is inference until the operator confirms it.
type TranscriptProposal struct {
	Key          string
	Participants []string
	Date         string
	Origin       string
	Title        string
	Detected     string
	Declined     string
	Refused      string
}

// FilerNamed is the people a transcript's filer named with it, as the
// proposal recorded beside the capture holds them: the filer's naming and
// never an attendee list. A name grants nothing, so nothing reads access from
// it; it is drawn only where no source stated an attendee list, beside the
// empty one and never in it.
//
// Claim is "asserted" where the names are the filer's own, typed or posted,
// as Granular posts a live call's, and "inferred" where a model proposed
// exactly these names and the filer confirmed them unedited, Model naming it.
// A list the filer edited is theirs: an edit is an assertion.
type FilerNamed struct {
	People []string `json:"people"`
	Claim  string   `json:"claim"`
	Model  string   `json:"model,omitempty"`
}

// The two claims a FilerNamed makes.
const (
	FilerAsserted = "asserted"
	FilerInferred = "inferred"
)

// NamedByFiler is what a filing says of who was there: confirmed, the names
// the filer confirmed, claimed as proposed's when a model, model, proposed
// that same set. It is the zero FilerNamed where the filer named nobody.
func NamedByFiler(proposed, confirmed []string, model string) FilerNamed {
	var people []string
	for _, name := range confirmed {
		if name = strings.TrimSpace(name); name != "" && !slices.Contains(people, name) {
			people = append(people, name)
		}
	}
	if len(people) == 0 {
		return FilerNamed{}
	}
	named := FilerNamed{People: people, Claim: FilerAsserted}
	if model != "" && sameNames(proposed, people) {
		named.Claim, named.Model = FilerInferred, model
	}
	return named
}

// sameNames is whether a and b name the same people, in any order.
func sameNames(a, b []string) bool {
	set := map[string]bool{}
	for _, name := range a {
		if name = strings.TrimSpace(name); name != "" {
			set[name] = true
		}
	}
	if len(set) != len(b) {
		return false
	}
	for _, name := range b {
		if !set[name] {
			return false
		}
	}
	return true
}

// Filing is what a transcript's filer recorded with it through serve's page
// and is read back: whom they named, and the source label its origin draws.
//
// Title is what the model proposed the meeting is about: inferred, and the
// meeting's name only where no source gave it one.
type Filing struct {
	Named  FilerNamed
	Origin string
	Title  string
}

// OriginGranular is the origin Granular's extension records with a live
// call it files, and the one origin drawn as a source label.
const OriginGranular = "granular"

// FiledOrigin is the source label a filer's confirmed origin draws: granular
// where they recorded Granular's, and none otherwise. It is the filer's
// recorded claim, never read off the file's name, and grants nothing.
//
// Rejected: drawing any confirmed origin. A model proposes one from the words,
// teams or zoom, and drawn beside the sources a filing named teams would read
// as a Teams capture custody does not hold.
func FiledOrigin(confirmed string) string {
	if strings.EqualFold(strings.TrimSpace(confirmed), OriginGranular) {
		return OriginGranular
	}
	return ""
}
