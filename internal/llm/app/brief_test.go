package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
)

type fakeCompleter struct {
	instruction string
	message     string
	answer      string
	err         error
}

func (f *fakeCompleter) Complete(_ context.Context, instruction, message string) (string, error) {
	f.instruction, f.message = instruction, message
	return f.answer, f.err
}

func TestBriefSendsTheOperatorFormatAndTheMessage(t *testing.T) {
	completer := &fakeCompleter{answer: "the llm client - done"}

	got, err := llmapp.NewBriefer(completer).Brief(t.Context(), "  a long agent summary\n")
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}
	if got != "the llm client - done" {
		t.Errorf("Brief() = %q, want the model's answer", got)
	}
	if completer.message != "a long agent summary" {
		t.Errorf("message = %q, want it trimmed", completer.message)
	}
	// The states are the operator's format, and the format is this package's
	// one piece of knowledge: a surface that asked for a brief and got a free
	// essay would mean the instruction had stopped naming them.
	for _, state := range []string{"done", "half done", "backend done", "blocked"} {
		if !strings.Contains(completer.instruction, state) {
			t.Errorf("the instruction does not name the state %q", state)
		}
	}
}

func TestBriefStripsFencesAndBlankLines(t *testing.T) {
	// A model asked for plain text fences it anyway, and an empty line between
	// two status lines is a longer message saying the same thing.
	completer := &fakeCompleter{answer: "```\nthe llm client - done\n\nthe notify step - blocked\n```\n"}

	got, err := llmapp.NewBriefer(completer).Brief(t.Context(), "anything")
	if err != nil {
		t.Fatalf("Brief: %v", err)
	}
	if got != "the llm client - done\nthe notify step - blocked" {
		t.Errorf("Brief() = %q, want the two lines and nothing else", got)
	}
}

func TestBriefRefusesAnEmptyMessage(t *testing.T) {
	if _, err := llmapp.NewBriefer(&fakeCompleter{}).Brief(t.Context(), "  \n "); err == nil {
		t.Error("Brief() error = nil; there is nothing to pay a model to rewrite")
	}
}

func TestBriefRefusesAMessageOverTheLimit(t *testing.T) {
	completer := &fakeCompleter{answer: "unused"}

	_, err := llmapp.NewBriefer(completer).Brief(t.Context(), strings.Repeat("x", llmapp.MaxMessageChars+1))
	if err == nil {
		t.Fatal("Brief() error = nil; an agent's whole log is not a notification")
	}
	if completer.message != "" {
		t.Error("the completer was called anyway; the bound is a cost guard and must refuse before spending")
	}
}

func TestBriefRefusesAnEmptyAnswer(t *testing.T) {
	// Sending nothing would read as "the wave did nothing", which is a
	// different message from "the rewrite failed".
	if _, err := llmapp.NewBriefer(&fakeCompleter{answer: " \n```\n```\n"}).Brief(t.Context(), "anything"); err == nil {
		t.Error("Brief() error = nil; an empty brief is not a brief")
	}
}

func TestBriefReturnsTheCompleterError(t *testing.T) {
	want := errors.New("provider refused")

	_, err := llmapp.NewBriefer(&fakeCompleter{err: want}).Brief(t.Context(), "anything")
	if !errors.Is(err, want) {
		t.Errorf("Brief() error = %v, want %v unwrapped so the exit code can classify it", err, want)
	}
}
