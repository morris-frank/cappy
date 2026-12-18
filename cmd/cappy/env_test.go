package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// recorder is an environment a test can read back.
type recorder map[string]string

func (r recorder) lookup(k string) (string, bool) { v, ok := r[k]; return v, ok }
func (r recorder) set(k, v string) error          { r[k] = v; return nil }

func TestExecute_AnEnvFileOthersCanReadIsRefusedBeforeAnyCommand(t *testing.T) {
	noWorker(t)
	t.Setenv("CAPPY_VAULT_DIR", "")
	_ = os.Unsetenv("CAPPY_VAULT_DIR")
	home := clitest.WriteEnvFile(t, envFileName, "CAPPY_VAULT_DIR=/from/file\n", 0o640)
	t.Setenv("HOME", home)
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"worker"}, &stdout, &stderr); code != cli.ExitDependencyUnavailable {
		t.Fatalf("execute = %d, want %d; stderr = %s", code, cli.ExitDependencyUnavailable, stderr.String())
	}
	if !strings.Contains(stderr.String(), "chmod 600") {
		t.Errorf("stderr = %q, want the refusal in words", stderr.String())
	}
	if _, set := os.LookupEnv("CAPPY_VAULT_DIR"); set {
		t.Error("CAPPY_VAULT_DIR set from a refused file")
	}
}

func TestDeriveEnv_TheVaultRemoteIsTheCorpusAndTheRootIsHomeVault(t *testing.T) {
	home := t.TempDir()
	env := recorder{envCorpusURL: "https://serve.example/"}
	if err := deriveEnv(home, env.lookup, env.set); err != nil {
		t.Fatal(err)
	}
	if got := env[envVaultURL]; got != "https://serve.example/vault.git" {
		t.Errorf("%s = %q, want the corpus's /vault.git", envVaultURL, got)
	}
	if got := env[envVaultDir]; got != filepath.Join(home, "vault") {
		t.Errorf("%s = %q, want ~/vault", envVaultDir, got)
	}
}

func TestDeriveEnv_AStatedValueWinsAndAnEmptyOneIsAChoice(t *testing.T) {
	home := t.TempDir()
	env := recorder{envCorpusURL: "https://serve.example", envVaultURL: "https://other.example/vault.git", envVaultDir: ""}
	if err := deriveEnv(home, env.lookup, env.set); err != nil {
		t.Fatal(err)
	}
	if got := env[envVaultURL]; got != "https://other.example/vault.git" {
		t.Errorf("%s = %q, want the stated one", envVaultURL, got)
	}
	if got := env[envVaultDir]; got != "" {
		t.Errorf("%s = %q, want it left empty", envVaultDir, got)
	}
}

func TestDeriveEnv_NothingStatedIsTheHostedCorpus(t *testing.T) {
	stamp(t, &hostedCorpus, "https://corpus.example.com")
	home := t.TempDir()
	env := recorder{}
	if err := deriveEnv(home, env.lookup, env.set); err != nil {
		t.Fatal(err)
	}
	if got := env[envVaultURL]; got != "https://corpus.example.com/vault.git" {
		t.Errorf("%s = %q, want the hosted corpus's /vault.git", envVaultURL, got)
	}
}

// An unstamped build derives no remote from a corpus nobody named.
func TestDeriveEnv_AnUnstampedBuildNamesNoVaultRemote(t *testing.T) {
	stamp(t, &hostedCorpus, "")
	env := recorder{}
	if err := deriveEnv(t.TempDir(), env.lookup, env.set); err != nil {
		t.Fatal(err)
	}
	if _, ok := env[envVaultURL]; ok {
		t.Errorf("%s = %q, want it unset", envVaultURL, env[envVaultURL])
	}
}

func TestDeriveEnv_AnEmptyCorpusNamesNoVaultRemote(t *testing.T) {
	home := t.TempDir()
	env := recorder{envCorpusURL: ""}
	if err := deriveEnv(home, env.lookup, env.set); err != nil {
		t.Fatal(err)
	}
	if _, ok := env[envVaultURL]; ok {
		t.Errorf("%s = %q, want it unset", envVaultURL, env[envVaultURL])
	}
}
