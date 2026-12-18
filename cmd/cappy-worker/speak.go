package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	"github.com/morris-frank/cappy/internal/transform/speak/adapter/openrouter"
	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
)

// newSynthesizer builds the Synthesizer chat's and the API's speech talk to,
// in the model speechModelFile names now, so a switch needs no restart. It is
// a variable rather than a direct call to openrouter.New so tests can
// substitute a fake without a real network call.
var newSynthesizer = func(apiKey string) (speakapp.Synthesizer, error) {
	model, err := speechModel()
	if err != nil {
		return nil, err
	}
	return openrouter.New(apiKey, model)
}

// speechModelFile holds the worker's speech model, written only by
// `speech-model-set`; absent, it is the adapter's default.
func speechModelFile() (string, error) {
	root, err := datadir.Root()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "speech-model"), nil
}

func speechModel() (string, error) {
	path, err := speechModelFile()
	if err != nil {
		return "", err
	}
	body, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return openrouter.DefaultModel, nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(body)), nil
}

// SetSpeechModel is `speech-model-set`: every surface's speech speaks with
// model from the next request on.
func (apiWorker) SetSpeechModel(_ context.Context, _ string, model string) (surfaceapi.Answer, error) {
	if !slices.Contains(openrouter.Models(), model) {
		return surfaceapi.Answer{}, fmt.Errorf("%w: %s is not a speech model cappy knows: %s",
			surfaceapi.ErrNotFound, model, strings.Join(openrouter.Models(), ", "))
	}
	was, err := speechModel()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	path, err := speechModelFile()
	if err != nil {
		return surfaceapi.Answer{}, err
	}
	if err := atomicfile.Replace(path, []byte(model+"\n"), 0o600); err != nil {
		return surfaceapi.Answer{}, err
	}
	return surfaceapi.Answer{Summary: fmt.Sprintf("speech speaks with %s (was %s)", model, was)}, nil
}
