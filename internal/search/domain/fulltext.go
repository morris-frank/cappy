package domain

// The full-text index: a ranked, typo-tolerant way to find one person's agent
// sessions, which a linear pass (Search) cannot answer fast enough — some
// 650 MB of turns on the workstation that holds them.
//
// Hand-rolled rather than Bleve: an inverted index of whole words with BM25 is
// a few hundred lines of standard library, where Bleve brings dozens of
// modules and its own on-disk format for the same two questions, which words
// are near a query word and which sessions hold them. The vocabulary is small
// (some 300 000 words over every session this workstation holds), so a query
// word's typos and completions are found by scanning all of it, without an
// automaton.
//
// A deliberate absence: embeddings. A session found by meaning would be an
// inferred claim with a model's provenance; this index finds only the words a
// session holds, or words a typo or two away from the ones asked.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	fulltextMagic = "mario-fulltext 1\n"
	// maxTermLen leaves out the hashes and base64 a session's tool output is
	// full of: nobody types one to find it.
	maxTermLen = 32
	// metaWeight is how many body words one word of a session's title, tags,
	// repository or branch counts as.
	metaWeight = 8
	// maxExpansions bounds the vocabulary words one query word reads the
	// postings of, so "re" does not read half the index.
	maxExpansions = 64
	bm25K1, bm25B = 1.2, 0.75
)

// How much a query word's match counts for, by how near it is: a completion
// or a typo is a hit, but never ahead of the word itself.
const (
	weightExact  = 1.0
	weightPrefix = 0.3
	weightTypo1  = 0.25
	weightTypo2  = 0.15
)

// TermCounts is one document's words and how often each occurs, its title and
// metadata weighted by metaWeight; Length is its unweighted word count.
type TermCounts struct {
	Counts map[string]uint32
	Length uint32
}

// CountTerms counts meta (title, tags, where it ran) and body (what was said),
// each cut into words by wordSpans and case folded.
func CountTerms(meta, body string) TermCounts {
	tc := TermCounts{Counts: map[string]uint32{}}
	for weight, text := range map[uint32]string{metaWeight: meta, 1: body} {
		for _, span := range wordSpans(text) {
			tc.Length++
			if span.End-span.Start <= maxTermLen {
				tc.Counts[strings.ToLower(text[span.Start:span.End])] += weight
			}
		}
	}
	return tc
}

type posting struct{ doc, freq uint32 }

type indexedDoc struct {
	id, version string
	length      uint32
}

// Builder holds an index being built or brought up to date: documents by
// number, and each word's postings in document order.
type Builder struct {
	docs  []indexedDoc
	terms map[string][]posting
}

func NewBuilder() *Builder { return &Builder{terms: map[string][]posting{}} }

// Add indexes one document, version being whatever tells a caller it changed.
func (b *Builder) Add(id, version string, tc TermCounts) {
	doc := uint32(len(b.docs))
	b.docs = append(b.docs, indexedDoc{id: id, version: version, length: tc.Length})
	for term, freq := range tc.Counts {
		b.terms[term] = append(b.terms[term], posting{doc, freq})
	}
}

// Keep drops every document keep refuses, so a changed one can be added again
// without reading the unchanged ones.
func (b *Builder) Keep(keep func(id, version string) bool) {
	renumber := make([]int64, len(b.docs))
	kept := b.docs[:0]
	for i, d := range b.docs {
		renumber[i] = -1
		if keep(d.id, d.version) {
			renumber[i] = int64(len(kept))
			kept = append(kept, d)
		}
	}
	b.docs = kept
	for term, postings := range b.terms {
		out := postings[:0]
		for _, p := range postings {
			if n := renumber[p.doc]; n >= 0 {
				out = append(out, posting{uint32(n), p.freq})
			}
		}
		if len(out) == 0 {
			delete(b.terms, term)
		} else {
			b.terms[term] = out
		}
	}
}

