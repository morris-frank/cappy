package domain

import (
	"strings"
	"unicode"
)

// SpeakerMatch is how a transcript's speaker name was taken for an attendee.
type SpeakerMatch string

const (
	// MatchedByName is a name equal to the attendee's display name, ignoring
	// case, diacritics and spacing.
	MatchedByName SpeakerMatch = "name"
	// MatchedByAddress is a name the attendee's address spells: first,
	// first.last, firstlast, f.last, flast, last, or a first name the address
	// shortens (chris for Christopher).
	MatchedByAddress SpeakerMatch = "address"
	// MatchedByInference is an unnamed label InferSpeakers took for the
	// attendee, never a name the transcript wrote.
	MatchedByInference SpeakerMatch = "inferred"
)

// SpeakerLink is the attendee, by index into the participants, a speaker name
// was taken for, and how.
type SpeakerLink struct {
	Participant int
	By          SpeakerMatch
}

// SpeakerAttendees is, for each speaker name that can be taken for exactly
// one attendee with an address, that attendee: the operator's decision of
// 2026-11-24, once Teams lists of first-name addresses left every speaker of
// a call unmatched beside its own attendee. A display name equal to the
// speaker's is asked first, the address only where none is. Conservative:
// a name two attendees answer to, or an attendee two names answer to by
// address, stays unmatched; a label carrying an @ is a handle, not a name.
// Domain Attribution stays on the exact label; this is the read model's.
func SpeakerAttendees(participants []Participant, names []string) map[string]SpeakerLink {
	links := map[string]SpeakerLink{}
	claimed := map[int][]string{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if _, done := links[name]; done || name == "" || strings.Contains(name, "@") {
			continue
		}
		link, ok := speakerAttendee(participants, name)
		if !ok {
			continue
		}
		links[name] = link
		if link.By == MatchedByAddress {
			claimed[link.Participant] = append(claimed[link.Participant], foldName(name))
		}
	}
	for name, link := range links {
		if link.By != MatchedByAddress {
			continue
		}
		for _, other := range claimed[link.Participant] {
			if other != foldName(name) {
				delete(links, name)
				break
			}
		}
	}
	return links
}

// speakerAttendee is the one attendee name answers to, by display name
// first, then by address.
func speakerAttendee(participants []Participant, name string) (SpeakerLink, bool) {
	for _, by := range []SpeakerMatch{MatchedByName, MatchedByAddress} {
		found, n := 0, 0
		for i, p := range participants {
			if p.Handle != "" && answers(p, name, by) {
				found, n = i, n+1
			}
		}
		if n == 1 {
			return SpeakerLink{Participant: found, By: by}, true
		}
		if n > 1 {
			return SpeakerLink{}, false
		}
	}
	return SpeakerLink{}, false
}

func answers(p Participant, name string, by SpeakerMatch) bool {
	if by == MatchedByName {
		return p.DisplayName != "" && foldName(p.DisplayName) == foldName(name)
	}
	words := strings.Fields(foldName(name))
	local, _, ok := strings.Cut(strings.ToLower(p.Handle), "@")
	if !ok || len(words) == 0 {
		return false
	}
	local, _, _ = strings.Cut(local, "+")
	parts := strings.Fields(foldName(local))
	first, last := words[0], words[len(words)-1]
	switch spelled := strings.Join(parts, ""); {
	case len(parts) == 0:
		return false
	case spelled == first || spelled == last, spelled == first+last, spelled == last+first:
		return true
	case len(parts) == 1 && (parts[0] == first[:1]+last || len(parts[0]) >= 3 && strings.HasPrefix(first, parts[0])):
		return true
	case len(parts) == 2 && (parts[0] == first || parts[0] == first[:1]) && parts[1] == last:
		return true
	}
	return false
}

// foldName is name lowercased, its common Latin diacritics dropped and each
// run of what is neither letter nor digit one space.
func foldName(name string) string {
	return strings.Join(strings.FieldsFunc(diacritics.Replace(strings.ToLower(name)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}

var diacritics = strings.NewReplacer(
	"à", "a", "á", "a", "â", "a", "ã", "a", "ä", "a", "å", "a", "ą", "a", "æ", "ae",
	"ç", "c", "ć", "c", "č", "c", "è", "e", "é", "e", "ê", "e", "ë", "e", "ę", "e", "ě", "e",
	"ì", "i", "í", "i", "î", "i", "ï", "i", "ı", "i", "ł", "l", "ñ", "n", "ń", "n", "ň", "n",
	"ò", "o", "ó", "o", "ô", "o", "õ", "o", "ö", "o", "ø", "o", "ő", "o", "œ", "oe",
	"ř", "r", "ś", "s", "š", "s", "ş", "s", "ß", "ss", "ù", "u", "ú", "u", "û", "u", "ü", "u", "ű", "u", "ů", "u",
	"ý", "y", "ÿ", "y", "ź", "z", "ż", "z", "ž", "z", "ğ", "g",
)
