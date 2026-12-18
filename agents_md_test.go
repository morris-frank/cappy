package cappy_test

import (
	"bytes"
	"os"
	"testing"
)

// agentsMDBudget is how many lines AGENTS.md may hold. It is the whole
// contract every agent loads before it reads a line of code, so each line is
// paid for on every run; a budget makes a new convention displace an old
// sentence instead of accreting beside it. It is a constant and not an
// environment variable because raising it should be a reviewed diff, not a
// flag somebody sets to get a build through.
//
// A Go test at the module root rather than a script under scripts/: the check
// then runs inside `go test ./...` with no task of its own, and a test is this
// repository's definition of done — a script would be a second mechanism for
// one assertion about a file this package already sits beside.
//
// It holds during a boost too (operator decision, 2026-11-13): until then a
// live boost skipped it by reading the operator's pacing files under $HOME,
// which made a repository check depend on one machine's state.
const agentsMDBudget = 150

func TestAgentsMDFitsItsLineBudget(t *testing.T) {
	b, err := os.ReadFile("AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(b, []byte("\n")); n > agentsMDBudget {
		t.Fatalf("AGENTS.md is %d lines, %d over its budget of %d: compress an existing bullet rather than raise the budget",
			n, n-agentsMDBudget, agentsMDBudget)
	}
}
