package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"unicode"

	"github.com/morris-frank/cappy/internal/platform/console"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/runtime"
)

// This file is this binary's copy of the interaction-contract walk. AGENTS.md
// states the price of an extra composition root and this is it paid: the
// contract is per-binary because nothing shared can reach into a `main`
// package, so cmd/cappy-worker's copy proves nothing about cappy-corpus and the two
// exit-code tables have to be kept equal by hand.

func TestExecute_UnknownCommandIsAnInvalidInvocation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := execute([]string{"nosuchcommand"}, &stdout, &stderr)

	if code != exitInvalidInvocation {
		t.Errorf("execute() = %d, want %d", code, exitInvalidInvocation)
	}
	clitest.AssertBanner(t, stdout.String(), stderr.String(), "cappy-corpus")
	if !strings.Contains(stderr.String(), "nosuchcommand") {
		t.Errorf("stderr = %q, want it to name the command that was not understood", stderr.String())
	}
	if !strings.Contains(stderr.String(), "Usage:") {
		t.Errorf("stderr = %q, want usage on an invalid invocation", stderr.String())
	}
}

// withNoTenantCredentials clears every credential a sweep could spend, and
// moves $HOME and the working directory, because secrets.Resolve reads a .env
// from both: a developer with a real token on this machine would otherwise have
// a sweep test reach the actual tenant — which is what the bare-sweep test did
// on its first run.
func withNoTenantCredentials(t *testing.T) {
	t.Helper()
	data := t.TempDir()
	t.Setenv("CAPPY_DATA_DIR", data)
	for _, key := range []string{
		"CAPPY_MSGRAPH_TENANT_ID", "CAPPY_MSGRAPH_CLIENT_ID", envGraphRefreshToken,
		"AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET",
		"CAPPY_HUBSPOT_TOKEN", "CAPPY_SLACK_TOKEN", "SLACK_BOT_TOKEN",
		"CAPPY_ZOTERO_API_KEY", "CAPPY_ZOTERO_GROUP_ID", "CAPPY_JAMIE_API_KEY",
		envCloudRunJob, runtime.EnvProfile, envBucket,
	} {
		t.Setenv(key, "")
	}
	// A token that never reaches Google, so nothing falls back to the
	// workstation's own application default credentials.
	t.Setenv(envGCSToken, "test-token")
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
}

// On the hosted job a bare `cappy-corpus` — the argv it ran before the verb map —
// is a bare `capture pull`, and that sweeps every source. Proved by taking every
// credential away: a sweep with no token is exit 4, a help screen is exit 0.
func TestABareInvocationOnTheHostedJobSweepsEverySource(t *testing.T) {
	withNoTenantCredentials(t)
	t.Setenv(envCloudRunJob, "mario-sweep")

	for _, args := range [][]string{nil, {"capture", "pull"}} {
		var stdout, stderr bytes.Buffer
		code := execute(args, &stdout, &stderr)

		if code != exitDependencyUnavailable {
			t.Errorf("execute(%v) = %d, want %d: the hosted job sweeps, and a sweep with no credential is 4; stderr = %s",
				args, code, exitDependencyUnavailable, stderr.String())
		}
		// Every source is attempted and every one is named. A sweep that
		// stopped at the first missing credential would leave an operator
		// fixing one tenant at a time, three runs deep.
		for _, name := range []string{"slack", "zotero", "literature"} {
			if !strings.Contains(stderr.String(), name) {
				t.Errorf("execute(%v) stderr = %q, want every source named, including %s", args, stderr.String(), name)
			}
		}
	}
}