// Encode is the index as bytes: the documents, then every word in order with
// its document frequency and delta-coded postings, which OpenIndex reads
// without building a map.
func (b *Builder) Encode() []byte {
	out := []byte(fulltextMagic)
	out = binary.AppendUvarint(out, uint64(len(b.docs)))
	for _, d := range b.docs {
		out = appendString(out, d.id)
		out = appendString(out, d.version)
		out = binary.AppendUvarint(out, uint64(d.length))
	}
	out = binary.AppendUvarint(out, uint64(len(b.terms)))
	var block []byte
	for _, term := range slices.Sorted(maps.Keys(b.terms)) {
		postings := b.terms[term]
		slices.SortFunc(postings, func(x, y posting) int { return int(x.doc) - int(y.doc) })
		block = block[:0]
		prev := uint32(0)
		for _, p := range postings {
			block = binary.AppendUvarint(block, uint64(p.doc-prev))
			block = binary.AppendUvarint(block, uint64(p.freq))
			prev = p.doc
		}
		out = appendString(out, term)
		out = binary.AppendUvarint(out, uint64(len(postings)))
		out = binary.AppendUvarint(out, uint64(len(block)))
		out = append(out, block...)
	}
	return out
}

// DecodeBuilder reads an encoded index back into a Builder, to bring it up to
// date.
func DecodeBuilder(data []byte) (*Builder, error) {
	ix, err := OpenIndex(data)
	if err != nil {
		return nil, err
	}
	b := &Builder{docs: ix.docs, terms: map[string][]posting{}}
	err = ix.eachTerm(func(term []byte, df int, block []byte) error {
		postings, err := decodePostings(block, df)
		b.terms[string(term)] = postings
		return err
	})
	return b, err
}

// Index is an encoded index, read in place.
type Index struct {
	docs   []indexedDoc
	terms  []byte
	nterms uint64
	avgLen float64
}

var errCorrupt = errors.New("full-text index is truncated or corrupt")

// OpenIndex reads data's document table and leaves its words where they are.
// An index of another version is refused, and a caller rebuilds it.
func OpenIndex(data []byte) (Index, error) {
	rest, ok := bytes.CutPrefix(data, []byte(fulltextMagic))
	if !ok {
		return Index{}, fmt.Errorf("not a %q full-text index", strings.TrimSpace(fulltextMagic))
	}
	r := reader{buf: rest}
	ndocs := r.uvarint()
	ix := Index{docs: make([]indexedDoc, 0, min(ndocs, uint64(len(rest))))}
	total := 0.0
	for range ndocs {
		d := indexedDoc{id: r.string(), version: r.string(), length: uint32(r.uvarint())}
		total += float64(d.length)
		ix.docs = append(ix.docs, d)
	}
	ix.nterms = r.uvarint()
	if r.err != nil {
		return Index{}, r.err
	}
	ix.terms = r.buf
	if len(ix.docs) > 0 {
		ix.avgLen = max(total/float64(len(ix.docs)), 1)
	}
	return ix, nil
}

// Versions is each document's version by its id.
func (ix Index) Versions() map[string]string {
	versions := make(map[string]string, len(ix.docs))
	for _, d := range ix.docs {
		versions[d.id] = d.version
	}
	return versions
}

// Ranked is one document a search found and its score, highest first.
type Ranked struct {
	ID    string
	Score float64
}

// Found is a search's answer: the documents ranked, and for each query word
// itself and the vocabulary words it matched, which Snippet marks a line by.
type Found struct {
	Ranked []Ranked
	Terms  [][]string
}

type expansion struct {
	term   string
	weight float64
	df     int
	block  []byte
}

// Search ranks the documents holding every word of query — the word itself, a
// word it begins, or one a typo or two away (one for a word of four to seven
// letters, two from eight; a shorter word only as typed) — by BM25, each
// query word counting its best match in a document. At most limit are
// returned. A query with no word finds nothing.
func (ix Index) Search(query string, limit int) Found {
	queryTerms := parseQuery(query)
	found := Found{Ranked: []Ranked{}, Terms: make([][]string, len(queryTerms))}
	if len(queryTerms) == 0 {
		return found
	}
	score := make([]float64, len(ix.docs))
	matched := make([]int, len(ix.docs))
	best := make([]float64, len(ix.docs))
	for i, exp := range ix.expand(queryTerms) {
		found.Terms[i] = ix.scoreBest(queryTerms[i], exp, best)
		for d, s := range best {
			if s > 0 {
				score[d] += s
				matched[d]++
			}
		}
	}
	found.Ranked = ix.rank(score, matched, len(queryTerms), limit)
	return found
}

