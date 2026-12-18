// Package app holds speak's use case: turn plain text into speech through a
// Synthesizer port, then package the result as a playable WAV file. Reading
// the input file, resolving credentials, and writing the output to disk are
// composition-root concerns (see cmd/cappy-worker/speak.go), not this package's —
// this package is a pure function of the text it is given plus the port
// below. There is no separate domain package: the invariants here (input text
// must be non-empty and under MaxInputChars; a request must be under
// MaxRequestChars) are small enough to live directly alongside the use case
// that enforces them.
//
// Text longer than one request is split and rejoined here rather than refused
// — see chunk.go for where the cuts fall and why. Speak asks one request at a
// time: the parts are joined in order, and a provider rate limit hit halfway
// through a long document would otherwise spend the whole document's budget
// before failing. SpeakTurns asks TurnWorkers at once, because a meeting's
// hundreds of requests one at a time outlast the desk's wait (239 took over
// ten minutes on 2026-10-29); the first failure still stops it asking, so at
// most TurnWorkers-1 more are spent.
//
// Nothing is reported while a long synthesis runs, deliberately:
// progress.Stages describes one paid call's lifecycle and has no vocabulary
// for "part 3 of 7", so reporting waits for a port that does.
package app

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxRequestChars bounds one synthesis request. It is the provider's
	// limit, not a choice: text above it is split into several requests whose
	// audio is joined back together.
	MaxRequestChars = 3000

	// MaxParts bounds how many requests one Speak call will make. It is a cost
	// guard and nothing else — every part is a paid generation, and the input
	// is a file path, so `cappy-worker speech say` pointed at the wrong file should stop
	// rather than quietly buy six hours of audio. At the ceiling that is about
	// five hours of speech, which is far past anything a person will listen to.
	MaxParts = 100

	// MaxInputChars bounds the whole input, and is exactly what MaxParts
	// permits: one number to state, and no way for the two to disagree.
	MaxInputChars = MaxRequestChars * MaxParts

	// TurnWorkers is how many of SpeakTurns' requests are in flight at once.
	TurnWorkers = 8
)

// ErrRejected is the provider refusing the text itself, as its content
// moderation does: the words are the caller's to change, so a surface says
// them rather than reporting a failure.
var ErrRejected = errors.New("the speech model rejected the text")

// Synthesizer turns text into raw PCM audio, as SampleRate and Channels
// state, in one of the provider's voices.
// Implemented by internal/transform/speak/adapter/openrouter. voice is an
// index and not a name: which voices exist is the adapter's, which speaker
// gets which is this package's, and an index past the adapter's last wraps.
// Its register contract: an even index is a female voice, an odd one a male
// voice, VoicesPerRegister of each.
type Synthesizer interface {
	Synthesize(ctx context.Context, text string, voice int) ([]byte, error)
}

// VoicesPerRegister is how many voices a Synthesizer has in each register.
const VoicesPerRegister = 3

// Cloner speaks text in one person's own voice, cloned from reference, a WAV
// recording of them, answering PCM as Synthesizer does. Implemented by
// internal/transform/speak/adapter/openrouter.
type Cloner interface {
	Clone(ctx context.Context, text string, reference []byte) ([]byte, error)
}

// Register is which of a Synthesizer's two registers a speaker is voiced in.
// The zero value is unknown, and takes whichever voice is free.
type Register int

const (
	RegisterUnknown Register = iota
	RegisterFemale
	RegisterMale
)

// Registrar says which register each name is likely voiced in. It never
// fails: a name it cannot answer for is left out, and is RegisterUnknown.
type Registrar interface {
	Registers(ctx context.Context, names []string) map[string]Register
}

// Cast is who SpeakTurns can voice better than a stock voice in turn: each
// known person's reference recording by their name, spoken through Cloner,
// and a Registrar for everyone else. Either half may be empty.
type Cast struct {
	Cloner     Cloner
	References map[string][]byte
	Registrar  Registrar
}

