// Package vtt parses WebVTT — the format Microsoft Teams hands out for a
// meeting transcript — into the utterances cappy assembles a meeting from.
//
// It is one flat package rather than a bounded context with domain/app/adapter
// layers: parsing text into values is a shared transform capability, like
// internal/platform/contenthash, and it has no invariants of its own to protect
// and no ports to declare. Wrapping a pure function in two layers so the
// directory shape matches the other transforms is exactly the empty
// architecture AGENTS.md's golden rule 4 forbids.
//
// A Teams cue is:
//
//	00:00:03.378 --> 00:00:11.018
//	<v Ada Example>Is that because there is no channel yet?</v>
//
// Every one of the 81 Teams transcripts on the author's machine is exactly
// that, with CRLF line endings and no cue identifiers. The tolerances below —
// cue identifiers, NOTE blocks, a two-component timestamp, a cue with no voice
// tag — are what WebVTT permits rather than what Teams was observed to emit;
// they cost a few lines and stop a Teams-side format change from silently
// yielding an empty transcript.
//
// It is deliberately not denied to either binary, unlike the transform
// vendors: it is a parser over bytes already on disk, and cappy-corpus's meeting
// assembly legitimately reads it. The boundary is the vendors, not the word
// "transform".
package vtt

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// UnknownSpeaker labels a cue that carries no voice tag. It is deliberately not
// the empty string: a downstream renderer that prints it makes the gap visible,
// where an empty name reads as a formatting bug.
const UnknownSpeaker = "Unknown"

// ErrNotWebVTT reports that the input does not begin with the WEBVTT signature.
//
// Parsing permissively would be worse than failing here: Graph's content
// endpoint answers a stale or unauthorized request with an HTML or JSON body,
// and a permissive parser turns that into a meeting with zero utterances —
// indistinguishable from a genuinely silent meeting, and published as one.
var ErrNotWebVTT = errors.New("vtt: input does not start with the WEBVTT signature")

// Utterance is one cue: who spoke, what they said, and when relative to the
// start of the recording. Cue *ranges* overlap when people talk over each other
// — a cue routinely starts before the previous one ends — so utterances are not
// disjoint turns and must not be treated as a partition of the meeting's
// duration. They are returned in document order, which is the order Teams
// emitted and the order the conversation reads in.
type Utterance struct {
	Speaker string
	Text    string
	Start   time.Duration
	End     time.Duration
}

var (
	// hh:mm:ss.mmm --> hh:mm:ss.mmm, with the hours component and the
	// fractional part both optional, as WebVTT allows.
	timecodeRE = regexp.MustCompile(
		`(?:(\d{1,3}):)?(\d{1,2}):(\d{2})(?:\.(\d{1,3}))?` +
			`[ \t]*-->[ \t]*` +
			`(?:(\d{1,3}):)?(\d{1,2}):(\d{2})(?:\.(\d{1,3}))?`,
	)
	// <v Speaker Name>text</v> — the closing tag is optional because Teams
	// omits it on a cue whose text runs to the end of the payload.
	voiceRE = regexp.MustCompile(`(?is)<v\s+([^>]+)>(.*?)(?:</v>)?$`)
	// Leftover cue spans (<c>, <i>, <00:00:01.000>) scrubbed from plain text.
	tagRE   = regexp.MustCompile(`<[^>]+>`)
	spaceRE = regexp.MustCompile(`\s+`)
)

