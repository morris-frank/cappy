package config_test

import (
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/config"
)

// The codex homes are split the way agentrun splits them: in order, then the
// one-element spelling, each once.
func TestTheCodexHomeListIsSplitAsTheRotationSplitsIt(t *testing.T) {
	getenv := func(k string) string {
		return map[string]string{"CAPPY_CODEX_HOMES": "/h/a:/h/b", "CAPPY_CODEX_HOME": "/h/a"}[k]
	}
	if got, want := config.CodexHomes(getenv), []string{"/h/a", "/h/b"}; !slices.Equal(got, want) {
		t.Fatalf("CodexHomes = %v, want %v", got, want)
	}
}
