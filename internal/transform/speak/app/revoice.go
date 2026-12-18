package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"unicode/utf8"
)

// Revoicing is SpeakTurns' other shape: a conversation with a few speakers in
// stock voices, such as a NotebookLM audio overview's two hosts, spoken by a
// model that hears several turns at once, so their timing and reactions carry
// across the change of speaker. SpeakTurns asks one turn at a time because a
// meeting's cloned voices cannot share a request (a Fish request carries one
// reference recording) and a multi-voice answer cannot be cut back apart.

const (
	// RevoiceChunkTurns and RevoiceChunkChars bound one revoicing request. Fish
	// voiced a whole line in the other speaker's voice now and then when given
	// 21 turns in one request, and held every line when given 11, measured on
	// 2026-12-03; a few turns keep the conversation's flow without the drift.
	RevoiceChunkTurns = 6
	RevoiceChunkChars = 1500

	// revoiceWorkers is how many chunks are asked at once: a podcast is a few
	// dozen, and the free model's rate limit is unknown.
	revoiceWorkers = 4
)

// Dialoguer speaks several turns in one request, each in its voice, a
// provider's voice id, answering PCM as Synthesizer does. Implemented by
// internal/transform/speak/adapter/openrouter.
type Dialoguer interface {
	SpeakDialogue(ctx context.Context, model string, turns []VoicedTurn) ([]byte, error)
}

// VoicedTurn is one turn of a Dialoguer request.
type VoicedTurn struct {
	Text  string
	Voice string
}

// VoicePool is the stock voices a revoicing draws its cast from, by register.
type VoicePool struct {
	Female, Male []string
}

// Revoiced is a revoicing's WAV file and what made it.
type Revoiced struct {
	WAV   []byte
	Model string
	// Cast is each speaker's voice, in the order they first speak.
	Cast []VoicedTurn
}

// Revoicer revoices transcripts through a Dialoguer.
type Revoicer struct {
	dialoguer Dialoguer
	models    []string
	pool      VoicePool
	draw      func(n int) int
	pinned    map[string]string
}

// NewRevoicer speaks with the first of models that voices every chunk, the
// rest being fallbacks, in voices drawn from pool.
func NewRevoicer(d Dialoguer, models []string, pool VoicePool, opts ...func(*Revoicer)) *Revoicer {
	r := &Revoicer{dialoguer: d, models: models, pool: pool, draw: rand.IntN}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// WithRevoiceDraw replaces the randomness the cast is drawn with, as
// WithVoiceDraw does for Speak.
func WithRevoiceDraw(draw func(n int) int) func(*Revoicer) {
	return func(r *Revoicer) { r.draw = draw }
}

// WithRevoiceCast pins speakers, by name, to voices, so a revoicing can be
// repeated in the cast that was liked; the other speakers are still drawn.
func WithRevoiceCast(pinned map[string]string) func(*Revoicer) {
	return func(r *Revoicer) { r.pinned = pinned }
}

// Revoice speaks turns in a cast drawn afresh for this call, so two revoicings
// of one transcript differ, while a speaker keeps one voice across every
// chunk. Every chunk is asked of one model: a model that fails any chunk is
// dropped for the next whole, since a voice changing model mid-conversation
// is heard. A refusal of the words is the caller's to fix and is not retried.
func (r *Revoicer) Revoice(ctx context.Context, turns []Turn) (Revoiced, error) {
	merged := mergeTurns(turns)
	if len(merged) == 0 {
		return Revoiced{}, fmt.Errorf("speak: the transcript has no words")
	}
	cast, order := r.cast(merged)
	chunks := revoiceChunks(merged, cast)
	var errs []error
	for _, model := range r.models {
		audio, err := askAll(ctx, len(chunks), revoiceWorkers, func(ctx context.Context, i int) ([]byte, error) {
			return r.dialoguer.SpeakDialogue(ctx, model, chunks[i])
		})
		if err == nil {
			var pcm []byte
			for i, a := range audio {
				if i > 0 {
					pcm = append(pcm, silence(paragraphGap)...)
				}
				pcm = append(pcm, a...)
			}
			cs := make([]VoicedTurn, len(order))
			for i, name := range order {
				cs[i] = VoicedTurn{Text: name, Voice: cast[name]}
			}
			return Revoiced{WAV: wrapWAV(pcm), Model: model, Cast: cs}, nil
		}
		if errors.Is(err, ErrRejected) || ctx.Err() != nil {
			return Revoiced{}, err
		}
		errs = append(errs, fmt.Errorf("%s: %w", model, err))
	}
	return Revoiced{}, errors.Join(errs...)
}

// cast gives each speaker, in the order they first speak, a distinct voice:
// registers alternate from a drawn first, so two hosts are told apart, and a
// register's voices are drawn without replacement until it runs out.
func (r *Revoicer) cast(turns []Turn) (map[string]string, []string) {
	pools := [2][]string{unpinned(shuffled(r.pool.Female, r.draw), r.pinned), unpinned(shuffled(r.pool.Male, r.draw), r.pinned)}
	start := r.draw(2)
	cast, order := map[string]string{}, []string(nil)
	for _, t := range turns {
		if _, ok := cast[t.Speaker]; ok {
			continue
		}
		if v, ok := r.pinned[t.Speaker]; ok {
			cast[t.Speaker] = v
			order = append(order, t.Speaker)
			continue
		}
		reg := pools[(start+len(order))%2]
		if len(reg) == 0 {
			reg = pools[(start+len(order)+1)%2]
		}
		cast[t.Speaker] = reg[(len(order)/2)%len(reg)]
		order = append(order, t.Speaker)
	}
	return cast, order
}

// unpinned drops the voices a speaker is pinned to, so no drawn speaker
// shares one.
func unpinned(voices []string, pinned map[string]string) []string {
	out := voices[:0]
	for _, v := range voices {
		if !slices.Contains(slices.Collect(maps.Values(pinned)), v) {
			out = append(out, v)
		}
	}
	return out
}

func shuffled(voices []string, draw func(n int) int) []string {
	out := append([]string(nil), voices...)
	for i := len(out) - 1; i > 0; i-- {
		j := draw(i + 1)
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// revoiceChunks packs turns into requests of at most RevoiceChunkTurns turns
// and RevoiceChunkChars characters, a longer turn alone and cut where Speak
// cuts it (split), each turn in its speaker's voice.
func revoiceChunks(turns []Turn, cast map[string]string) [][]VoicedTurn {
	var chunks [][]VoicedTurn
	var cur []VoicedTurn
	size := 0
	for _, t := range turns {
		for _, p := range split(t.Text, RevoiceChunkChars) {
			text := strings.TrimSpace(p.text)
			n := utf8.RuneCountInString(text)
			if len(cur) > 0 && (len(cur) == RevoiceChunkTurns || size+n > RevoiceChunkChars) {
				chunks, cur, size = append(chunks, cur), nil, 0
			}
			cur = append(cur, VoicedTurn{Text: text, Voice: cast[t.Speaker]})
			size += n
		}
	}
	return append(chunks, cur)
}