// Turn is one speaker's words in a transcript. Speaker only tells turns
// apart; it is never spoken.
type Turn struct {
	Speaker string
	Text    string
}

// Speaker is speak's use case: validate input text, synthesize it in as few
// requests as the provider's limit allows, and wrap the joined result as a
// WAV file's bytes.
type Speaker struct {
	synth Synthesizer
	draw  func(n int) int
}

// Option configures a Speaker.
type Option func(*Speaker)

// WithVoiceDraw replaces the randomness Speak draws its voice with: draw(n)
// answers an index in [0, n). The default is math/rand/v2's IntN; a test pins
// the draw by passing one that answers a constant.
func WithVoiceDraw(draw func(n int) int) Option {
	return func(s *Speaker) { s.draw = draw }
}

func NewSpeaker(synth Synthesizer, opts ...Option) *Speaker {
	s := &Speaker{synth: synth, draw: rand.IntN}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Speak synthesizes text into a complete WAV file's bytes, in one request per
// part (see split), every part in one stock voice drawn at random for this
// call from all 2*VoicesPerRegister, so the default voice varies from one
// call to the next but never within one. SpeakTurns, by contrast, keeps a
// name's voice stable across transcripts (stockVoices). text is expected to already be trimmed by the caller (see
// cmd/cappy-worker/speak.go) — this method does not itself strip whitespace, so a
// caller that skips trimming gets an honest length check against what it
// actually sent.
func (s *Speaker) Speak(ctx context.Context, text string) ([]byte, error) {
	if text == "" {
		return nil, fmt.Errorf("speak: input text is empty")
	}
	if n := utf8.RuneCountInString(text); n > MaxInputChars {
		return nil, fmt.Errorf("speak: input is %d characters, which exceeds the %d character limit (%d requests of %d)", n, MaxInputChars, MaxParts, MaxRequestChars)
	}

	parts := split(text, MaxRequestChars)
	voice := s.draw(2 * VoicesPerRegister)
	for i := range parts {
		parts[i].voice = voice
	}
	return s.synthesize(ctx, parts, 1, nil)
}

// SpeakTurns synthesizes a transcript with a voice per speaker: a known
// person's own, cloned through cast, else a stock voice in their register
// that the same name keeps in every transcript (stockVoices). A speaker's
// consecutive turns are one turn, and a change of speaker is a paragraph's
// pause. It has no request cap, unlike Speak: the operator dropped it on
// 2026-11-09, so a meeting is bounded only by what its caller can send.
func (s *Speaker) SpeakTurns(ctx context.Context, turns []Turn, cast Cast) ([]byte, error) {
	merged := mergeTurns(turns)
	if len(merged) == 0 {
		return nil, fmt.Errorf("speak: the transcript has no words")
	}

	references, voices := castVoices(ctx, merged, cast)
	return s.synthesize(ctx, turnParts(merged, voices, references), TurnWorkers, cast.Cloner)
}

// castVoices decides how each speaker in turns is voiced: a speaker cast has
// a reference recording for (referenceFor), and a Cloner to speak it, is
// answered in references; everyone else gets a stock voice in voices, in the
// register cast's Registrar, if any, says.
func castVoices(ctx context.Context, turns []Turn, cast Cast) (references map[string][]byte, voices map[string]int) {
	references = map[string][]byte{}
	var stock []string
	for _, t := range turns {
		if _, seen := references[t.Speaker]; seen || slices.Contains(stock, t.Speaker) {
			continue
		}
		if ref := referenceFor(t.Speaker, cast.References); ref != nil && cast.Cloner != nil {
			references[t.Speaker] = ref
		} else {
			stock = append(stock, t.Speaker)
		}
	}
	var registers map[string]Register
	if cast.Registrar != nil && len(stock) > 0 {
		registers = cast.Registrar.Registers(ctx, stock)
	}
	return references, stockVoices(stock, registers)
}

// turnParts splits each turn into requests in its speaker's voice, a
// paragraph's pause after the last of each.
func turnParts(turns []Turn, voices map[string]int, references map[string][]byte) []part {
	var parts []part
	for _, t := range turns {
		turn := split(t.Text, MaxRequestChars)
		for i := range turn {
			turn[i].voice = voices[t.Speaker]
			turn[i].reference = references[t.Speaker]
		}
		turn[len(turn)-1].gap = paragraphGap
		parts = append(parts, turn...)
	}
	return parts
}

// referenceFor is name's reference recording: the one whose name is name's,
// ignoring case, a trailing <address> and an address's domain, else the only
// one whose name starts with name or that name starts with, as whole words
// ("Bruno" for "Bruno Steinkraus") or with the shorter at least minPrefix
// runes, since Teams truncates a label ("Hugo St"). Two candidates are none.
func referenceFor(name string, references map[string][]byte) []byte {
	key := nameKey(name)
	var match []byte
	matches := 0
	for known, ref := range references {
		k := nameKey(known)
		if k == key {
			return ref
		}
		short, long := k, key
		if utf8.RuneCountInString(short) > utf8.RuneCountInString(long) {
			short, long = long, short
		}
		if strings.HasPrefix(long, short+" ") || utf8.RuneCountInString(short) >= minPrefix && strings.HasPrefix(long, short) {
			match, matches = ref, matches+1
		}
	}
	if matches == 1 {
		return match
	}
	return nil
}

// minPrefix keeps a two-letter label from matching somebody by prefix.
const minPrefix = 6

// nameKey is name lowercased, without a trailing <address>; a bare address
// is its local part with dots and underscores as spaces.
func nameKey(name string) string {
	if i := strings.Index(name, "<"); i > 0 {
		name = name[:i]
	}
	name = strings.Trim(strings.TrimSpace(name), "<>")
	if local, _, ok := strings.Cut(name, "@"); ok {
		name = strings.NewReplacer(".", " ", "_", " ").Replace(local)
	}
	return strings.ToLower(strings.TrimSpace(name))
}

// stockVoices gives each name a voice in its register, the one its hash
// prefers so it keeps that voice in every transcript, else the next free one
// in the same register, else its preferred one shared. Names are placed in
// sorted order, so who yields on a collision does not depend on who spoke
// first.
func stockVoices(names []string, registers map[string]Register) map[string]int {
	voices := map[string]int{}
	taken := map[int]bool{}
	for _, name := range slices.Sorted(slices.Values(names)) {
		var pool []int
		for v := range 2 * VoicesPerRegister {
			switch registers[name] {
			case RegisterFemale:
				if v%2 == 0 {
					pool = append(pool, v)
				}
			case RegisterMale:
				if v%2 == 1 {
					pool = append(pool, v)
				}
			default:
				pool = append(pool, v)
			}
		}
		h := fnv.New32a()
		_, _ = h.Write([]byte(nameKey(name)))
		first := int(h.Sum32() % uint32(len(pool))) //nolint:gosec // len(pool) is at most 2*VoicesPerRegister
		voice := pool[first]
		for i := range pool {
			if v := pool[(first+i)%len(pool)]; !taken[v] {
				voice = v
				break
			}
		}
		taken[voice] = true
		voices[name] = voice
	}
	return voices
}

// soundTag is a transcript's bracketed annotation, such as [laughter] or
// [inaudible]: a note about the audio, not words anybody said.
var soundTag = regexp.MustCompile(`\[[^\]]*\]`)

// mergeTurns drops each turn's sound tags, drops a turn left with no letter
// or digit, and joins a speaker's consecutive turns as paragraphs. A turn of
// only an emoji, a tag or punctuation is one a provider refuses: measured on
// 2026-10-29, ElevenLabs and AssemblyAI refused a lone emoji, ElevenLabs and
// Gemini 3.1 a lone [laughter], the last as content moderation.
func mergeTurns(turns []Turn) []Turn {
	var merged []Turn
	for _, t := range turns {
		text := strings.Join(strings.Fields(soundTag.ReplaceAllString(t.Text, " ")), " ")
		switch {
		case !strings.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }):
		case len(merged) > 0 && merged[len(merged)-1].Speaker == t.Speaker:
			merged[len(merged)-1].Text += "\n\n" + text
		default:
			merged = append(merged, Turn{Speaker: t.Speaker, Text: text})
		}
	}
	return merged
}

