package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/transform/transcribe/domain"
)

// Hints is what is known about a recording before anyone hears it: the
// meeting's title and attendees, the team's vocabulary, and transcripts of
// the same recording on its clock (a meeting platform's own) that may vote.
// A backend that takes a prompt passes Vocabulary to its model; one that does
// not ignores them.
type Hints struct {
	Title       string
	Attendees   []string
	Vocabulary  []string
	Transcripts []Transcript
}

type hintsKey struct{}

// WithHints is ctx carrying h to a backend, whose port has no place for it:
// hints travel with one request, like its deadline.
func WithHints(ctx context.Context, h Hints) context.Context {
	return context.WithValue(ctx, hintsKey{}, h)
}

// HintsFrom is what WithHints put on ctx, none where nothing did.
func HintsFrom(ctx context.Context) Hints {
	h, _ := ctx.Value(hintsKey{}).(Hints)
	return h
}

// Completer turns one instruction and one message into text: an LLM, which
// settles what the engines disagree on. Implemented by internal/llm's
// openrouter adapter, wired at the composition root.
type Completer interface {
	Complete(ctx context.Context, instruction, message string) (string, error)
}

const settleInstruction = `You settle disagreements between speech recognition engines that transcribed the same meeting recording.
For each dispute you get the agreed words before and after it, and its options: what each engine heard there.
Answer with the words actually spoken, choosing one option or merging words from several options.
Use only words that appear in that dispute's options: never add, correct or respell a word no option contains.
Prefer an option whose spelling matches the meeting's title, attendees or vocabulary. An empty string means nothing was said there.
Reply with one JSON object mapping each dispute id, as a string, to its text, and nothing else.`

// settleBatch is how many disputes one request settles, and settleParallel
// how many requests run at once.
const (
	settleBatch    = 40
	settleParallel = 4
)

// Consensus is a Backend hearing a recording with several engines and
// settling what they disagree on. The first engine is trusted for who spoke
// and when; the others, and any hinted transcripts, vote on what was said; a
// settling model chooses only where no majority does, and only among what was
// heard (domain.Consensus.Settle enforces it). Every word keeps which engines
// heard it and whether the model chose it.
//
// Each engine reads the whole recording, so it is held in memory once.
type Consensus struct {
	engines []Backend
	settler Completer
	model   string
	hints   Hints
}

// NewConsensus builds a Consensus over engines, the first the diarizing one,
// settled by settler, which asks model; vocabulary is the team's standing
// hints, joined to each request's.
func NewConsensus(engines []Backend, settler Completer, model string, vocabulary Hints) *Consensus {
	return &Consensus{engines: engines, settler: settler, model: model, hints: vocabulary}
}

// Transcribe implements Backend. A failing engine other than the first is left
// out; the first failing fails the whole, as a single backend's would.
func (c *Consensus) Transcribe(ctx context.Context, audio io.Reader, filename string, reporter progress.Stages) (Transcript, error) {
	raw, err := io.ReadAll(audio)
	if err != nil {
		return Transcript{}, fmt.Errorf("consensus: read audio: %w", err)
	}
	hints := c.merged(HintsFrom(ctx))
	ctx = WithHints(ctx, hints)

	heard := make([]Transcript, len(c.engines))
	errs := make([]error, len(c.engines))
	var wg sync.WaitGroup
	for i, e := range c.engines {
		r := progress.Stages(progress.Nop{})
		if i == 0 {
			r = reporter
		}
		wg.Go(func() { heard[i], errs[i] = e.Transcribe(ctx, bytes.NewReader(raw), filename, r) })
	}
	wg.Wait()
	if errs[0] != nil {
		return Transcript{}, errs[0]
	}

	var hearings []domain.Hearing
	var models []string
	for i, t := range heard {
		if errs[i] == nil {
			hearings = append(hearings, hearing(t))
			models = append(models, t.Model)
		}
	}
	for _, t := range hints.Transcripts {
		hearings = append(hearings, hearing(t))
		models = append(models, t.Model)
	}
	combined := domain.Combine(hearings)
	choices := c.settle(ctx, hints, combined.Disputes)
	return Transcript{
		Utterances: utterances(combined.Settle(choices)),
		Model:      "consensus:" + strings.Join(models, "+") + " settled by " + c.model,
		Transcoded: heard[0].Transcoded,
	}, nil
}