// parseQuery is query's words, case folded, each once in the order first met.
func parseQuery(query string) []string {
	var queryTerms []string
	for _, w := range words(strings.ToLower(query)) {
		if !slices.Contains(queryTerms, w) {
			queryTerms = append(queryTerms, w)
		}
	}
	return queryTerms
}

// expand is, for each query word, the vocabulary words near it, read in one
// pass over the index's words, the nearest and then the commonest first.
func (ix Index) expand(queryTerms []string) [][]expansion {
	expansions := make([][]expansion, len(queryTerms))
	_ = ix.eachTerm(func(term []byte, df int, block []byte) error {
		for i, q := range queryTerms {
			if w := nearness(q, term); w > 0 {
				expansions[i] = append(expansions[i], expansion{string(term), w, df, block})
			}
		}
		return nil
	})
	for _, exp := range expansions {
		slices.SortFunc(exp, func(x, y expansion) int {
			if x.weight != y.weight {
				return cmpDesc(x.weight, y.weight)
			}
			return y.df - x.df
		})
	}
	return expansions
}

// scoreBest fills best with each document's BM25 score for query word q, its
// best match among the first maxExpansions of exp, and returns q and the
// vocabulary words it matched.
func (ix Index) scoreBest(q string, exp []expansion, best []float64) []string {
	clear(best)
	terms := []string{q}
	n := float64(len(ix.docs))
	// A rarer misspelling never outweighs the word itself: its idf is
	// capped at the word's, where the index holds the word.
	ceiling := math.Inf(1)
	for _, e := range exp[:min(len(exp), maxExpansions)] {
		idf := min(math.Log(1+(n-float64(e.df)+0.5)/(float64(e.df)+0.5)), ceiling)
		if e.term == q {
			ceiling = idf
		} else {
			terms = append(terms, e.term)
		}
		postings, err := decodePostings(e.block, e.df)
		if err != nil {
			continue
		}
		for _, p := range postings {
			if int(p.doc) >= len(best) {
				continue
			}
			tf := float64(p.freq)
			norm := tf * (bm25K1 + 1) / (tf + bm25K1*(1-bm25B+bm25B*float64(ix.docs[p.doc].length)/ix.avgLen))
			best[p.doc] = max(best[p.doc], e.weight*idf*norm)
		}
	}
	return terms
}

// rank is the documents all want query words matched, highest score first and
// equals in document order, cut to limit.
func (ix Index) rank(score []float64, matched []int, want, limit int) []Ranked {
	ranked := []Ranked{}
	for d, s := range score {
		if matched[d] == want {
			ranked = append(ranked, Ranked{ID: ix.docs[d].id, Score: s})
		}
	}
	slices.SortStableFunc(ranked, func(x, y Ranked) int { return cmpDesc(x.Score, y.Score) })
	return ranked[:min(len(ranked), max(limit, 0))]
}

// nearness is how much term counts for query word q: weightExact for q
// itself, weightPrefix for a word q begins, a typo weight within the
// distance q's length allows, and 0 for anything else.
func nearness(q string, term []byte) float64 {
	switch {
	case string(term) == q:
		return weightExact
	case len(q) >= 2 && bytes.HasPrefix(term, []byte(q)):
		return weightPrefix
	}
	allowed := 0
	switch n := utf8.RuneCountInString(q); {
	case n >= 8:
		allowed = 2
	case n >= 4:
		allowed = 1
	}
	if allowed == 0 {
		return 0
	}
	switch d := typos(q, string(term), allowed); {
	case d > allowed:
		return 0
	case d == 1:
		return weightTypo1
	}
	return weightTypo2
}

