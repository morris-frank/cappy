// Package plaintext reads a markdown or plain-text transcript into the
// utterances cappy assembles a meeting from. None of these exports carries a
// time per line, so every utterance is untimed.
//
// A line naming a speaker starts an utterance — "Name: words", or a bold
// "**Name:** words", "**Name**: words" or "**Name**" alone, as the legacy
// archive, Gemini and sp_ops_base export it — and every other line continues the one before.
// Lines before the first speaker, or a transcript naming none, as Google
// Recorder's .txt names none, are UnknownSpeaker's. A markdown heading, a
// whole-line HTML comment and a leading YAML frontmatter are the export's
// structure and not speech, so they are skipped, and so is the "· start–end"
// span cappy's own meeting note puts after a bold speaker: read back, a note
// is untimed like the rest.
//
// The label is narrow on purpose — at most four words, at most forty
// characters, starting with a letter and holding no punctuation a sentence
// would — because a colon inside a sentence is far more common than a speaker,
// and a sentence read as a speaker misattributes words, where a missed speaker
// only leaves them with the one before. For the same reason a label must be
// Named: a meeting summary filed as a transcript leads its paragraphs with
// "**Ada reinforced:**" or "**Current state**", and those are its structure.
//
// One flat package for vtt's reason: a pure function over bytes already in
// custody, with no invariants of its own and no ports.
package plaintext

import (
	"regexp"
	"strings"
	"unicode"
)

// UnknownSpeaker is vtt's word for words nobody is named for, so the two read
// alike downstream.
const UnknownSpeaker = "Unknown"

// Utterance is one speaker's run of lines, joined by single spaces.
type Utterance struct {
	Speaker string
	Text    string
}

// StampedLine is a cappy note's speaker line, `**label** · start–end`: its
// stamp makes it a speaker whatever the label holds (an email, say).
var StampedLine = regexp.MustCompile(`(?m)^\*\*([^*\n]+)\*\*\s*·\s*[\d:.]+–[\d:.]+[ \t]*(.*)$`)

const label = `([\p{L}][\p{L}\p{M}\d '’.-]{0,39})`

var (
	boldRE  = regexp.MustCompile(`^\*\*` + label + `:?\*\*:?(?:\s+(.*))?$`)
	plainRE = regexp.MustCompile(`^` + label + `:(?:\s+(.*))?$`)
	headRE  = regexp.MustCompile(`^#{1,6}(?:\s|$)`)
	fenceRE = regexp.MustCompile(`^<!--.*-->$`)
	spanRE  = regexp.MustCompile(`^·\s*[\d:.]+–[\d:.]+\s*`)
)

// Parse reads text into utterances in document order. Blank lines and headings
// are skipped; nothing spoken is no utterance.
func Parse(text string) []Utterance {
	var (
		utterances []Utterance
		current    *Utterance
	)
	lines := strings.Split(strings.TrimLeft(text, "\n"), "\n")
	if strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				lines = lines[i+1:]
				break
			}
		}
	}
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || headRE.MatchString(line) || fenceRE.MatchString(line) {
			continue
		}
		if speaker, words, ok := speakerLine(line); ok {
			utterances = append(utterances, Utterance{Speaker: speaker, Text: words})
			current = &utterances[len(utterances)-1]
			continue
		}
		if current == nil {
			utterances = append(utterances, Utterance{Speaker: UnknownSpeaker})
			current = &utterances[len(utterances)-1]
		}
		current.Text = strings.TrimSpace(current.Text + " " + line)
	}
	return utterances
}

func speakerLine(line string) (speaker, words string, ok bool) {
	if match := StampedLine.FindStringSubmatch(line); match != nil {
		return strings.TrimSpace(match[1]), strings.TrimSpace(match[2]), true
	}
	match := boldRE.FindStringSubmatch(line)
	if match == nil {
		match = plainRE.FindStringSubmatch(line)
	}
	if match == nil {
		return "", "", false
	}
	speaker = strings.TrimSpace(match[1])
	if len(strings.Fields(speaker)) > 4 || !Named(speaker) {
		return "", "", false
	}
	return speaker, spanRE.ReplaceAllString(strings.TrimSpace(match[2]), ""), true
}

// Named is whether label can name a speaker: every word capitalised, a
// number or a name's particle (Jan van Dijk), and no possessive. A summary's
// lead-ins ("Ada reinforced", "Ben's framing", "Current state") are not;
// placeholders ("Speaker 2") are, being a speaker nobody named.
func Named(label string) bool {
	if strings.Contains(label, "'s") || strings.Contains(label, "’s") {
		return false
	}
	for _, word := range strings.Fields(label) {
		first := []rune(word)[0]
		if !unicode.IsUpper(first) && !unicode.IsDigit(first) && !particles[word] && strings.ContainsFunc(word, unicode.IsLetter) {
			return false
		}
	}
	return label != ""
}

// particles are the lowercase words a name holds.
var particles = map[string]bool{"van": true, "von": true, "de": true, "der": true, "den": true, "del": true, "da": true, "das": true, "dos": true, "du": true, "le": true, "la": true, "y": true, "bin": true, "al": true, "zu": true, "ter": true, "ten": true}
