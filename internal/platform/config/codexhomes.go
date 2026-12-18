package config

import (
	"path/filepath"
	"slices"
)

// CodexHomes is agentrun/app's CodexHomes, the rotation's codex homes:
// CAPPY_CODEX_HOMES in order, then CAPPY_CODEX_HOME, each once. It is a copy
// because neither platform nor cmd/cappy-corpus may link agentrun, and this is
// the one place outside it the split lives; cmd/cappy-worker's tests hold the two
// to one answer.
func CodexHomes(getenv func(string) string) []string {
	var out []string
	for _, home := range append(filepath.SplitList(getenv("CAPPY_CODEX_HOMES")), getenv("CAPPY_CODEX_HOME")) {
		if home != "" && !slices.Contains(out, home) {
			out = append(out, home)
		}
	}
	return out
}
