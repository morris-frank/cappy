package domain

import (
	"slices"
	"strings"
	"unicode"
)

// LexiconKind is what a lexicon entry names.
type LexiconKind string

const (
	LexiconPerson       LexiconKind = "person"
	LexiconOrganisation LexiconKind = "organisation"
	LexiconProject      LexiconKind = "project"
	LexiconCrop         LexiconKind = "crop"
	LexiconPathogen     LexiconKind = "pathogen"
	LexiconTerm         LexiconKind = "term"
)

// LexiconEntry is a name the team spells one way: Canonical, or one of its
// Aliases, each an accepted spelling written as it stands.
type LexiconEntry struct {
	ID        string
	Canonical string
	Kind      LexiconKind
	Aliases   []string
}

// NameRule names this rule and its version in a correction's provenance.
const NameRule = "lexicon-names/1"

// NameCorrection is a span of one utterance's text, Start to End in bytes,
// that ProposeNames takes for a garbled rendering of a lexicon entry: an
// inference by Rule, from EntryID, never a fact about what was said.
type NameCorrection struct {
	Utterance  int
	Start, End int
	Original   string
	Corrected  string
	EntryID    string
	Score      float64
	Rule       string
}

// ResolveNames is meeting with its utterances read against its own attendees
// and lexicon: a copy, so the stored capture is never changed, and the
// corrections it made.
func ResolveNames(meeting Meeting, lexicon []LexiconEntry) (Meeting, []NameCorrection) {
	corrections := ProposeNames(meeting.Utterances, slices.Concat(ParticipantLexicon(meeting.Participants), lexicon))
	if len(corrections) == 0 {
		return meeting, nil
	}
	meeting.Utterances = ApplyNames(meeting.Utterances, corrections)
	return meeting, corrections
}

// ParticipantLexicon is the people a meeting's attendee list names, by display
// name or else by the first.last an address spells, each as their full name,
// first name and last name. A label with a digit ("Speaker 2") or an @, and an
// address that spells no two-word name (info@), names nobody.
func ParticipantLexicon(participants []Participant) []LexiconEntry {
	var entries []LexiconEntry
	for _, p := range participants {
		words := personWords(p.DisplayName)
		if len(words) == 0 {
			local, _, _ := strings.Cut(strings.ToLower(p.Handle), "@")
			local, _, _ = strings.Cut(local, "+")
			if words = personWords(local); len(words) < 2 {
				continue
			}
			for i, w := range words {
				words[i] = strings.ToUpper(w[:1]) + w[1:]
			}
		}
		id := "participant:" + strings.ToLower(cmpOr(p.Handle, p.DisplayName))
		entries = append(entries, LexiconEntry{ID: id, Canonical: strings.Join(words, " "), Kind: LexiconPerson})
		if len(words) > 1 {
			entries = append(entries,
				LexiconEntry{ID: id + "#first", Canonical: words[0], Kind: LexiconPerson},
				LexiconEntry{ID: id + "#last", Canonical: words[len(words)-1], Kind: LexiconPerson})
		}
	}
	return entries
}

func personWords(name string) []string {
	if name = strings.TrimSpace(name); name == "" || strings.Contains(name, "@") || strings.EqualFold(name, "unknown") ||
		strings.ContainsFunc(name, unicode.IsDigit) {
		return nil
	}
	words := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && r != '-' })
	for _, w := range words {
		if len([]rune(w)) < 2 {
			return nil
		}
	}
	return words
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ApplyNames is utterances with corrections written in, a new slice.
func ApplyNames(utterances []Utterance, corrections []NameCorrection) []Utterance {
	out := slices.Clone(utterances)
	byUtterance := map[int][]NameCorrection{}
	for _, c := range corrections {
		byUtterance[c.Utterance] = append(byUtterance[c.Utterance], c)
	}
	for i, cs := range byUtterance {
		slices.SortFunc(cs, func(a, b NameCorrection) int { return b.Start - a.Start })
		text := out[i].Text
		for _, c := range cs {
			text = text[:c.Start] + c.Corrected + text[c.End:]
		}
		out[i].Text = text
	}
	return out
}

