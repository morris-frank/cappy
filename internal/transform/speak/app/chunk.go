package app

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// A part is one synthesis request's text plus the pause that separates it from
// the part after it. The pause is a property of the *boundary the split fell
// on*, not of the text: a cut between two paragraphs earns a longer silence
// than a cut between two sentences, because that is what the writing already
// meant. The last part's gap is never used — nothing follows it. voice is
// Synthesizer's index and reference a Cloner's recording, both set only by
// SpeakTurns.
type part struct {
	text      string
	gap       time.Duration
	voice     int
	reference []byte
}

// The gaps inserted at a join, by the boundary the cut fell on. They are tuned
// by ear against the legacy text-to-speech.py output rather than derived from
// anything: a provider ends every request on its own natural fall, so a cut
// between sentences needs only enough silence to stop the two takes abutting,
// while a paragraph cut should read as a deliberate pause.
//
// A cut inside a sentence gets no silence at all. Splitting there is already
// the compromise; a pause mid-clause would announce it.
const (
	paragraphGap = 280 * time.Millisecond
	sentenceGap  = 140 * time.Millisecond
	wordGap      = 0
)

// paragraphBreak matches a blank-line separator, tolerating trailing spaces on
// the blank line — a real note has them and a paragraph that failed to split
// because of one would silently become an oversize piece.
var paragraphBreak = regexp.MustCompile(`\n[ \t]*(?:\n[ \t]*)+`)

// sentenceEnd matches a sentence terminator, any closing quotes or brackets
// that belong with it, and the whitespace after. The terminator stays with the
// sentence it ends; only the whitespace is consumed.
//
// This is deliberately naive: it splits "e.g. this" and "Dr. Meyer" one word
// early. That costs a slightly shorter part and nothing else, because sentences
// are only ever *packed back together* up to the request limit — a wrong split
// here is invisible unless it lands exactly on a part boundary. A real
// abbreviation list would be a dependency and a maintenance surface for a
// defect that cannot be heard.
var sentenceEnd = regexp.MustCompile(`[.!?…]["'”’)\]]*\s+`)

// split cuts text into parts no longer than limit runes each, breaking at the
// coarsest boundary that works: paragraph, then sentence, then word, and only
// then mid-word.
//
// Parts are packed greedily — each one is filled as full as it can go — which
// is the whole reason this is not a simple every-N-characters cut. Every
// request is an independent generation, so timbre and pace shift a little
// across the join no matter what; fewer requests means fewer shifts, and
// breaking where the writing already pauses puts the shift where a listener
// expects one. Neither trick removes the drift, and nothing available here can:
// the provider takes no handle on a previous take.
func split(text string, limit int) []part {
	return pack(paragraphBreak.Split(text, -1), "\n\n", paragraphGap, limit, splitParagraph)
}

// splitParagraph handles one paragraph that does not fit in a request on its
// own, by sentences.
func splitParagraph(paragraph string, limit int) []part {
	sentences := splitSentences(paragraph)
	if len(sentences) > 1 {
		return pack(sentences, " ", sentenceGap, limit, splitSentence)
	}
	return splitSentence(paragraph, limit)
}

// splitSentence handles one sentence longer than a whole request, by words.
func splitSentence(sentence string, limit int) []part {
	words := strings.Fields(sentence)
	if len(words) > 1 {
		return pack(words, " ", wordGap, limit, cutRunes)
	}
	return cutRunes(sentence, limit)
}

// cutRunes is the last resort: a single word longer than an entire request.
// It cuts on rune boundaries so the text stays valid UTF-8, which a byte cut
// would not guarantee. Nothing in a spoken document reaches here except a URL
// or a base64 blob, and both of those are already unlistenable — this exists so
// that such an input is merely bad rather than an error.
func cutRunes(word string, limit int) []part {
	var parts []part
	runes := []rune(word)
	for len(runes) > limit {
		parts = append(parts, part{text: string(runes[:limit]), gap: wordGap})
		runes = runes[limit:]
	}
	if len(runes) > 0 {
		parts = append(parts, part{text: string(runes), gap: wordGap})
	}
	return parts
}

// pack greedily fills parts with pieces joined by sep, never exceeding limit
// runes, and gives each completed part the gap of the boundary it was cut on.
// A piece that does not fit in a request by itself is handed to finer, which
// splits it at the next boundary down.
func pack(pieces []string, sep string, gap time.Duration, limit int, finer func(string, int) []part) []part {
	var (
		parts   []part
		current []string
		length  int
	)
	sepLen := utf8.RuneCountInString(sep)

	flush := func() {
		if len(current) == 0 {
			return
		}
		parts = append(parts, part{text: strings.Join(current, sep), gap: gap})
		current, length = nil, 0
	}

	for _, piece := range pieces {
		piece = strings.TrimSpace(piece)
		if piece == "" {
			continue
		}
		size := utf8.RuneCountInString(piece)

		if size > limit {
			flush()
			sub := finer(piece, limit)
			// The last of the finer parts ends where *this* level's boundary
			// is, so it takes this level's gap. Without this the pause after a
			// long paragraph would be the one that belongs inside it.
			if len(sub) > 0 {
				sub[len(sub)-1].gap = gap
			}
			parts = append(parts, sub...)
			continue
		}

		joinLen := 0
		if len(current) > 0 {
			joinLen = sepLen
		}
		if length+joinLen+size > limit {
			flush()
			joinLen = 0
		}
		current = append(current, piece)
		length += joinLen + size
	}
	flush()

	return parts
}

// splitSentences cuts a paragraph after each sentence terminator, keeping the
// terminator with the sentence and dropping the whitespace between.
func splitSentences(paragraph string) []string {
	var (
		sentences []string
		start     int
	)
	for _, match := range sentenceEnd.FindAllStringIndex(paragraph, -1) {
		sentences = append(sentences, strings.TrimSpace(paragraph[start:match[1]]))
		start = match[1]
	}
	if tail := strings.TrimSpace(paragraph[start:]); tail != "" {
		sentences = append(sentences, tail)
	}
	return sentences
}
