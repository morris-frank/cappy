package main

import (
	"fmt"

	llmopenrouter "github.com/morris-frank/cappy/internal/llm/adapter/openrouter"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/transform/transcribe/adapter/openrouter"
	transcribeapp "github.com/morris-frank/cappy/internal/transform/transcribe/app"
)

// newTranscribeBackend builds the production OpenRouter backend from the
// OpenRouter credential every other model call resolves (via
// internal/platform/secrets), as config's [transcribe] table chooses. This
// package-level var is the composition seam tests use to replace it with a
// fake, keeping every test free of real network calls.
var newTranscribeBackend = func() (transcribeapp.Backend, error) {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return nil, fmt.Errorf("transcribe: %w", err)
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return nil, fmt.Errorf("transcribe: %w", err)
	}
	return transcribeBackend(cfg.Transcribe, cfg.Lexicon, apiKey), nil
}

// transcribeBackend is the single default model, or a consensus of two or
// more engines hinted with the lexicon's names, settled by cfg.SettleModel
// (the LLM adapter's default where unset).
func transcribeBackend(cfg config.Transcribe, lexicon []config.Term, apiKey string) transcribeapp.Backend {
	if len(cfg.Engines) < 2 {
		if len(cfg.Engines) == 1 {
			return openrouter.New(apiKey, openrouter.WithModel(cfg.Engines[0]))
		}
		return openrouter.New(apiKey)
	}
	engines := make([]transcribeapp.Backend, len(cfg.Engines))
	for i, model := range cfg.Engines {
		engines[i] = openrouter.New(apiKey, openrouter.WithModel(model), openrouter.WithDiarization(i == 0))
	}
	var settlerOpts []llmopenrouter.Option
	if cfg.SettleModel != "" {
		settlerOpts = append(settlerOpts, llmopenrouter.WithModel(cfg.SettleModel))
	}
	settler := llmopenrouter.New(apiKey, settlerOpts...)
	var vocabulary []string
	for _, term := range lexicon {
		vocabulary = append(vocabulary, term.Name)
	}
	return transcribeapp.NewConsensus(engines, settler, settler.Model(), transcribeapp.Hints{Vocabulary: vocabulary})
}