// ProposeNames is every span of utterances it takes for a garbled rendering of
// a lexicon entry. Conservative, because a false correction is worse than a
// miss: a span is proposed only where it sounds like one spelling of the
// entry (Cologne phonetics for German, a metaphone key for English) and lies
// within a small edit distance of it, or differs from it in spacing or
// diacritics alone, and where no other spelling answers it as well. A span
// that is a stop word, starts or ends in one, holds a digit, is already some
// entry's spelling, differs from one in case alone, or is one inflected (a
// genitive s), is left as heard; spellings shorter than five letters are
// matched only exactly.
func ProposeNames(utterances []Utterance, lexicon []LexiconEntry) []NameCorrection {
	forms, known := lexiconForms(lexicon)
	var out []NameCorrection
	for i, u := range utterances {
		tokens := tokenize(u.Text)
		var found []candidate
		for s := range tokens {
			for n := 1; n <= 3 && s+n <= len(tokens); n++ {
				if c, ok := bestFor(u.Text, tokens[s:s+n], forms, known); ok {
					c.first, c.last = s, s+n-1
					found = append(found, c)
				}
			}
		}
		slices.SortStableFunc(found, func(a, b candidate) int {
			if a.score != b.score {
				if a.score > b.score {
					return -1
				}
				return 1
			}
			return (b.last - b.first) - (a.last - a.first)
		})
		taken := make([]bool, len(tokens))
		for _, c := range found {
			if slices.Contains(taken[c.first:c.last+1], true) {
				continue
			}
			for t := c.first; t <= c.last; t++ {
				taken[t] = true
			}
			start, end := tokens[c.first].start, tokens[c.last].end
			out = append(out, NameCorrection{
				Utterance: i, Start: start, End: end, Original: u.Text[start:end],
				Corrected: c.form.spelling, EntryID: c.form.entry, Score: c.score, Rule: NameRule,
			})
		}
	}
	slices.SortFunc(out, func(a, b NameCorrection) int {
		if a.Utterance != b.Utterance {
			return a.Utterance - b.Utterance
		}
		return a.Start - b.Start
	})
	return out
}

type form struct {
	entry, spelling, joined string
	words, runes            int
	cologne, metaphone      string
	person, exact           bool // exact: a single word of a person's name
}

type token struct {
	start, end int
	joined     string
	stop       bool
	digit      bool
}

type candidate struct {
	form        form
	score       float64
	first, last int
}

func lexiconForms(lexicon []LexiconEntry) ([]form, map[string]bool) {
	var forms []form
	known := map[string]bool{}
	for _, e := range lexicon {
		for _, spelling := range slices.Concat([]string{e.Canonical}, e.Aliases) {
			words := strings.Fields(foldName(spelling))
			joined := strings.Join(words, "")
			if joined == "" {
				continue
			}
			known[joined] = true
			forms = append(forms, form{
				entry: e.ID, spelling: strings.TrimSpace(spelling), joined: joined,
				words: len(words), runes: len([]rune(joined)),
				cologne: cologne(joined), metaphone: metaphone(joined),
				person: e.Kind == LexiconPerson, exact: e.Kind == LexiconPerson && len(words) == 1,
			})
		}
	}
	return forms, known
}

// tokenize is text's words with their byte spans: runs of letters and digits,
// joined across an inner hyphen or apostrophe.
func tokenize(text string) []token {
	var tokens []token
	start := -1
	runes := []rune(text)
	offsets := make([]int, 0, len(runes)+1)
	for i := range text {
		offsets = append(offsets, i)
	}
	offsets = append(offsets, len(text))
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	for i, r := range runes {
		inner := (r == '-' || r == '\'' || r == '’') && start >= 0 && i+1 < len(runes) && word(runes[i+1])
		switch {
		case word(r) || inner:
			if start < 0 {
				start = i
			}
		case start >= 0:
			tokens = append(tokens, newToken(text, offsets[start], offsets[i]))
			start = -1
		}
	}
	if start >= 0 {
		tokens = append(tokens, newToken(text, offsets[start], len(text)))
	}
	return tokens
}

func newToken(text string, start, end int) token {
	joined := strings.ReplaceAll(foldName(text[start:end]), " ", "")
	return token{start: start, end: end, joined: joined, stop: stopWords[joined], digit: strings.ContainsFunc(joined, unicode.IsDigit)}
}

