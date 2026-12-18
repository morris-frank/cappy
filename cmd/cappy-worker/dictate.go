package main

import (
	"context"
	"fmt"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/transform/dictate/adapter/assemblyai"
	dictateapp "github.com/morris-frank/cappy/internal/transform/dictate/app"
)

// correctDictation runs a dictation's raw words through internal/llm's
// correction pass: its own prompt, its own step, folded into nothing else.
//
// **It runs for dictate and for nothing else in this binary.** A dictation is
// the one thing cappy produces that is meant to be somebody's own words,
// typed — so a term the speech model has never heard is a wrong word in a
// sentence the speaker will send, and nobody but them can tell. A transcript
// is a record of what was said and correcting it would edit the evidence; a
// brief is already a model's own output; a capture's bytes are immutable by
// AGENTS.md's rule. Extending this to any of them is a decision about
// provenance and not a second call site.
//
// A pass that cannot run is not a dictation that failed: no key, a provider
// that refused, an answer that was not a correction — all of them come back as
// a Correction carrying the raw words and the reason, and the speaker gets
// what they said.
//
// The raw words are kept verbatim beside the correction, as
// `<path>.dictation.raw.txt` and the run record's `dictation-raw` artifact,
// because one is a measurement and the other derived from it; chat and `save`
// keep none. There is no catalogue row, because correcting a dictation is not
// an operation anybody asks for separately.
func correctDictation(ctx context.Context, raw string) llmapp.Correction {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return llmapp.Declined(raw, err.Error())
	}
	return llmapp.NewCorrector(newCompleter(apiKey)).Correct(ctx, raw)
}

// newDictateBackend builds the production AssemblyAI backend from the
// ASSEMBLYAI_API_KEY credential, resolved through internal/platform/secrets
// exactly as transcribe.go resolves it — one key, one credential name, and
// the two operations spend the same account. A package-level var for the
// same reason transcribe's is: it is the seam tests replace, keeping every
// test free of a real network call.
var newDictateBackend = func() (dictateapp.Backend, error) {
	apiKey, err := secrets.Resolve("ASSEMBLYAI_API_KEY")
	if err != nil {
		return nil, fmt.Errorf("dictate: %w", err)
	}
	return assemblyai.New(apiKey), nil
}