// The operator's decision of 2026-09-23: the workstation never sweeps, with or
// without a bucket named. A named bucket is not the hosted signal, since it is
// how a workstation reads one: runtime.Detect would call that a Job.
func TestPullOnAWorkstationNeverSweeps(t *testing.T) {
	withNoTenantCredentials(t)

	for _, bucket := range []string{"", "example-corpus"} {
		t.Setenv(envBucket, bucket)
		var stdout, stderr bytes.Buffer
		execute([]string{"capture", "pull"}, &stdout, &stderr)

		for _, name := range []string{"— teams", "— hubspot", "— slack"} {
			if strings.Contains(stderr.String(), name) {
				t.Errorf("bucket %q: stderr = %q: a workstation pull reached the %s sweep", bucket, stderr.String(), name)
			}
		}
	}
	t.Setenv(envBucket, "")
	if hostedSweep() {
		t.Error("hostedSweep() with no job and no named profile, want false")
	}
	t.Setenv(envBucket, "example-corpus")
	if hostedSweep() {
		t.Error("hostedSweep() with a named bucket, want false: a workstation names one to publish from it")
	}
}

// A bare `capture pull` off the hosted job is a question this binary will not answer
// by guessing: it publishes nothing, writes nothing, and names the two verbs
// that do what a workstation may.
func TestABarePullOnAWorkstationIsExitTwoNamingFetchAndPublish(t *testing.T) {
	withNoTenantCredentials(t)
	t.Setenv(envBucket, "example-corpus")
	vault := t.TempDir()
	t.Setenv("CAPPY_VAULT_DIR", vault)

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull"}, &stdout, &stderr)

	if code != exitInvalidInvocation {
		t.Fatalf("execute(pull) = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
	for _, verb := range []string{"cappy capture render"} {
		if !strings.Contains(stderr.String(), verb) {
			t.Errorf("stderr = %q, want it to name %s", stderr.String(), verb)
		}
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing: a refusal is not a result", stdout.String())
	}
	if entries, _ := os.ReadDir(vault); len(entries) != 0 {
		t.Errorf("the vault holds %d entries, want none: a bare pull published", len(entries))
	}
}

// The workstation never captures a hosted source, one at a time either: each
// named source off the hosted job is exit 2, reads nothing and names
// `capture sweep`. Every credential is gone, so a source that ran would be 4.
func TestANamedSourceOnAWorkstationIsExitTwoNamingTheSweep(t *testing.T) {
	withNoTenantCredentials(t)
	t.Setenv(envBucket, "example-corpus")

	for _, verb := range []string{"teams", "slack", "zotero", "jamie", "feeds", "literature"} {
		var stdout, stderr bytes.Buffer
		code := execute([]string{"capture", "pull", verb}, &stdout, &stderr)

		if code != exitInvalidInvocation {
			t.Errorf("pull %s = %d, want %d; stderr = %s", verb, code, exitInvalidInvocation, stderr.String())
		}
		if !strings.Contains(stderr.String(), "capture sweep") {
			t.Errorf("pull %s stderr = %q, want it to name capture sweep", verb, stderr.String())
		}
	}
}

// TestNoLegacyPathRemains holds the area-first rename's grace as spent: the
// old paths and the hidden --remove spelling are gone, not merely hidden, so
// a job still calling them fails loudly instead of capturing by accident.
func TestNoLegacyPathRemains(t *testing.T) {
	root := newRootCmd()
	// A desk sends its agent sessions (`cappy sessions push`) since 2026-11-19.
	for _, path := range [][]string{{"capture", "pull", "conversations"}, {"capture", "pull", "sessions"}, {"corpus", "tag"}, {"corpus", "tags"}, {"install"}} {
		if was, _, err := root.Find(path); err == nil && was.CommandPath() == "cappy-corpus "+strings.Join(path, " ") {
			t.Errorf("cappy-corpus %s still resolves", strings.Join(path, " "))
		}
	}
	// cappy's watch tick is the one copy and render since 2026-11-14; add, link
	// and login wrote a workstation's corpus, retired on 2026-11-15.
	for _, verb := range []string{"copy", "render", "add", "link", "login"} {
		if was, _, err := root.Find([]string{"capture", verb}); err == nil && was.CommandPath() == "cappy-corpus capture "+verb {
			t.Errorf("cappy-corpus capture %s still resolves", verb)
		}
	}
	// Correcting and deriving what is held moved to corpus on 2026-11-15:
	// capture is only what takes custody. No alias, so a script names the new path.
	for _, verb := range []string{"purge", "duplicates", "override", "overrides", "rebuild"} {
		if was, _, err := root.Find([]string{"capture", verb}); err == nil && was.CommandPath() == "cappy-corpus capture "+verb {
			t.Errorf("cappy-corpus capture %s still resolves; it is corpus %s", verb, verb)
		}
		if moved, _, err := root.Find([]string{"corpus", verb}); err != nil || moved.CommandPath() != "cappy-corpus corpus "+verb {
			t.Errorf("cappy-corpus corpus %s does not resolve", verb)
		}
	}
	if twins, _, _ := root.Find([]string{"corpus", "duplicates"}); twins.Flags().Lookup("remove") != nil {
		t.Error("cappy-corpus corpus duplicates --remove still parses; --delete replaced it")
	}
	var stdout, stderr bytes.Buffer
	execute([]string{"--help"}, &stdout, &stderr)
	for _, old := range []string{"pull", "search", "changes", "push", "watch", "publish", "fetch"} {
		if strings.Contains(stdout.String(), "\n  "+old+" ") {
			t.Errorf("--help lists %s; a legacy path is gone", old)
		}
	}
}

func TestTheTreeIsThisBinarysAndNotTheOtherOnes(t *testing.T) {
	// Asserted against the tree rather than against the rendered help text: a
	// verb is a word and help is prose, and `strings.Contains(help, "run")`
	// matches file's summary, which says "run log".
	routed := map[string]bool{}
	for path := range clitest.RunnableByPath(newRootCmd()) {
		routed[path] = true
	}
	for _, name := range []string{"capture record", "capture pull", "capture pull teams", "capture pull hubspot", "capture pull slack", "corpus rebuild"} {
		if !routed[name] {
			t.Errorf("no %s command in the tree, and this binary is what answers it", name)
		}
	}
	// This is also the assertion that the split actually happened, and it is
	// the half that matters most here: a binary still carrying cappy's tree
	// would route these too, and the whole claim cappy-corpus makes is that the
	// binary which launches agents and serves chat is a *different artifact*
	// from the one holding the tenant credentials.
	for _, name := range []string{"run", "queue", "status", "quota", "upgrade", "launchpad", "tasks"} {
		if routed[name] {
			t.Errorf("a %s command is in this tree: that is cmd/cappy-worker's", name)
		}
	}
	// `serve` was on that list while it was cappy-worker's daemon, which is
	// `cappy-worker watch` now; cappy-corpus's `serve` is the public corpus's listener, and
	// what must stay out is the daemon operation, whatever it is typed as.
	if op, ok := console.Default().Resolve(console.SurfaceCorpus, "serve"); ok && op.Name != "corpus-serve" {
		t.Errorf("cappy-corpus serve is %s; the chat daemon is cmd/cappy-worker's", op.Name)
	}
}

func TestHelpStillNamesTheBinaryWithNoCommandPath(t *testing.T) {
	// `--help` is what a bare invocation used to be, so the banner assertion
	// moved here with it: stdout carries the help, stderr carries the header
	// and nothing else, and there is no command path because the root is not
	// a command somebody named.
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"--help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute(--help) = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Capture:") {
		t.Errorf("stdout = %q, want the root help listing the commands by topic", stdout.String())
	}
	if !strings.Contains(stderr.String(), "cappy-corpus") {
		t.Errorf("stderr = %q, want the banner to name this binary", stderr.String())
	}
	if strings.Contains(stderr.String(), "·") {
		t.Errorf("stderr = %q, want no command path on the root's own help", stderr.String())
	}
}

func TestExecute_UnknownFlagIsAnInvalidInvocation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := execute([]string{"corpus", "rebuild", "--nonexistent"}, &stdout, &stderr)

	if code != exitInvalidInvocation {
		t.Errorf("execute() = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
	if !strings.Contains(stderr.String(), "nonexistent") {
		t.Errorf("stderr = %q, want it to name the flag", stderr.String())
	}
	if !strings.Contains(stderr.String(), "Usage:") {
		t.Errorf("stderr = %q, want usage on an invalid invocation", stderr.String())
	}
}

// TestVersionFlagReportsTheStampedVersion is cappy-worker's, for this binary:
// --version is a flag and no subcommand, "dev" unless stamped, and prints
// whatever -X main.version wrote.
func TestVersionFlagReportsTheStampedVersion(t *testing.T) {
	if version != "dev" {
		t.Errorf("version = %q in a test build, want %q: only a stamped build names a release", version, "dev")
	}
	if cmd, _, err := newRootCmd().Find([]string{"version"}); err == nil && cmd.Name() == "version" {
		t.Error("cappy-corpus has a version subcommand; --version is a flag, never a verb")
	}

	t.Cleanup(func() { version = "dev" })
	version = "v9.9.9-stamped"
	var stdout, stderr bytes.Buffer
	code := execute([]string{"--version"}, &stdout, &stderr)

	if code != exitOK {
		t.Errorf("execute(--version) = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	if !strings.Contains(stdout.String(), "cappy-corpus version v9.9.9-stamped") {
		t.Errorf("stdout = %q, want it to name the binary and its stamped version", stdout.String())
	}
}

func TestExecute_ErrorsNameThisBinaryAndNoOther(t *testing.T) {
	// Several binaries, several prefixes. An operator pasting an error into a
	// search or a message must be able to tell which one produced it, and
	// another binary's prefix from a process called cappy-corpus is the kind of
	// small lie that costs somebody an hour.
	var stdout, stderr bytes.Buffer
	execute([]string{"nosuchcommand"}, &stdout, &stderr)

	if !strings.Contains(stderr.String(), "cappy-corpus:") {
		t.Errorf("stderr = %q, want the error prefixed with this binary's name", stderr.String())
	}
}

// TestExecute_Help came here with `ingest` from what used to be
// cmd/cappy-worker/main_test.go. It is binary-generic in shape and per-binary in fact:
// the banner is the estate's, the command it names is this tree's.
func TestExecute_Help(t *testing.T) {
	tests := []struct {
		args       []string
		wantBanner string
	}{
		{args: []string{"--help"}, wantBanner: "cappy-corpus\n"},
		{args: []string{"capture", "sweep", "--help"}, wantBanner: "cappy-corpus · capture sweep\n"},
	}

	for _, tt := range tests {
		var stdout, stderr bytes.Buffer
		code := execute(tt.args, &stdout, &stderr)
		if code != exitOK {
			t.Errorf("execute(%v) = %d, want %d; stderr = %s", tt.args, code, exitOK, stderr.String())
		}
		if !strings.Contains(stdout.String(), "Usage:") {
			t.Errorf("execute(%v) stdout = %q, want usage text", tt.args, stdout.String())
		}
		// Contains, not HasPrefix: the banner is a block, and the title sits on
		// its second line beside the mark. The tagline is asserted too, so
		// dropping the mark and printing the bare title still fails here.
		if !strings.Contains(stderr.String(), tt.wantBanner) {
			t.Errorf("execute(%v) stderr = %q, want it to contain banner %q", tt.args, stderr.String(), tt.wantBanner)
		}
		if !strings.Contains(stderr.String(), tagline) {
			t.Errorf("execute(%v) stderr = %q, want cappy-corpus's own tagline %q", tt.args, stderr.String(), tagline)
		}
	}
}

func TestAnInterruptedRunExits130(t *testing.T) {
	// The root context is what arms the ctx.Err() checks the adapters already
	// contained. With context.Background() everywhere, this exit code was
	// unreachable no matter what the user pressed.
	//
	// rebuild is the subject because it reads the store before anything else,
	// through ctx, and propagates the failure rather than absorbing it.
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"corpus", "rebuild"}, &stdout, &stderr)

	if code != exitInterrupted {
		t.Errorf("run() = %d, want %d; stderr = %s", code, exitInterrupted, stderr.String())
	}
}

func TestCommandsReceiveTheRootContext(t *testing.T) {
	// Guards the wiring rather than the symptom: a command that reverted to
	// context.Background() would be a Ctrl-C nothing was listening for, in the
	// binary where a run can legitimately last many minutes.
	root := newRootCmd()
	root.SetArgs([]string{"corpus", "rebuild"})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})

	type ctxKey struct{}
	ctx := context.WithValue(t.Context(), ctxKey{}, "threaded")

	var seen any
	reindexCmd, _, err := root.Find([]string{"corpus", "rebuild"})
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	reindexCmd.RunE = func(cmd *cobra.Command, _ []string) error {
		seen = cmd.Context().Value(ctxKey{})
		return nil
	}

	if execErr := root.ExecuteContext(ctx); execErr != nil {
		t.Fatalf("ExecuteContext: %v", execErr)
	}
	if seen != "threaded" {
		t.Errorf("command saw context value %v, want the root context to be threaded through", seen)
	}
}