// bestFor is the one spelling span answers best, where exactly one does.
func bestFor(text string, span []token, forms []form, known map[string]bool) (candidate, bool) {
	first, last := span[0], span[len(span)-1]
	if first.stop || last.stop {
		return candidate{}, false
	}
	var joined strings.Builder
	for i, t := range span {
		// A multi-word span is words apart by spaces alone, none a letter.
		if t.digit || len(span) > 1 && (len([]rune(t.joined)) < 2 || i > 0 && strings.TrimSpace(text[span[i-1].end:t.start]) != "") {
			return candidate{}, false
		}
		joined.WriteString(t.joined)
	}
	heard := joined.String()
	surface := text[first.start:last.end]
	capital := unicode.IsUpper([]rune(surface)[0])
	if known[heard] {
		// Already some entry's spelling: right as it stands, or wrong only in
		// spacing or diacritics, which is worth writing alone; never in case
		// or an apostrophe alone, nor for one word of a person's name, which
		// is as likely somebody else's.
		var fix candidate
		for _, f := range forms {
			switch {
			case f.joined != heard:
			case !capital || f.exact || strings.EqualFold(surface, strings.ReplaceAll(f.spelling, "-", " ")) ||
				strings.EqualFold(surface, f.spelling) || strings.ContainsAny(surface, "'’"):
				return candidate{}, false
			case fix.score == 0:
				fix = candidate{form: f, score: 1}
			}
		}
		return fix, fix.score > 0
	}
	n := len([]rune(heard))
	every := !slices.ContainsFunc(span, func(t token) bool { return !unicode.IsUpper([]rune(text[t.start:t.end])[0]) })
	var key struct{ cologne, metaphone string }
	var best, second candidate
	for _, f := range forms {
		budget := editBudget(f.runes)
		if f.exact || !capital || f.person && !every || budget == 0 || len(span) > f.words+1 || abs(n-f.runes) > budget {
			continue
		}
		if strings.HasPrefix(heard, f.joined) && n-f.runes <= 2 {
			continue // an inflection of a right spelling
		}
		if key.cologne == "" {
			key.cologne, key.metaphone = cologne(heard), metaphone(heard)
		}
		if key.cologne != f.cologne && key.metaphone != f.metaphone {
			continue
		}
		d := levenshtein(heard, f.joined)
		if d == 0 || d > budget {
			continue
		}
		score := 1 - float64(d)/float64(max(n, f.runes))
		switch {
		case score > best.score:
			if best.form.spelling != f.spelling {
				second = best
			}
			best = candidate{form: f, score: score}
		case score > second.score && f.spelling != best.form.spelling:
			second = candidate{form: f, score: score}
		}
	}
	if best.score == 0 || second.score >= best.score-0.1 && second.score > 0 {
		return candidate{}, false
	}
	return best, true
}

// editBudget is how many edits a spelling of n letters may be heard with:
// none below five letters, where a near miss is as likely another word.
func editBudget(n int) int {
	switch {
	case n < 5:
		return 0
	case n < 8:
		return 1
	case n < 12:
		return 2
	}
	return 3
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	row := make([]int, len(rb)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		prev := row[0]
		row[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			prev, row[j] = row[j], min(row[j]+1, row[j-1]+1, prev+cost)
		}
	}
	return row[len(rb)]
}

// cologne is the Kölner Phonetik code of a folded word.
func cologne(word string) string {
	var letters []rune
	for _, r := range word {
		if r >= 'a' && r <= 'z' {
			letters = append(letters, r)
		}
	}
	var codes []byte
	for i, c := range letters {
		var prev, next rune
		if i > 0 {
			prev = letters[i-1]
		}
		if i+1 < len(letters) {
			next = letters[i+1]
		}
		in := func(r rune, set string) bool { return r != 0 && strings.ContainsRune(set, r) }
		switch c {
		case 'a', 'e', 'i', 'j', 'o', 'u', 'y':
			codes = append(codes, '0')
		case 'b':
			codes = append(codes, '1')
		case 'p':
			if next == 'h' {
				codes = append(codes, '3')
			} else {
				codes = append(codes, '1')
			}
		case 'd', 't':
			if in(next, "csz") {
				codes = append(codes, '8')
			} else {
				codes = append(codes, '2')
			}
		case 'f', 'v', 'w':
			codes = append(codes, '3')
		case 'g', 'k', 'q':
			codes = append(codes, '4')
		case 'c':
			switch {
			case i == 0 && in(next, "ahkloqrux"), i > 0 && !in(prev, "sz") && in(next, "ahkoqux"):
				codes = append(codes, '4')
			default:
				codes = append(codes, '8')
			}
		case 'x':
			if in(prev, "ckq") {
				codes = append(codes, '8')
			} else {
				codes = append(codes, '4', '8')
			}
		case 'l':
			codes = append(codes, '5')
		case 'm', 'n':
			codes = append(codes, '6')
		case 'r':
			codes = append(codes, '7')
		case 's', 'z':
			codes = append(codes, '8')
		}
	}
	var out []byte
	for i, c := range codes {
		if i > 0 && c == codes[i-1] || c == '0' && i > 0 {
			continue
		}
		out = append(out, c)
	}
	return string(out)
}

