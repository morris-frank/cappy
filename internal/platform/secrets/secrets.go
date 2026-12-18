// Package secrets resolves a named API credential the same way for every
// adapter that needs one: check the environment first, then a .env file — so
// external-API-calling tools don't each invent their own lookup convention.
//
// The legacy Python tools this ports (text-to-speech.py,
// process-audio-transcribe) also fall back to the `llm` CLI's keystore
// (~/.config/llm/keys.json). That tier is deliberately not ported here: its
// lookup keys are short provider names ("gemini", "elevenlabs") rather than
// environment variable names, so it needs its own name mapping per caller.
// Add it once a real caller needs it, rather than guessing the mapping now.
package secrets

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrNotFound reports that no configured source held any of the requested
// names. Callers match this to distinguish "mario could not run because a
// dependency is unavailable" (exit 4) from "mario ran and failed"
// (exit 1) — a missing credential is a configuration problem, not a capability
// failure, and the two want different things from the reader. Another
// package's error may match it too, for a credential held but refused.
var ErrNotFound = errors.New("secrets: no value found")

// Resolve returns the first non-empty value found for any of names, checked
// in order: environment variables, then a .env file in the current
// directory, then a .env file in the user's home directory.
//
// names lists every environment variable name a caller accepts, most
// specific first (e.g. a service-scoped key before a generic one) — the
// first one found anywhere wins.
func Resolve(names ...string) (string, error) {
	if value, ok := fromEnv(names); ok {
		return value, nil
	}
	if value, ok := fromDotEnvFiles(names, dotEnvCandidates()); ok {
		return value, nil
	}
	return "", fmt.Errorf("%w for %s (set it in the environment or a .env file)", ErrNotFound, strings.Join(names, "/"))
}

func fromEnv(names []string) (string, bool) {
	for _, name := range names {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value, true
		}
	}
	return "", false
}

func dotEnvCandidates() []string {
	var candidates []string
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, ".env"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".env"))
	}
	return candidates
}

func fromDotEnvFiles(names, files []string) (string, bool) {
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		values := parseDotEnv(string(data))
		for _, name := range names {
			if value := strings.TrimSpace(values[name]); value != "" {
				return value, true
			}
		}
	}
	return "", false
}

func parseDotEnv(content string) map[string]string {
	values := make(map[string]string)
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		name, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		values[strings.TrimSpace(name)] = strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return values
}