func TestEveryCommandRejectsSurplusArgumentsAsExit2(t *testing.T) {
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, sub := range cmd.Commands() {
			walk(sub)
		}
		if !cmd.Runnable() {
			return
		}

		t.Run(cmd.CommandPath(), func(t *testing.T) {
			if cmd.Args == nil {
				t.Fatal("Args is nil, so the command accepts any number of arguments in silence")
			}

			err := cmd.Args(cmd, []string{"a", "b", "c", "d"})
			if err == nil {
				t.Fatal("four arguments were accepted; no command takes that many")
			}

			var exitErr *cli.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("arity error %q is a plain error, so it exits 1 without usage; use an arity helper", err)
			}
			if exitErr.Code() != exitInvalidInvocation {
				t.Errorf("arity error carries exit %d, want %d", exitErr.Code(), exitInvalidInvocation)
			}
			if exitErr.Usage() == nil {
				t.Error("arity error carries no command, so the refusal prints without usage")
			}
		})
	}

	walk(newRootCmd())
}

// TestEveryVerbIsListedUnderATopic is what keeps a new command from arriving
// in "Other commands" and staying there. A topic is this binary's own
// declaration — internal/platform/cli renders whatever newRootCmd declared —
// so nothing shared can assert it, and this walks the tree rather than a list
// somebody has to remember to extend.
func TestEveryVerbIsListedUnderATopic(t *testing.T) {
	root := newRootCmd()

	declared := map[string]bool{}
	for _, group := range root.Groups() {
		declared[group.ID] = true
	}
	if len(declared) == 0 {
		t.Fatal("the root declares no topics, so --help is the alphabetical list again")
	}

	for _, cmd := range root.Commands() {
		if !declared[cmd.GroupID] {
			t.Errorf("%s is in topic %q, which the root does not declare", cmd.Name(), cmd.GroupID)
		}
	}
}

// TestAJobProfileRunIsASCIIWithNoBanner: a hosted stderr is a log pipeline's,
// so a Job draws no banner, and every byte it writes is ASCII, which no mark is.
func TestAJobProfileRunIsASCIIWithNoBanner(t *testing.T) {
	t.Setenv(runtime.EnvProfile, runtime.Job.String())

	var stdout, stderr bytes.Buffer
	execute([]string{"nosuchcommand"}, &stdout, &stderr)

	for _, stream := range []string{stdout.String(), stderr.String()} {
		if i := strings.IndexFunc(stream, func(r rune) bool { return r > unicode.MaxASCII }); i >= 0 {
			t.Errorf("non-ASCII at byte %d of %q", i, stream)
		}
	}
}