// merged is a request's hints with the standing ones: its attendees first in
// the vocabulary, because a name said in this meeting is likelier than any.
func (c *Consensus) merged(h Hints) Hints {
	var vocabulary []string
	for _, v := range slices.Concat(h.Attendees, h.Vocabulary, c.hints.Vocabulary) {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(vocabulary, v) {
			vocabulary = append(vocabulary, v)
		}
	}
	h.Vocabulary = vocabulary
	if h.Title == "" {
		h.Title = c.hints.Title
	}
	h.Attendees = slices.Concat(h.Attendees, c.hints.Attendees)
	h.Transcripts = slices.Concat(h.Transcripts, c.hints.Transcripts)
	return h
}

// hearing is t's words for domain, each with its utterance's speaker; an
// utterance reported without words has its text spread evenly over its time.
func hearing(t Transcript) domain.Hearing {
	h := domain.Hearing{Engine: t.Model}
	for _, u := range t.Utterances {
		words := u.Words
		if len(words) == 0 {
			fields := strings.Fields(u.Text)
			step := (u.End - u.Start) / int64(max(1, len(fields)))
			for i, f := range fields {
				words = append(words, Word{Text: f, Start: u.Start + int64(i)*step, End: u.Start + int64(i+1)*step})
			}
		}
		for _, w := range words {
			h.Words = append(h.Words, domain.HeardWord{Text: w.Text, StartMs: w.Start, EndMs: w.End, Speaker: u.Speaker})
		}
	}
	return h
}

// utterances groups consecutive words of one speaker, as a backend does.
func utterances(words []domain.ConsensusWord) []Utterance {
	var out []Utterance
	for _, w := range words {
		word := Word{Text: w.Text, Start: w.StartMs, End: w.EndMs, Heard: w.Heard, Settled: w.Settled}
		if n := len(out); n > 0 && out[n-1].Speaker == w.Speaker {
			last := &out[n-1]
			last.Text += " " + w.Text
			last.End = w.EndMs
			last.Words = append(last.Words, word)
			continue
		}
		out = append(out, Utterance{Speaker: w.Speaker, Text: w.Text, Start: w.StartMs, End: w.EndMs, Words: []Word{word}})
	}
	return out
}

type settleRequest struct {
	Meeting  settleMeeting   `json:"meeting"`
	Disputes []settleDispute `json:"disputes"`
}

type settleDispute struct {
	ID      int      `json:"id"`
	Before  string   `json:"before"`
	Options []string `json:"options"`
	After   string   `json:"after"`
}

type settleMeeting struct {
	Title      string   `json:"title,omitempty"`
	Attendees  []string `json:"attendees,omitempty"`
	Vocabulary []string `json:"vocabulary,omitempty"`
}

// settle asks the model about disputes in batches, answering each settled
// dispute's text by ID. A batch whose request or answer fails is left
// unsettled, which keeps the first engine's words there.
func (c *Consensus) settle(ctx context.Context, h Hints, disputes []domain.Dispute) map[int]string {
	choices := map[int]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, settleParallel)
	meeting := settleMeeting{Title: h.Title, Attendees: h.Attendees, Vocabulary: h.Vocabulary}
	for batch := range slices.Chunk(disputes, settleBatch) {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			asked := settleRequest{Meeting: meeting}
			for _, d := range batch {
				asked.Disputes = append(asked.Disputes, settleDispute{ID: d.ID, Before: d.Before, Options: d.Options, After: d.After})
			}
			message, err := json.Marshal(asked)
			if err != nil {
				return
			}
			answer, err := c.settler.Complete(ctx, settleInstruction, string(message))
			if err != nil {
				return
			}
			parsed := parseSettled(answer)
			mu.Lock()
			defer mu.Unlock()
			for _, d := range batch {
				if text, ok := parsed[d.ID]; ok {
					choices[d.ID] = text
				}
			}
		})
	}
	wg.Wait()
	return choices
}

// parseSettled reads the model's JSON object, fenced or not; an answer that
// is not one settles nothing.
func parseSettled(answer string) map[int]string {
	start, end := strings.Index(answer, "{"), strings.LastIndex(answer, "}")
	if start < 0 || end < start {
		return nil
	}
	var raw map[string]string
	if json.Unmarshal([]byte(answer[start:end+1]), &raw) != nil {
		return nil
	}
	out := make(map[int]string, len(raw))
	for k, v := range raw {
		if id, err := strconv.Atoi(strings.TrimSpace(k)); err == nil {
			out[id] = v
		}
	}
	return out
}
