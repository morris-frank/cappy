package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// What is left of the eight operations the terminal took over from chat: one
// of them. `quota` and the agent-run verbs arrived here together on the claim
// that a chat operation an operator cannot also type is a capability behind a
// surface — and the claim was right about `quota`, which is a board somebody
// reads before spending money, and wrong about the rest, which were a queue
// nobody drove from a terminal in the month the run log covers.

// dataRoot points cappy at a fresh data directory and, when contents is
// non-empty, writes them as config.toml — the same file the daemon reads.
func dataRoot(t *testing.T, contents string) string {
	t.Helper()

	root := t.TempDir()
	t.Setenv("CAPPY_DATA_DIR", root)
	// The hosted worker's lanes inherit it; tests that want it set it themselves.
	t.Setenv(envAgentContainers, "")
	if contents != "" {
		if err := os.WriteFile(filepath.Join(root, config.FileName), []byte(contents), 0o644); err != nil {
			t.Fatalf("write config.toml: %v", err)
		}
	}
	// secrets.Resolve reads a .env from the working directory and from $HOME;
	// nothing here needs a credential, and a developer's own must not be able to
	// change what these commands do.
	t.Setenv("HOME", t.TempDir())
	// The burn is counted under the configured rotation before HOME, so a
	// developer's own rotation would otherwise size every wave a test asks for.
	t.Setenv(agentrun.EnvClaudeCredentials, "")
	// The loop's files are read at the workspace root, and a developer's own
	// PLAN must not decide what a wave in a test launches.
	t.Setenv("CAPPY_WORKSPACE_ROOT", t.TempDir())
	// The rotation is where the burn is counted from, and a developer's own
	// transcripts must not decide how wide a wave in a test may be.
	t.Setenv(agentrun.EnvClaudeCredentials, "")
	t.Setenv(agentrun.EnvCodexCredential, "")
	t.Setenv(agentrun.EnvCodexCredentials, "")
	t.Chdir(t.TempDir())
	return root
}

func TestTheAgentRunVerbsAreNotTypeableInTheTerminal(t *testing.T) {
	// An assertion rather than an absence: `backlog-list` has no terminal
	// binding, so adding one back fails here rather than passing review as a
	// convenience. The worker's API is how a desk reaches it, so that binding
	// is asserted too.
	//
	// `run`, `queue`, `cancel` and `clean` left the catalogue on 2026-09-24:
	// a request is dispatched as it arrives, and the queue the last two
	// acted on is drained by Recover, so no surface offers them. A row for
	// any of them coming back fails here too, since a composer verb beside a
	// bare dispatch is two ways to start one agent. `projects` and
	// `openapi` left with the read-only HTTP surface, their only binding;
	// `doctor` and `help` with the Telegram surface, their only binding,
	// doctor never having had an implementation.
	//
	// `save` is the one that became typeable: `cappy-worker backlog add` is its
	// row, a recording or typed words written into the library, and nothing
	// launched, queued or scoped.
	catalogue := console.Default()
	for _, name := range []string{"run", "queue", "cancel", "clean", "dictate-task", "projects", "openapi", "doctor", "help"} {
		if _, ok := catalogue.Lookup(name); ok {
			t.Errorf("%s is a catalogue row again; it was retired and the retirement is the decision", name)
		}
	}
	for _, name := range []string{"backlog-list"} {
		op, ok := catalogue.Lookup(name)
		if !ok {
			t.Errorf("%s is in no catalogue row, so this list has outlived the operations it names", name)
			continue
		}
		if verb := op.Verb(console.SurfaceWorker); verb != "" {
			t.Errorf("%s is typeable as `cappy-worker %s`; it was trimmed and the trim is the decision", name, verb)
		}
		if op.Verb(console.SurfaceAPI) == "" {
			t.Errorf("%s is not on the worker's API, so no desk can reach the capability", name)
		}
	}

	// `quota` and `save` stay typeable: what a launch will cost is read in
	// the terminal, and a task is written down from it.
	for _, name := range []string{"account-show", "backlog-add"} {
		op, ok := catalogue.Lookup(name)
		if !ok {
			t.Fatalf("%s is in no catalogue row", name)
		}
		if op.Verb(console.SurfaceWorker) == "" {
			t.Errorf("%s is bound to %v, want a cappy-worker binding", name, op.Bindings)
		}
	}
}

// config and cappy-corpus split the codex home list without linking agentrun, so
// this is where the two splits are held to one answer.
func TestConfigSplitsTheCodexHomesAsTheRotationDoes(t *testing.T) {
	sep := string(os.PathListSeparator)
	getenv := func(k string) string {
		return map[string]string{
			agentrun.EnvCodexCredentials: "/h/b" + sep + sep + "/h/a" + sep + "/h/b",
			agentrun.EnvCodexCredential:  "/h/c",
		}[k]
	}
	if got, want := config.CodexHomes(getenv), agentrun.CodexHomes(getenv); !slices.Equal(got, want) {
		t.Fatalf("config.CodexHomes = %v, want agentrun's %v", got, want)
	}
}
