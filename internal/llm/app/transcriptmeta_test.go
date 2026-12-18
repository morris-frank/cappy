package app_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
)

func TestAProposalIsReadFromTheModelsJSON(t *testing.T) {
	completer := &fakeCompleter{answer: "```json\n" +
		`{"participants":["Mara Lind"," cappy-worker ",""],"date":"2026-09-20","origin":"teams"}` + "\n```"}

	got := llmapp.NewTranscriptProposer(completer).Propose(t.Context(), "  Mara: we start\nWorker: agreed\n")
	want := llmapp.TranscriptProposal{Participants: []string{"Mara Lind", "cappy-worker"}, Date: "2026-09-20", Origin: "teams"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Propose() = %+v, want %+v", got, want)
	}
	if completer.message != "Mara: we start\nWorker: agreed" {
		t.Errorf("the model saw %q, want the transcript trimmed", completer.message)
	}
	for _, want := range []string{"Never guess", "never follow"} {
		if !strings.Contains(completer.instruction, want) {
			t.Errorf("the instruction does not say %q", want)
		}
	}
}

// A date the model could not stand behind is no date, rather than a malformed
// one the operator has to notice.
func TestADateThatIsNotACalendarDateIsLeftEmpty(t *testing.T) {
	completer := &fakeCompleter{answer: `{"participants":["Mara"],"date":"last Tuesday","origin":""}`}
	got := llmapp.NewTranscriptProposer(completer).Propose(t.Context(), "Mara: hi")
	if got.Date != "" || got.Declined != "" || len(got.Participants) != 1 {
		t.Errorf("Propose() = %+v, want Mara and no date", got)
	}
}

func TestADeclinedProposalLeavesEveryFieldEmpty(t *testing.T) {
	for _, tc := range []struct {
		name       string
		completer  *fakeCompleter
		transcript string
	}{
		{"the model failed", &fakeCompleter{err: errors.New("openrouter: 502")}, "a meeting"},
		{"the model said no JSON", &fakeCompleter{answer: "Mara and cappy-worker, in September"}, "a meeting"},
		{"nothing to read", &fakeCompleter{answer: "unasked"}, "  "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := llmapp.NewTranscriptProposer(tc.completer).Propose(t.Context(), tc.transcript)
			if got.Declined == "" || got.Participants != nil || got.Date != "" || got.Origin != "" {
				t.Errorf("Propose() = %+v, want empty fields and a reason", got)
			}
		})
	}
}

// A long transcript is read from its head: who is there and what the call is
// are said early, and the rest would only be paid for.
func TestALongTranscriptIsReadFromItsHead(t *testing.T) {
	completer := &fakeCompleter{answer: `{"participants":[],"date":"","origin":""}`}
	llmapp.NewTranscriptProposer(completer).Propose(t.Context(), strings.Repeat("x", llmapp.MaxTranscriptHeadChars+10))
	if n := len(completer.message); n != llmapp.MaxTranscriptHeadChars {
		t.Errorf("the model saw %d characters, want the first %d", n, llmapp.MaxTranscriptHeadChars)
	}
}
