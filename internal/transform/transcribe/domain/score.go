package domain

import (
	"regexp"
	"sort"
	"strings"
)

// Segment is one timed, attributed span of a transcript, reference or
// hypothesis alike. Lang is the reference's language mark for the segment
// (LangOf reads it); a hypothesis's is ignored.
type Segment struct {
	Speaker string
	StartMs int
	EndMs   int
	Text    string
	Lang    string
}

// The language buckets a score is broken down by. Mixed is a code-switched
// segment, scored apart because that is where engines fail differently.
const (
	LangGerman  = "de"
	LangEnglish = "en"
	LangMixed   = "mixed"
	LangUnknown = "unknown"
)

// LangOf buckets a segment's BCP 47 tag: a regional tag by its language, "mul"
// (BCP 47's multiple languages) or "mixed" as mixed, anything else unknown
// rather than guessed.
func LangOf(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	base, _, _ := strings.Cut(tag, "-")
	switch base {
	case "de", "en":
		return base
	case "mul", "mixed":
		return LangMixed
	}
	return LangUnknown
}

// Counts is word error over Ref reference words: substitutions, deletions and
// insertions. A rate over no reference words is undefined, not zero.
type Counts struct {
	Sub, Del, Ins, Ref int
}

// Errors is substitutions, deletions and insertions together.
func (c Counts) Errors() int { return c.Sub + c.Del + c.Ins }

// Rate is Errors over Ref; ok is false when there is no reference word.
func (c Counts) Rate() (rate float64, ok bool) {
	if c.Ref == 0 {
		return 0, false
	}
	return float64(c.Errors()) / float64(c.Ref), true
}

func (c *Counts) add(o Counts) { c.Sub += o.Sub; c.Del += o.Del; c.Ins += o.Ins; c.Ref += o.Ref }

// Terms counts reference occurrences of listed domain terms and how many the
// aligned hypothesis missed, that is did not reproduce word for word.
type Terms struct {
	Occurrences, Missed int
}

// Names counts reference words said by a named speaker that the hypothesis
// aligned to a word, and how many of those it gave the same name. No
// permutation: a name is right or wrong as written. A hypothesis speaker left
// as a placeholder ("Speaker 2") is wrong.
type Names struct {
	Named, Correct int
}

// Breakdown is the four scores over one slice of a transcript.
type Breakdown struct {
	WER   Counts
	Terms Terms
	CpWER Counts
	Names Names
}

func (b *Breakdown) add(o Breakdown) {
	b.WER.add(o.WER)
	b.CpWER.add(o.CpWER)
	b.Terms.Occurrences += o.Terms.Occurrences
	b.Terms.Missed += o.Terms.Missed
	b.Names.Named += o.Names.Named
	b.Names.Correct += o.Names.Correct
}

// Report is a hypothesis scored against a reference: overall and by the
// reference segment's language.
type Report struct {
	Breakdown
	ByLang map[string]Breakdown
}

// Add pools another report into r, so a set of meetings scores as one.
func (r *Report) Add(o Report) {
	r.Breakdown.add(o.Breakdown)
	for lang, b := range o.ByLang {
		mine := r.ByLang[lang]
		mine.add(b)
		if r.ByLang == nil {
			r.ByLang = map[string]Breakdown{}
		}
		r.ByLang[lang] = mine
	}
}

// placeholder is a label that names no one: diarization's "Speaker 2",
// "SPEAKER_02", "Speaker A", a bare letter, or nothing.
var placeholder = regexp.MustCompile(`(?i)^(speaker[ _-]?-?\d+|speaker[ _-]?[a-z]|[a-z]|unknown|)$`)

// Named reports whether a speaker label is a person's name.
func Named(speaker string) bool { return !placeholder.MatchString(strings.TrimSpace(speaker)) }