// metaphone is a simplified Metaphone key of a folded word, for English.
func metaphone(word string) string {
	var w []byte
	for i := 0; i < len(word); i++ {
		if c := word[i]; c >= 'a' && c <= 'z' {
			w = append(w, c)
		}
	}
	s := string(w)
	switch {
	case s == "":
		return ""
	case strings.HasPrefix(s, "kn"), strings.HasPrefix(s, "gn"), strings.HasPrefix(s, "pn"), strings.HasPrefix(s, "ae"), strings.HasPrefix(s, "wr"):
		s = s[1:]
	case s[0] == 'x':
		s = "s" + s[1:]
	case strings.HasPrefix(s, "wh"):
		s = "w" + s[2:]
	}
	at := func(i int) byte {
		if i < 0 || i >= len(s) {
			return 0
		}
		return s[i]
	}
	vowel := func(c byte) bool { return c != 0 && strings.IndexByte("aeiou", c) >= 0 }
	soft := func(c byte) bool { return c != 0 && strings.IndexByte("iey", c) >= 0 }
	var out []byte
	for i := 0; i < len(s); i++ {
		c, prev, next, next2 := s[i], at(i-1), at(i+1), at(i+2)
		if c == prev && c != 'c' {
			continue
		}
		switch c {
		case 'a', 'e', 'i', 'o', 'u':
			if i == 0 {
				out = append(out, c-32)
			}
		case 'b':
			if prev != 'm' || i != len(s)-1 {
				out = append(out, 'B')
			}
		case 'c':
			switch {
			case next == 'i' && next2 == 'a', next == 'h' && prev != 's':
				out = append(out, 'X')
			case soft(next):
				if prev != 's' {
					out = append(out, 'S')
				}
			default:
				out = append(out, 'K')
			}
		case 'd':
			if next == 'g' && soft(next2) {
				out = append(out, 'J')
				i++
			} else {
				out = append(out, 'T')
			}
		case 'g':
			switch {
			case next == 'h' && next2 != 0 && !vowel(next2):
			case next == 'n' && (next2 == 0 || s[i+2:] == "ed"):
			case soft(next) && prev != 'g':
				out = append(out, 'J')
			default:
				out = append(out, 'K')
			}
		case 'h':
			if vowel(next) && (prev == 0 || strings.IndexByte("cgpst", prev) < 0) {
				out = append(out, 'H')
			}
		case 'k':
			if prev != 'c' {
				out = append(out, 'K')
			}
		case 'p':
			if next == 'h' {
				out = append(out, 'F')
				i++
			} else {
				out = append(out, 'P')
			}
		case 'q':
			out = append(out, 'K')
		case 's':
			switch {
			case next == 'h':
				out = append(out, 'X')
				i++
			case next == 'i' && (next2 == 'o' || next2 == 'a'):
				out = append(out, 'X')
			default:
				out = append(out, 'S')
			}
		case 't':
			switch {
			case next == 'i' && (next2 == 'o' || next2 == 'a'):
				out = append(out, 'X')
			case next == 'h':
				out = append(out, '0')
				i++
			case next == 'c' && next2 == 'h':
			default:
				out = append(out, 'T')
			}
		case 'v':
			out = append(out, 'F')
		case 'w', 'y':
			if vowel(next) {
				out = append(out, c-32)
			}
		case 'x':
			out = append(out, 'K', 'S')
		case 'z':
			out = append(out, 'S')
		default:
			out = append(out, c-32)
		}
	}
	return string(out)
}

// stopWords are frequent German and English words, folded, that a name is
// never taken to be heard as, nor a multi-word span to start or end in.
var stopWords = func() map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(`
a about above after again against all also am an and any are as at be because been before being below
between both but by can could did do does doing down during each few for from further had has have
having he her here hers herself him himself his how i if in into is it its itself just let me more most
my myself no nor not now of off on once only or other our ours out over own same she should so some
such than that the their theirs them then there these they this those through to too under until up
very was we were what when where which while who whom why will with would you your yours yourself
yeah yes okay ok right well like know think mean really actually maybe sure thing things something
nothing everything anything people person time times year years day days week weeks month today
tomorrow yesterday good great fine better best bad new old first last next little much many lot lots
one two three four five six seven eight nine ten hundred thousand make made get got go going gone
come came see saw look want need say said tell told ask asked work working works data sample samples
field fields trial trials soil result results point question buyer later early still even
ever never always again already back front side part parts place case cases way ways kind sort
der die das den dem des ein eine einer eines einem einen und oder aber doch denn weil dass wenn als
ob wie wo was wer wen wem ich du er sie es wir ihr mich dich sich uns euch mir dir ihm ihn ihnen
mein dein sein seine ihre unser euer nicht kein keine keinen nur auch noch schon sehr mehr viel
viele wenig immer nie jetzt dann da hier dort heute morgen gestern mal halt eben ja nein genau also
gut super okay bitte danke ist sind war waren bin bist hat haben hatte hatten wird werden wurde
wurden kann konnen muss mussen soll sollen will wollen mochte mit von zu zum zur bei nach aus auf
an am im in ins vor hinter uber unter neben zwischen durch fur gegen ohne um bis seit
so man etwas nichts alles alle jeder jede jedes dieser diese dieses welche welcher
uh um uhm hm hmm mhm oh ah aha ahm group team company use user
bauer bauern boden felder feld versuch versuche probe proben daten ergebnis ergebnisse woche
jahr jahre tag tage frage sache sachen leute ding dinge teil teile seite weise
`) {
		set[w] = true
	}
	return set
}()