// synthesize asks for every part's audio, a part carrying a reference
// through cloner, and joins it into one WAV file.
func (s *Speaker) synthesize(ctx context.Context, parts []part, workers int, cloner Cloner) ([]byte, error) {
	audio, err := askAll(ctx, len(parts), workers, func(ctx context.Context, i int) ([]byte, error) {
		return s.speak(ctx, parts[i], cloner)
	})
	if err != nil {
		return nil, err
	}
	return wrapWAV(join(parts, audio)), nil
}

// askAll makes n requests, up to workers at once, and answers their audio in
// order. The first failure wins: it names its part, and cancels the requests
// still in flight and every one not yet asked.
func askAll(ctx context.Context, n, workers int, ask func(ctx context.Context, i int) ([]byte, error)) ([][]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		audio = make([][]byte, n)
		slots = make(chan struct{}, workers)
		wg    sync.WaitGroup
		once  sync.Once
		first error
	)
	for i := range n {
		slots <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			pcm, err := ask(ctx, i)
			if err != nil {
				// The part number is in the message because a failure at part 6
				// of 7 is a different situation from a failure at part 1: the
				// first is a provider that gave up partway and is worth
				// retrying, the second is an input or a credential.
				once.Do(func() {
					first = fmt.Errorf("speak: synthesize part %d of %d: %w", i+1, n, err)
					cancel()
				})
				return
			}
			audio[i] = pcm
		}()
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return audio, nil
}

