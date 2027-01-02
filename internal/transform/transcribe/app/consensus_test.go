package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/progress"
)

// engine is a fake Backend hearing text one word a second, all by speaker,
// recording what it was handed.
type engine struct {
	model, speaker, text string
	err                  error

	mu    sync.Mutex
	audio string
	hints Hints
}

func (e *engine) Transcribe(ctx context.Context, audio io.Reader, _ string, _ progress.Stages) (Transcript, error) {
	raw, _ := io.ReadAll(audio)
	e.mu.Lock()
	e.audio, e.hints = string(raw), HintsFrom(ctx)
	e.mu.Unlock()
	if e.err != nil {
		return Transcript{}, e.err
	}
	u := Utterance{Speaker: e.speaker}
	for i, w := range strings.Fields(e.text) {
		u.Words = append(u.Words, Word{Text: w, Start: int64(i) * 1000, End: int64(i)*1000 + 900})
	}
	u.Text, u.Start, u.End = e.text, 0, u.Words[len(u.Words)-1].End
	return Transcript{Model: e.model, Utterances: []Utterance{u}}, nil
}

// settler is a fake Completer answering every dispute with the option at
// index pick, and keeping what it was asked.
type settler struct {
	pick    int
	message string
}

func (s *settler) Complete(_ context.Context, _, message string) (string, error) {
	s.message = message
	var asked struct {
		Disputes []struct {
			ID      int      `json:"id"`
			Options []string `json:"options"`
		} `json:"disputes"`
	}
	if err := json.Unmarshal([]byte(message), &asked); err != nil {
		return "", err
	}
	answer := map[string]string{}
	for _, d := range asked.Disputes {
		answer[strconv.Itoa(d.ID)] = d.Options[s.pick]
	}
	out, _ := json.Marshal(answer)
	return "```json\n" + string(out) + "\n```", nil
}

func TestConsensusSettlesWhatEnginesDisagreeOn(t *testing.T) {
	a := &engine{model: "a", speaker: "A", text: "the fusarion count rose"}
	b := &engine{model: "b", speaker: "?", text: "the Fusarium count rose"}
	c := &engine{model: "c", speaker: "?", text: "the fuzzy ram count rose"}
	s := &settler{pick: 1}
	backend := NewConsensus([]Backend{a, b, c}, s, "m", Hints{Vocabulary: []string{"Fusarium"}})

	ctx := WithHints(context.Background(), Hints{Title: "Trial review", Attendees: []string{"Ada Lovelace"}})
	got, err := NewTranscriber(backend).Transcribe(ctx, strings.NewReader("audio bytes"), "x.mp3", nil)
	if err != nil {
		t.Fatal(err)
	}
	if text := RenderPlain(got); text != "A: the Fusarium count rose" {
		t.Fatalf("text = %q", text)
	}
	if got.Model != "consensus:a+b+c settled by m" {
		t.Fatalf("model = %q", got.Model)
	}
	w := got.Utterances[0].Words[1]
	if !w.Settled || !slices.Equal(w.Heard, []string{"b"}) {
		t.Fatalf("settled word = %+v", w)
	}
	for _, e := range []*engine{a, b, c} {
		if e.audio != "audio bytes" {
			t.Fatalf("engine %s heard %q, want every engine the whole recording", e.model, e.audio)
		}
		if !slices.Equal(e.hints.Vocabulary, []string{"Ada Lovelace", "Fusarium"}) {
			t.Fatalf("engine %s hints = %+v, want the attendees then the vocabulary", e.model, e.hints)
		}
	}
	for _, want := range []string{"Trial review", "Ada Lovelace", "Fusarium", "fuzzy ram"} {
		if !strings.Contains(s.message, want) {
			t.Fatalf("the settler was not told %q: %s", want, s.message)
		}
	}
}

func TestConsensusKeepsTheFirstEngineWhereTheSettlerInvents(t *testing.T) {
	a := &engine{model: "a", speaker: "A", text: "the fusarion count rose"}
	b := &engine{model: "b", speaker: "?", text: "the fusarian count rose"}
	c := &engine{model: "c", speaker: "?", text: "the fuzzy ram count rose"}
	inventor := completerFunc(func(context.Context, string, string) (string, error) { return `{"0":"Fusarium"}`, nil })
	got, err := NewConsensus([]Backend{a, b, c}, inventor, "m", Hints{}).Transcribe(context.Background(), strings.NewReader("x"), "x", progress.Nop{})
	if err != nil {
		t.Fatal(err)
	}
	if text := RenderPlain(got); text != "A: the fusarion count rose" {
		t.Fatalf("text = %q, want the first engine kept", text)
	}
}

func TestConsensusGoesOnWithoutAFailedSecondEngine(t *testing.T) {
	a := &engine{model: "a", speaker: "A", text: "we can"}
	b := &engine{model: "b", err: errors.New("provider down")}
	c := &engine{model: "c", speaker: "?", text: "we can"}
	got, err := NewConsensus([]Backend{a, b, c}, &settler{}, "m", Hints{}).Transcribe(context.Background(), strings.NewReader("x"), "x", progress.Nop{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "consensus:a+c settled by m" || RenderPlain(got) != "A: we can" {
		t.Fatalf("got %q: %q", got.Model, RenderPlain(got))
	}
}

func TestConsensusFailsWithTheFirstEngine(t *testing.T) {
	a := &engine{model: "a", err: ErrRefused}
	c := &engine{model: "c", speaker: "?", text: "we can"}
	if _, err := NewConsensus([]Backend{a, c}, &settler{}, "m", Hints{}).Transcribe(context.Background(), strings.NewReader("x"), "x", progress.Nop{}); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want the first engine's refusal", err)
	}
}

type completerFunc func(ctx context.Context, instruction, message string) (string, error)

func (f completerFunc) Complete(ctx context.Context, instruction, message string) (string, error) {
	return f(ctx, instruction, message)
}