func sameName(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// word is one normalised token and the segment it came from.
type word struct {
	tok     string
	speaker string
	lang    string
	mid     int // the segment's midpoint, ms
}

func words(segments []Segment) []word {
	segments = sortedByStart(segments)
	var out []word
	for _, s := range segments {
		lang := LangOf(s.Lang)
		for _, t := range Normalize(s.Text) {
			out = append(out, word{t, s.Speaker, lang, (s.StartMs + s.EndMs) / 2})
		}
	}
	return out
}

// sortedByStart orders by start, stably, so an untimed transcript keeps its
// written order.
func sortedByStart(segments []Segment) []Segment {
	s := append([]Segment(nil), segments...)
	sort.SliceStable(s, func(i, j int) bool { return s[i].StartMs < s[j].StartMs })
	return s
}

// Score measures hyp against ref. terms are domain terms, each one or more
// words, matched after Normalize.
func Score(ref, hyp []Segment, terms []string) Report {
	r := Report{ByLang: map[string]Breakdown{}}
	rw, hw := words(ref), words(hyp)
	bump := func(lang string, f func(*Breakdown)) {
		b := r.ByLang[lang]
		f(&b)
		r.ByLang[lang] = b
		f(&r.Breakdown)
	}

	// Word error, term error and names, from one alignment of the whole stream.
	ops := align(rw, hw)
	hypNamed := false
	for _, w := range hw {
		hypNamed = hypNamed || Named(w.speaker)
	}
	for _, w := range rw {
		bump(w.lang, func(b *Breakdown) { b.WER.Ref++ })
	}
	for _, o := range ops {
		switch o.kind {
		case opSub:
			bump(rw[o.r].lang, func(b *Breakdown) { b.WER.Sub++ })
		case opDel:
			bump(rw[o.r].lang, func(b *Breakdown) { b.WER.Del++ })
		case opIns:
			bump(insertionLang(o, rw, ref, hw), func(b *Breakdown) { b.WER.Ins++ })
		}
		if (o.kind == opMatch || o.kind == opSub) && hypNamed && Named(rw[o.r].speaker) {
			correct := sameName(rw[o.r].speaker, hw[o.h].speaker)
			bump(rw[o.r].lang, func(b *Breakdown) {
				b.Names.Named++
				if correct {
					b.Names.Correct++
				}
			})
		}
	}
	scoreTerms(rw, ops, terms, bump)

	// Speaker-attributed word error over the best one-to-one speaker mapping.
	refBy, refOrder := bySpeaker(rw)
	hypBy, hypOrder := bySpeaker(hw)
	n := max(len(refOrder), len(hypOrder))
	cost := make([][]int64, n)
	for i := range cost {
		cost[i] = make([]int64, n)
		for j := range cost[i] {
			switch {
			case i < len(refOrder) && j < len(hypOrder):
				cost[i][j] = int64(distance(refBy[refOrder[i]], hypBy[hypOrder[j]]))
			case i < len(refOrder):
				cost[i][j] = int64(len(refBy[refOrder[i]]))
			case j < len(hypOrder):
				cost[i][j] = int64(len(hypBy[hypOrder[j]]))
			}
		}
	}
	for i, j := range assign(cost) {
		var rs, hs []word
		if i < len(refOrder) {
			rs = refBy[refOrder[i]]
		}
		if j < len(hypOrder) {
			hs = hypBy[hypOrder[j]]
		}
		for _, w := range rs {
			bump(w.lang, func(b *Breakdown) { b.CpWER.Ref++ })
		}
		pairOps := align(rs, hs)
		for _, o := range pairOps {
			switch o.kind {
			case opSub:
				bump(rs[o.r].lang, func(b *Breakdown) { b.CpWER.Sub++ })
			case opDel:
				bump(rs[o.r].lang, func(b *Breakdown) { b.CpWER.Del++ })
			case opIns:
				bump(insertionLang(o, rs, ref, hs), func(b *Breakdown) { b.CpWER.Ins++ })
			}
		}
	}
	return r
}

// insertionLang gives an inserted hypothesis word the language of the
// reference word it sits after (else before) in the alignment; with no
// reference word there at all, the reference segment its own segment's
// midpoint falls in.
func insertionLang(o op, rw []word, ref []Segment, hw []word) string {
	if o.r > 0 {
		return rw[o.r-1].lang
	}
	if o.r < len(rw) {
		return rw[o.r].lang
	}
	mid := hw[o.h].mid
	for _, s := range ref {
		if s.StartMs <= mid && mid <= s.EndMs {
			return LangOf(s.Lang)
		}
	}
	return LangUnknown
}

func bySpeaker(ws []word) (map[string][]word, []string) {
	by := map[string][]word{}
	var order []string
	for _, w := range ws {
		if _, seen := by[w.speaker]; !seen {
			order = append(order, w.speaker)
		}
		by[w.speaker] = append(by[w.speaker], w)
	}
	return by, order
}

// scoreTerms finds each term in the reference stream and counts it missed
// unless every one of its words aligned as a match with nothing inserted
// between them.
func scoreTerms(rw []word, ops []op, terms []string, bump func(string, func(*Breakdown))) {
	matched := make([]bool, len(rw))
	insBefore := make([]bool, len(rw)+1)
	for _, o := range ops {
		switch o.kind {
		case opMatch:
			matched[o.r] = true
		case opIns:
			insBefore[o.r] = true
		}
	}
	for _, term := range terms {
		toks := Normalize(term)
		if len(toks) == 0 {
			continue
		}
		for i := 0; i+len(toks) <= len(rw); i++ {
			if !tokensAt(rw, i, toks) {
				continue
			}
			ok := true
			for k := i; k < i+len(toks); k++ {
				ok = ok && matched[k] && (k == i || !insBefore[k])
			}
			bump(rw[i].lang, func(b *Breakdown) {
				b.Terms.Occurrences++
				if !ok {
					b.Terms.Missed++
				}
			})
			i += len(toks) - 1
		}
	}
}

func tokensAt(rw []word, i int, toks []string) bool {
	for k, t := range toks {
		if rw[i+k].tok != t {
			return false
		}
	}
	return true
}