// join concatenates the parts' PCM in order, each after the silence its
// preceding part's gap asks for.
func join(parts []part, audio [][]byte) []byte {
	var pcm []byte
	for i, a := range audio {
		if i > 0 {
			pcm = append(pcm, silence(parts[i-1].gap)...)
		}
		pcm = append(pcm, a...)
	}
	return pcm
}

// speak asks for one part, in a cloned voice where it carries a reference.
func (s *Speaker) speak(ctx context.Context, p part, cloner Cloner) ([]byte, error) {
	if p.reference != nil {
		return cloner.Clone(ctx, p.text, p.reference)
	}
	return s.synth.Synthesize(ctx, p.text, p.voice)
}

// SampleRate and Channels are the PCM a Synthesizer answers and the WAV
// header states: 24 kHz mono, signed 16-bit little-endian.
const (
	SampleRate    = 24000
	Channels      = 1
	bitsPerSample = 16
	headerSize    = 44
)

// silence returns d of quiet in the same PCM format the synthesizer returns,
// rounded down to a whole sample so a join can never leave a half sample
// behind and shift every byte after it into the wrong channel position.
func silence(d time.Duration) []byte {
	if d <= 0 {
		return nil
	}
	frameSize := Channels * bitsPerSample / 8
	samples := int(d.Seconds() * float64(SampleRate))
	return make([]byte, samples*frameSize)
}

// wrapWAV wraps raw 24kHz mono 16-bit signed little-endian PCM in a minimal
// 44-byte canonical RIFF/WAV header. The standard library has no WAV writer
// and the format is small and fully specified, so a dependency isn't
// warranted for it.
func wrapWAV(pcm []byte) []byte {
	byteRate := SampleRate * Channels * bitsPerSample / 8
	blockAlign := Channels * bitsPerSample / 8

	buf := make([]byte, headerSize+len(pcm))
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(headerSize-8+len(pcm))) //nolint:gosec // pcm sizes are far below uint32 range
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], uint16(Channels))
	binary.LittleEndian.PutUint32(buf[24:28], uint32(SampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(byteRate))
	binary.LittleEndian.PutUint16(buf[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(buf[34:36], uint16(bitsPerSample))
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(len(pcm))) //nolint:gosec // pcm sizes are far below uint32 range
	copy(buf[44:], pcm)
	return buf
}
