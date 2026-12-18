package main

import (
	"context"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// routeDictation asks internal/llm which of the two dictation targets the
// words imply: its own prompt, its own pass, folded into nothing else. It runs
// after the correction pass and over the corrected words, because a mis-heard
// verb is exactly the kind of word this inference reads.
//
// A pass that cannot run is not a routing that failed. No key, a provider that
// refused, a decision under llmapp.MinDecisionConfidence — all of them come back as the task
// target with the reason, which is the asymmetry the operation rests on: work
// written down that should have been started costs one more press, and work
// started that should have been written down costs a working tree.
func routeDictation(ctx context.Context, words string) llmapp.Routing {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return llmapp.DeclinedRouting(err.Error())
	}
	return llmapp.NewRouter(newDecider(apiKey)).Route(ctx, words)
}
