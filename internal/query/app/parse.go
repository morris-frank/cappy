package app

// The grammar Parse reads, shared by every surface's search box: one parser,
// one fuzzy match, and no field of its own.
//
// The semantics below are the ones chosen, and the tests are their definition:
//
//   - Whitespace separates tokens. A bare word is free text.
//   - field:value is a field term. Every term, free or field, must hold: terms
//     AND together, and there is no OR.
//   - Double quotes keep a phrase one term, "two words", and work as a value
//     too, field:"two words". A colon or a leading minus inside quotes is text,
//     so "a:b" and "-x" are free text. An unterminated quote runs to the end
//     of the input rather than failing: a search box is typed into one key at
//     a time, and half a phrase is still a query.
//   - A leading minus negates a term, -field:value or -word: the term must not
//     match. A lone "-" is free text.
//   - Field names are the caller's: each surface passes its own fields map,
//     alias to canonical name, matched case-insensitively. A field the map
//     does not name is neither dropped nor read as free text; it is returned
//     in Parsed.Unknown, for the surface to say so.
//   - field: with nothing after it is free text, "field:", since it names no
//     value to match; field:"" names the empty value, which matches anything.
//   - A value matches as Fuzzy says: case-insensitively, as a substring, or
//     as a tight subsequence of the text.

import (
	"strings"
	"unicode"
)

// Term is one token of a search box's line, as the grammar read it: Field is
// the canonical name the surface's fields map gave it, or "" for free text,
// or for an unknown field the name as typed. Quoted is whether any of the
// value was quoted, so a surface can draw the term back as it was typed.
type Term struct {
	Field, Value    string
	Negated, Quoted bool
}

// String is the term as it would be typed back: a quoted value requoted, a
// negated one minused, so a surface can carry a term in a link or say which
// one it refused.
func (t Term) String() string {
	value := t.Value
	if t.Quoted || strings.ContainsAny(value, " \t\n") {
		value = `"` + value + `"`
	}
	if t.Field != "" {
		value = t.Field + ":" + value
	}
	if t.Negated {
		value = "-" + value
	}
	return value
}

// Parsed is a line the grammar read: Terms every token it understood, in
// input order, and Unknown each field term naming a field the surface's map
// does not, for the surface to say so.
type Parsed struct {
	Terms, Unknown []Term
}

// Parse reads line under the grammar above, fields mapping each field name a
// surface accepts, as typed, to the canonical name it filters on, matched
// case-insensitively; several aliases may name one field. It never fails:
// every token becomes a term or an unknown one.
func Parse(line string, fields map[string]string) Parsed {
	folded := make(map[string]string, len(fields))
	for alias, name := range fields {
		folded[strings.ToLower(alias)] = name
	}
	var q Parsed
	for _, tok := range tokenize(line) {
		term, field := tok.term()
		if !field {
			q.Terms = append(q.Terms, term)
			continue
		}
		if name, ok := folded[strings.ToLower(term.Field)]; ok {
			term.Field = name
			q.Terms = append(q.Terms, term)
			continue
		}
		q.Unknown = append(q.Unknown, term)
	}
	return q
}

// token is one whitespace-separated token with its quotes removed, keeping
// where its unquoted syntax was.
type token struct {
	text []rune
	// negated is a leading unquoted minus followed by anything.
	negated bool
	// colon is the index in text of the first colon seen before any quote,
	// or -1.
	colon int
	// quoted is whether the token held a quote, and quotedFrom the index in
	// text where the first quote opened.
	quoted     bool
	quotedFrom int
}

func tokenize(input string) []token {
	var (
		toks    []token
		cur     token
		started bool
		inQuote bool
	)
	reset := func() { cur, started = token{colon: -1}, false }
	reset()
	for _, r := range input {
		switch {
		case r == '"':
			if !cur.quoted {
				cur.quoted, cur.quotedFrom = true, len(cur.text)
			}
			inQuote, started = !inQuote, true
		case unicode.IsSpace(r) && !inQuote:
			if started {
				toks = append(toks, cur)
			}
			reset()
		case r == '-' && !inQuote && !started:
			cur.negated, started = true, true
		case r == ':' && !cur.quoted && cur.colon < 0:
			cur.colon = len(cur.text)
			cur.text, started = append(cur.text, r), true
		default:
			cur.text, started = append(cur.text, r), true
		}
	}
	if started {
		toks = append(toks, cur)
	}
	return toks
}

// term classifies the token, reporting whether it names a field.
func (t token) term() (Term, bool) {
	text := string(t.text)
	if t.negated && len(t.text) == 0 && !t.quoted {
		return Term{Value: "-"}, false
	}
	if t.colon > 0 {
		value := string(t.text[t.colon+1:])
		valueQuoted := t.quoted && t.quotedFrom > t.colon
		if value != "" || valueQuoted {
			return Term{
				Field:   string(t.text[:t.colon]),
				Value:   value,
				Negated: t.negated,
				Quoted:  valueQuoted,
			}, true
		}
	}
	return Term{Value: text, Negated: t.negated, Quoted: t.quoted}, false
}

// Fuzzy reports whether needle matches haystack, both case-folded: an empty
// needle matches anything; a substring matches; otherwise the needle's runes
// must occur in order inside a window of the haystack at most twice the
// needle's length, so "prj" finds "project" but not a p, an r and a j spread
// across a paragraph.
func Fuzzy(needle, haystack string) bool {
	n := []rune(strings.ToLower(needle))
	h := []rune(strings.ToLower(haystack))
	if len(n) == 0 {
		return true
	}
	if strings.Contains(string(h), string(n)) {
		return true
	}
	limit := 2 * len(n)
	for start := range h {
		if h[start] != n[0] {
			continue
		}
		i := 1
		for end := start + 1; end < len(h) && end-start < limit && i < len(n); end++ {
			if h[end] == n[i] {
				i++
			}
		}
		if i == len(n) {
			return true
		}
	}
	return false
}