// Parse reads WebVTT text and returns its cues in document order. A file with a
// valid signature and no cues is a valid empty transcript, not an error: Teams
// does emit one for a meeting nobody spoke in.
func Parse(text string) ([]Utterance, error) {
	text = strings.TrimSpace(
		strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n"))
	text = trimBeforeSignature(text)
	if !strings.HasPrefix(text, "WEBVTT") {
		return nil, ErrNotWebVTT
	}

	utterances := make([]Utterance, 0, 64)
	for _, block := range strings.Split(text, "\n\n") {
		utterance, ok := parseCue(block)
		if ok {
			utterances = append(utterances, utterance)
		}
	}
	return utterances, nil
}

// trimBeforeSignature drops anything sitting between the start of the input and
// the WEBVTT signature, when the two are on the same line.
//
// One tenant serves one transcript that begins with a single stray
// backtick and is otherwise a well-formed file. It is not local damage: a
// refetch under --on-changed=capture hashed identical to what was already
// stored, so those are the bytes Microsoft holds. Teams' own Recap declines to
// display that meeting's transcript, and a .vtt is not a file in anybody's
// OneDrive — only the .mp4 is — so cappy's copy is the only readable one. The
// corpus defines the contract (AGENTS.md), and a record one byte away from
// well-formed is a record.
//
// Two guards, and neither is a length bound: no defensible number exists, and
// what is being described is "before the signature", not "not much before it".
//
// Same line is the first. The second is that those bytes carry no letter and no
// digit, which is the one that does the work — "same line" alone was not enough
// and shipped a hole. What ErrNotWebVTT exists to catch is Graph answering a
// stale or unauthorized request with HTML or JSON, and the defence offered for
// the first guard was that such a body "names WEBVTT nowhere on its first line".
// A JSON error body is one line, so that reduced to a claim about Graph's prose:
//
//	{"error":{"code":"itemNotFound","message":"WEBVTT content unavailable"}}
//
// parsed to zero utterances and no error — a meeting published as silent, which
// is the exact outcome the sentinel is written to prevent. A message that says
// the word cannot be junk; a stray control byte or a backtick cannot be a
// message. That is the distinction, and it is a predicate rather than a count.
func trimBeforeSignature(text string) string {
	before, after, found := strings.Cut(text, "WEBVTT")
	if !found || before == "" || strings.Contains(before, "\n") {
		return text
	}
	if strings.ContainsFunc(before, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	}) {
		return text
	}
	return "WEBVTT" + after
}

// parseCue turns one blank-line-delimited block into an Utterance, reporting
// false for a block that is not a cue at all — the WEBVTT header, a NOTE, a
// STYLE or REGION block — or a cue whose payload is empty once tags are gone.
func parseCue(block string) (Utterance, bool) {
	lines := nonBlankLines(block)

	timeIndex := -1
	var match []string
	for i, line := range lines {
		if match = timecodeRE.FindStringSubmatch(line); match != nil {
			timeIndex = i
			break
		}
	}
	if timeIndex < 0 {
		return Utterance{}, false
	}

	// Lines before the timecode are the optional cue identifier; lines after it
	// are the payload, which Teams may wrap across several lines.
	speaker, text := parsePayload(lines[timeIndex+1:])
	if text == "" {
		return Utterance{}, false
	}

	return Utterance{
		Speaker: speaker,
		Text:    text,
		Start:   offset(match[1], match[2], match[3], match[4]),
		End:     offset(match[5], match[6], match[7], match[8]),
	}, true
}

func parsePayload(lines []string) (speaker, text string) {
	body := strings.TrimSpace(strings.Join(lines, " "))

	speaker = UnknownSpeaker
	if match := voiceRE.FindStringSubmatch(body); match != nil {
		if name := strings.TrimSpace(match[1]); name != "" {
			speaker = name
		}
		body = match[2]
	}

	return speaker, strings.TrimSpace(spaceRE.ReplaceAllString(tagRE.ReplaceAllString(body, ""), " "))
}

// offset builds the cue time. The components come straight from timecodeRE, so
// each is either empty or already known to be digits — strconv errors are
// impossible here and the zero value they yield is the honest answer anyway.
func offset(hours, minutes, seconds, millis string) time.Duration {
	h, _ := strconv.Atoi(hours)
	m, _ := strconv.Atoi(minutes)
	s, _ := strconv.Atoi(seconds)

	total := time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second
	if millis != "" {
		ms, _ := strconv.Atoi(millis + strings.Repeat("0", 3-len(millis)))
		total += time.Duration(ms) * time.Millisecond
	}
	return total
}

func nonBlankLines(block string) []string {
	lines := make([]string, 0, 4)
	for _, line := range strings.Split(block, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
