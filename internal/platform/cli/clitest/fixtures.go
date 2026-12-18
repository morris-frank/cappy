package clitest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
)

// The fixtures below were each a copy in two or three `main` packages' tests,
// which cannot call one another's; here they are one.

// IsolatedStore gives one test a data root and a temporary directory of its
// own, and returns the data root, so the records it reads back are only ever
// its own and a recording it makes lands nowhere another test looks.
func IsolatedStore(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CAPPY_DATA_DIR", dir)
	t.Setenv("TMPDIR", t.TempDir())
	return dir
}

// ReadRuns returns every record in store, ordered by run id. Run ids are
// UUIDv7, so that ordering is chronological — which is why the schema chose
// them (see the uuidV7 definition in run-envelope.schema.json).
func ReadRuns(t *testing.T, store string) []runenvelope.RunEnvelope {
	t.Helper()

	matches, err := filepath.Glob(filepath.Join(store, "runs", "*.run.json"))
	if err != nil {
		t.Fatalf("glob run store: %v", err)
	}
	sort.Strings(matches)

	envs := make([]runenvelope.RunEnvelope, 0, len(matches))
	for _, path := range matches {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var env runenvelope.RunEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		// The record's filename is the run's identity, so a record whose name
		// and id disagree is a corrupted store, not a passing test.
		if want := string(env.Id) + ".run.json"; filepath.Base(path) != want {
			t.Errorf("record %s is named for a different run than it carries (%s)", filepath.Base(path), want)
		}
		envs = append(envs, env)
	}
	return envs
}

// ReadOnlyRun returns the single record in store, failing if there is not
// exactly one.
func ReadOnlyRun(t *testing.T, store string) runenvelope.RunEnvelope {
	t.Helper()

	envs := ReadRuns(t, store)
	if len(envs) != 1 {
		t.Fatalf("store holds %d records, want exactly 1", len(envs))
	}
	return envs[0]
}

// AssertBanner checks that the banner reached stderr and, just as importantly,
// that it did not reach stdout: stdout carries only the command's result, so
// `cappy-corpus corpus rebuild | xargs` gets paths and not decoration.
//
// want is the estate's name, not the process's: internal/platform/banner
// deliberately prints "cappy-corpus" from a binary called cappy-corpus.
func AssertBanner(t *testing.T, stdout, stderr, want string) {
	t.Helper()

	if !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain the banner %q", stderr, want)
	}
	if strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want the banner on stderr only", stdout)
	}
}

// WriteEnvFile writes name under a fresh HOME's .config/cappy with mode and
// returns HOME. The chmod is not redundant: WriteFile's mode passes through
// the umask, and the refusal tests need exactly the mode they asked for.
func WriteEnvFile(t *testing.T, name, content string, mode os.FileMode) string {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, ".config", "cappy", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return home
}
