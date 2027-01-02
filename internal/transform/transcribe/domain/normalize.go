// Package domain holds transcribe's scoring rules: how a hypothesis
// transcript is measured against a hand-checked reference, so every engine
// and every correction is measured the same way. It reads no file and knows
// no format; a Segment is what either side says, whatever wrote it.
package domain

import (
	"strings"
	"unicode"
)

// Normalize splits text into the tokens word error is counted over, for
// German and English alike. Each choice is one a transcript differs on without
// the words differing:
//   - case is folded;
//   - ß and ẞ become ss, because Swiss German and many engines write ss;
//   - umlauts are kept, never folded to ae/oe/ue: "schon" and "schön" are two
//     words, and only decomposed ä, ö, ü are composed so a byte form is no error;
//   - punctuation and symbols split tokens, hyphens included, so "Befall-Risiko"
//     and "Befall Risiko" agree (a closed compound "Befallrisiko" still does not);
//   - apostrophes join ("geht's" is "gehts", "don't" is "dont");
//   - numbers stay tokens as written, never spelt out, and a '.' or ',' between
//     two digits is kept, so "3,5" and "3.5" are one token each (and differ);
//   - hesitations carry no word and are dropped (fillers below).
func Normalize(text string) []string {
	rs := []rune(composeUmlauts(text))
	var b strings.Builder
	for i, r := range rs {
		switch {
		case r == 'ß' || r == 'ẞ':
			b.WriteString("ss")
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r):
			b.WriteRune(unicode.ToLower(r))
		case (r == '.' || r == ',') && i > 0 && i+1 < len(rs) && unicode.IsDigit(rs[i-1]) && unicode.IsDigit(rs[i+1]):
			b.WriteRune(r)
		case r == '\'' || r == '’':
		default:
			b.WriteRune(' ')
		}
	}
	var tokens []string
	for _, f := range strings.Fields(b.String()) {
		if !fillers[f] {
			tokens = append(tokens, f)
		}
	}
	return tokens
}

// fillers are hesitations in either language. "um" and "eh" are absent on
// purpose: both are German words ("um zehn", "das geht eh nicht").
var fillers = map[string]bool{
	"äh": true, "ähm": true, "öhm": true, "hm": true, "hmm": true, "mhm": true,
	"uh": true, "uhm": true, "umm": true, "erm": true,
}

var umlauts = strings.NewReplacer(
	"a\u0308", "ä", "o\u0308", "ö", "u\u0308", "ü",
	"A\u0308", "Ä", "O\u0308", "Ö", "U\u0308", "Ü",
)

func composeUmlauts(s string) string { return umlauts.Replace(s) }
