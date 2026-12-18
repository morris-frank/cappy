// Package domain is what `cappy-corpus corpus search` and serve's exact search
// mean by a match over the ingested corpus: one line of a document's markdown,
// or its title or locator, holding every query word in order, case-insensitive
// and at word boundaries (the operator's decision of 2026-10-17).
//
// A rejected alternative: every term a character subsequence of a line, the
// browsers' Filter rule. Over a whole corpus it matched nearly everything —
// "seed treatment" found 8349 documents, sourceUrl lines among them holding
// neither word — so a search here asks for words, not letters.
//
// A deliberate absence: this match reads no database, index, embedding or
// cache. It is one linear pass over the documents a caller projected a moment
// ago, so it cannot disagree with the browsers about what custody holds, and
// it cannot go stale. The semantic index (Chunks, and app's SemanticIndex) is
// a second, inferred way to find a document, and never replaces this one.
package domain

import (
	"strings"
	"unicode"
)

// Document is one thing a search can find, in the one shape every scope
// hands over: the source it came from, what it is called, where it is, and the
// markdown a reader would be handed for it.
type Document struct {
	Source   string
	Title    string
	Locator  string
	Markdown string
}

// Hit is one match, in the shape every scope answers with: the document's
// source, title and locator, the line that matched, and Marks, the byte spans
// of Line holding each query word, for a surface to highlight.
type Hit struct {
	Source  string
	Title   string
	Locator string
	Line    string
	Marks   []Span
}

// Span is the bytes [Start, End) of a Hit's Line.
type Span struct{ Start, End int }

// Search returns a hit per document one of whose lines, or its title or
// locator, holds every word of query in order, in the order docs arrived —
// the projector's order and never a relevance score: ranking is a judgement
// this rule makes none of. The hit's Line is the first such line, a markdown
// line before the title and the title before the locator. A query with no
// word matches nothing, because it asked no question.
func Search(docs []Document, query string) []Hit {
	terms := words(query)
	if len(terms) == 0 {
		return nil
	}

	var hits []Hit
	for _, doc := range docs {
		for _, line := range append(linesOf(doc.Markdown), doc.Title, doc.Locator) {
			if marks := inOrder(line, terms); marks != nil {
				hits = append(hits, Hit{Source: doc.Source, Title: doc.Title, Locator: doc.Locator, Line: line, Marks: marks})
				break
			}
		}
	}
	return hits
}

// inOrder is the spans of line holding each of terms, in order and each a
// whole word of it, case folded, or nil where line does not hold them all.
func inOrder(line string, terms []string) []Span {
	marks := make([]Span, 0, len(terms))
	for _, span := range wordSpans(line) {
		if strings.EqualFold(line[span.Start:span.End], terms[len(marks)]) {
			if marks = append(marks, span); len(marks) == len(terms) {
				return marks
			}
		}
	}
	return nil
}

// words is text's words, as wordSpans cuts them.
func words(text string) []string {
	var out []string
	for _, span := range wordSpans(text) {
		out = append(out, text[span.Start:span.End])
	}
	return out
}

// wordSpans cuts text into words, each a run of letters and digits, so a
// boundary is anything else: "sourceUrl:" holds the word "sourceurl", never
// "source", and "E. coli" the words "e" and "coli".
func wordSpans(text string) []Span {
	var spans []Span
	start := -1
	for i, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			spans = append(spans, Span{start, i})
			start = -1
		}
	}
	if start >= 0 {
		spans = append(spans, Span{start, len(text)})
	}
	return spans
}

// linesOf is the markdown's non-blank lines, trimmed.
func linesOf(markdown string) []string {
	var lines []string
	for _, line := range strings.Split(markdown, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
