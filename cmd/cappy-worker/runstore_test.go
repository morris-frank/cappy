package main

import (
	"os"
	"testing"

	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
)

// TestMain points CAPPY_DATA_DIR at a throwaway directory for the whole
// package.
//
// This is a backstop, not the mechanism: tests that read their records call
// clitest.IsolatedStore. It exists because the alternative failure is silent and
// lands outside the repository — without it, a test that records a run and
// never inspects it writes into the developer's real
// ~/.local/share/mario/runs. That happened exactly once, during the run-store
// migration, and left fifty records behind. A backstop that costs one
// function is worth more than remembering.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "mario-runstore-backstop")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("CAPPY_DATA_DIR", dir); err != nil {
		panic(err)
	}
	// A suite run by an agent cappy launched inherits the launch's mark,
	// which would save every task here as the loop's; a test sets its own.
	if err := os.Unsetenv(agentrundomain.LaunchEnv); err != nil {
		panic(err)
	}
	// Tests opt into a bucket themselves.
	if err := os.Unsetenv(envBucket); err != nil {
		panic(err)
	}
	// And HOME: run reads $HOME/.config/cappy/worker.env into the process,
	// which on the operator's Mac holds the logins unset below and every key.
	if err := os.Setenv("HOME", dir); err != nil {
		panic(err)
	}
	// The operator's logins too: with them set, every test that builds the
	// real agentService measured each account against Anthropic's usage
	// endpoint, through the keychain, refreshing an expired login — 31s of
	// this package's run on 2026-10-04, and the operator's rate limit spent.
	// A test that wants a rotation sets its own.
	for _, key := range operatorLogins {
		if err := os.Unsetenv(key); err != nil {
			panic(err)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// operatorLogins are the environment variables naming the operator's real
// subscriptions, which no test here may reach. envSecretsProject is one: on
// the worker VM it opens every person's stored Claude token, which the wave
// tests measured against the usage endpoint until the package timed out.
var operatorLogins = []string{"CAPPY_CLAUDE_CONFIG_DIRS", "CAPPY_CODEX_HOMES", "CAPPY_CODEX_HOME", "CLAUDE_CONFIG_DIR", envSecretsProject}

func TestNoTestReachesTheOperatorsLogins(t *testing.T) {
	for _, key := range operatorLogins {
		if v, ok := os.LookupEnv(key); ok {
			t.Errorf("%s = %q reaches the tests; TestMain must unset it", key, v)
		}
	}
}
