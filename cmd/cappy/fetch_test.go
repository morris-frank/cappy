package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
)

func writeCappyConfig(t *testing.T, root, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// An unstamped build reads from no corpus nobody named, and says which
// variable would name one.
func TestAnUnstampedBuildNamingNoCorpusIsADependency(t *testing.T) {
	stamp(t, &hostedCorpus, "")
	_, err := corpusSource(t.Context(), config.Fetch{}, envOf(nil))
	if exit := new(cli.ExitError); !errors.As(err, &exit) || exit.Code() != cli.ExitDependencyUnavailable || !strings.Contains(err.Error(), envCorpusURL) {
		t.Fatalf("unstamped = %v, want exit 4 naming %s", err, envCorpusURL)
	}
}