// typos is the optimal-string-alignment distance between a and b — an
// insertion, deletion, substitution or swap of neighbours each one — or
// limit+1 where it is more than limit.
func typos(a, b string, limit int) int {
	if d := utf8.RuneCountInString(a) - utf8.RuneCountInString(b); d > limit || -d > limit {
		return limit + 1
	}
	x, y := []rune(a), []rune(b)
	prev2 := make([]int, len(y)+1)
	prev := make([]int, len(y)+1)
	cur := make([]int, len(y)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(x); i++ {
		cur[0] = i
		rowMin := i
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				cur[j] = min(cur[j], prev2[j-2]+1)
			}
			rowMin = min(rowMin, cur[j])
		}
		if rowMin > limit {
			return limit + 1
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return min(prev[len(y)], limit+1)
}

// Snippet is the line of text holding the most of a search's query words —
// each counted once, by itself or any word it matched — the first of equals,
// trimmed and cut to a window around its first match. It is "" where no line
// holds any.
func Snippet(text string, terms [][]string) string {
	bestLine, bestCount, bestAt := "", 0, 0
	for line := range strings.SplitSeq(text, "\n") {
		count, at := 0, -1
		for i := range terms {
			for _, span := range wordSpans(line) {
				if slices.Contains(terms[i], strings.ToLower(line[span.Start:span.End])) {
					count++
					if at < 0 || span.Start < at {
						at = span.Start
					}
					break
				}
			}
		}
		if count > bestCount {
			bestLine, bestCount, bestAt = line, count, at
		}
	}
	return window(bestLine, bestAt)
}

// window is line trimmed, and where long cut to snippetWidth bytes starting a
// little before at, on rune boundaries, an ellipsis marking each cut.
func window(line string, at int) string {
	const snippetWidth, lead = 240, 60
	if len(line) <= snippetWidth {
		return strings.TrimSpace(line)
	}
	start := max(at-lead, 0)
	for start > 0 && !utf8.RuneStart(line[start]) {
		start--
	}
	end := min(start+snippetWidth, len(line))
	for end < len(line) && !utf8.RuneStart(line[end]) {
		end++
	}
	out := strings.TrimSpace(line[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(line) {
		out += "…"
	}
	return out
}

func cmpDesc(x, y float64) int {
	switch {
	case x > y:
		return -1
	case x < y:
		return 1
	}
	return 0
}

// eachTerm walks the index's words in order, each with its document frequency
// and encoded postings.
func (ix Index) eachTerm(visit func(term []byte, df int, block []byte) error) error {
	r := reader{buf: ix.terms}
	for range ix.nterms {
		term := r.bytes()
		df := int(r.uvarint())
		block := r.bytesOf(r.uvarint())
		if r.err != nil {
			return r.err
		}
		if err := visit(term, df, block); err != nil {
			return err
		}
	}
	return nil
}

func decodePostings(block []byte, df int) ([]posting, error) {
	r := reader{buf: block}
	postings := make([]posting, 0, df)
	doc := uint64(0)
	for range df {
		doc += r.uvarint()
		postings = append(postings, posting{uint32(doc), uint32(r.uvarint())})
	}
	return postings, r.err
}

func appendString(out []byte, s string) []byte {
	return append(binary.AppendUvarint(out, uint64(len(s))), s...)
}

// reader reads uvarints and length-prefixed bytes, remembering the first
// failure rather than returning one per call.
type reader struct {
	buf []byte
	err error
}

func (r *reader) uvarint() uint64 {
	v, n := binary.Uvarint(r.buf)
	if n <= 0 {
		r.err, r.buf = errCorrupt, nil
		return 0
	}
	r.buf = r.buf[n:]
	return v
}

func (r *reader) bytesOf(n uint64) []byte {
	if n > uint64(len(r.buf)) {
		r.err, r.buf = errCorrupt, nil
		return nil
	}
	out := r.buf[:n]
	r.buf = r.buf[n:]
	return out
}

func (r *reader) bytes() []byte  { return r.bytesOf(r.uvarint()) }
func (r *reader) string() string { return string(r.bytes()) }
