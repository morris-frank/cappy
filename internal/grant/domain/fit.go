package domain

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Profile is what a company can evidence: each capability, the words a call's
// text uses when it needs it, and the locators of the evidence that it has it.
// It is supplied at run time and never lives in this repository.
//
// Its file is markdown: a `## ` heading names a capability, a `terms:` line
// under it lists comma-separated terms (a trailing * matches any ending), and
// each `- ` item is one evidence locator. A capability without a locator is a
// known gap: a call needing it shows the need as unevidenced. Other lines are
// a person's notes and are ignored.
type Profile struct {
	Capabilities []Capability `json:"capabilities"`
}

// Capability is one statement of the profile.
type Capability struct {
	Name     string   `json:"name"`
	Terms    []string `json:"terms"`
	Evidence []string `json:"evidence,omitempty"`
}

// ParseProfile reads a profile file's text.
func ParseProfile(text string) (Profile, error) {
	var p Profile
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "## "):
			p.Capabilities = append(p.Capabilities, Capability{Name: strings.TrimSpace(line[3:])})
		case len(p.Capabilities) == 0:
		case strings.HasPrefix(strings.ToLower(line), "terms:"):
			c := &p.Capabilities[len(p.Capabilities)-1]
			for _, t := range strings.Split(line[len("terms:"):], ",") {
				if t = strings.ToLower(strings.Join(strings.Fields(t), " ")); t != "" && t != "*" {
					c.Terms = append(c.Terms, t)
				}
			}
		case strings.HasPrefix(line, "- "):
			c := &p.Capabilities[len(p.Capabilities)-1]
			c.Evidence = append(c.Evidence, strings.TrimSpace(line[2:]))
		}
	}
	if len(p.Capabilities) == 0 {
		return Profile{}, errors.New("profile: no `## ` capability")
	}
	for _, c := range p.Capabilities {
		if len(c.Terms) == 0 {
			return Profile{}, fmt.Errorf("profile: capability %q has no terms: line", c.Name)
		}
	}
	return p, nil
}

// Match is one capability a call's text needs: which terms said so, the
// call's own words around the first, and the profile's evidence, if any.
type Match struct {
	Capability string   `json:"capability"`
	Terms      []string `json:"terms"`
	Quote      string   `json:"quote"`
	Evidence   []string `json:"evidence,omitempty"`
}

// Fit is a call against a profile. It is a derived claim from a keyword match:
// what the call needs beyond the profile's terms is not assessed, neither met
// nor missing.
type Fit struct {
	Call        Call    `json:"call"`
	Evidenced   []Match `json:"evidenced"`
	Unevidenced []Match `json:"unevidenced"`
}

// Score matches each capability's terms against the call's title and text.
func Score(c Call, p Profile) Fit {
	text := strings.Join(strings.Fields(c.Title+" \n "+c.Topic), " ")
	lower := strings.ToLower(text)
	f := Fit{Call: c}
	for _, cap := range p.Capabilities {
		m := Match{Capability: cap.Name, Evidence: cap.Evidence}
		first := -1
		for _, t := range cap.Terms {
			if at := find(lower, t); at >= 0 {
				m.Terms = append(m.Terms, t)
				if first < 0 {
					first = at
				}
			}
		}
		if first < 0 {
			continue
		}
		m.Quote = quote(text, lower, first)
		if len(m.Evidence) > 0 {
			f.Evidenced = append(f.Evidenced, m)
		} else {
			f.Unevidenced = append(f.Unevidenced, m)
		}
	}
	return f
}

// Rank scores every call and keeps those with at least one evidenced need,
// most evidenced first, then fewest unevidenced, then earliest deadline (an
// unknown one last), then id.
func Rank(calls []Call, p Profile) []Fit {
	var out []Fit
	for _, c := range calls {
		if f := Score(c, p); len(f.Evidenced) > 0 {
			out = append(out, f)
		}
	}
	slices.SortStableFunc(out, func(a, b Fit) int {
		if n := cmp.Compare(len(b.Evidenced), len(a.Evidenced)); n != 0 {
			return n
		}
		if n := cmp.Compare(len(a.Unevidenced), len(b.Unevidenced)); n != 0 {
			return n
		}
		ad, bd := a.Call.Deadline, b.Call.Deadline
		switch {
		case ad.IsZero() && !bd.IsZero():
			return 1
		case !ad.IsZero() && bd.IsZero():
			return -1
		}
		if n := ad.Compare(bd); n != 0 {
			return n
		}
		return cmp.Compare(a.Call.ID, b.Call.ID)
	})
	return out
}

// find is the byte offset of term in lower as a whole word, a trailing *
// allowing any ending, or -1.
func find(lower, term string) int {
	prefix := strings.HasSuffix(term, "*")
	term = strings.TrimSuffix(term, "*")
	for from := 0; ; {
		i := strings.Index(lower[from:], term)
		if i < 0 {
			return -1
		}
		at, end := from+i, from+i+len(term)
		if !letterAt(lower, at-1, true) && (prefix || !letterAt(lower, end, false)) {
			return at
		}
		from = at + 1
	}
}

func letterAt(s string, i int, before bool) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	var r rune
	if before {
		r, _ = utf8.DecodeLastRuneInString(s[:i+1])
	} else {
		r, _ = utf8.DecodeRuneInString(s[i:])
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// quote is about 160 bytes of text around at, cut on spaces.
func quote(text, lower string, at int) string {
	if len(text) != len(lower) {
		// Lowercasing changed a byte length (a rare rune); fall back to lower's
		// own words rather than cut a rune in half.
		text = lower
	}
	start, end := max(0, at-80), min(len(text), at+80)
	if i := strings.IndexByte(text[start:at], ' '); start > 0 && i >= 0 {
		start += i + 1
	}
	if i := strings.LastIndexByte(text[at:end], ' '); end < len(text) && i > 0 {
		end = at + i
	}
	return strings.TrimSpace(text[start:end])
}
