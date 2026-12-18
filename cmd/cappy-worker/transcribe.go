package main

import (
	"fmt"

	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/transform/transcribe/adapter/openrouter"
	transcribeapp "github.com/morris-frank/cappy/internal/transform/transcribe/app"
)

// newTranscribeBackend builds the production OpenRouter backend from the
// OpenRouter credential every other model call resolves (via
// internal/platform/secrets). This package-level var is the composition seam
// tests use to replace it with a fake, keeping every test free of real network
// calls.
var newTranscribeBackend = func() (transcribeapp.Backend, error) {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return nil, fmt.Errorf("transcribe: %w", err)
	}
	return openrouter.New(apiKey), nil
}
