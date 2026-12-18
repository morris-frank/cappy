package envfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

// writeEnvFile writes content to a fresh file with mode and returns its path.
func writeEnvFile(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.env")
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// recorder is an environment a test can read back.
type recorder map[string]string

func (r recorder) lookup(k string) (string, bool) { v, ok := r[k]; return v, ok }
func (r recorder) set(k, v string) error          { r[k] = v; return nil }

func TestLoad_TheProcessEnvironmentWinsOverTheFile(t *testing.T) {
	path := writeEnvFile(t, "# the desk's worker\n\nCAPPY_WORKER_URL=https://file.example\nCAPPY_CORPUS_TOKEN=tok=en#1\n", 0o600)
	env := recorder{"CAPPY_WORKER_URL": "http://127.0.0.1:1"}
	if err := Load(path, env.lookup, env.set); err != nil {
		t.Fatal(err)
	}
	if got := env["CAPPY_WORKER_URL"]; got != "http://127.0.0.1:1" {
		t.Errorf("CAPPY_WORKER_URL = %q, want the process's", got)
	}
	if got := env["CAPPY_CORPUS_TOKEN"]; got != "tok=en#1" {
		t.Errorf("CAPPY_CORPUS_TOKEN = %q, want the file's value verbatim", got)
	}
}

func TestLoad_AnAbsentFileIsSilence(t *testing.T) {
	env := recorder{}
	if err := Load(filepath.Join(t.TempDir(), "absent.env"), env.lookup, env.set); err != nil {
		t.Fatalf("Load = %v, want nil", err)
	}
	if len(env) != 0 {
		t.Errorf("env = %v, want nothing set", env)
	}
}

func TestLoad_AFileOthersCanReadIsRefusedWhole(t *testing.T) {
	path := writeEnvFile(t, "CAPPY_WORKER_URL=https://file.example\n", 0o640)
	env := recorder{}
	err := Load(path, env.lookup, env.set)
	if code := cli.ExitCode(t.Context(), err); code != cli.ExitDependencyUnavailable {
		t.Fatalf("exit = %d (%v), want %d", code, err, cli.ExitDependencyUnavailable)
	}
	if !strings.Contains(err.Error(), "chmod 600") || len(env) != 0 {
		t.Errorf("error = %q, env = %v; want the refusal in words and nothing used", err, env)
	}
}

func TestLoad_AMalformedLineRefusesTheWholeFile(t *testing.T) {
	path := writeEnvFile(t, "CAPPY_WORKER_URL=https://file.example\nsecret-without-a-name\n", 0o600)
	env := recorder{}
	err := Load(path, env.lookup, env.set)
	if code := cli.ExitCode(t.Context(), err); code != cli.ExitDependencyUnavailable {
		t.Fatalf("exit = %d (%v), want %d", code, err, cli.ExitDependencyUnavailable)
	}
	if !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "secret") {
		t.Errorf("error = %q, want the line number and none of its bytes", err)
	}
	if len(env) != 0 {
		t.Errorf("env = %v, want nothing used", env)
	}
}
