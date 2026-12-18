package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

func TestExecute_ReadsCorpusEnvBeforeAnyCommand(t *testing.T) {
	t.Setenv("CAPPY_ENV_FILE_PROBE", "")
	_ = os.Unsetenv("CAPPY_ENV_FILE_PROBE")
	t.Setenv("HOME", clitest.WriteEnvFile(t, envFileName, "CAPPY_ENV_FILE_PROBE=http://from.file\n", 0o600))
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"--version"}, &stdout, &stderr); code != cli.ExitOK {
		t.Fatalf("execute = %d, want %d; stderr = %s", code, cli.ExitOK, stderr.String())
	}
	if got := os.Getenv("CAPPY_ENV_FILE_PROBE"); got != "http://from.file" {
		t.Errorf("CAPPY_ENV_FILE_PROBE = %q, want the file's", got)
	}
}

func TestExecute_AnEnvFileOthersCanReadIsRefusedBeforeAnyCommand(t *testing.T) {
	t.Setenv("CAPPY_ENV_FILE_PROBE", "")
	_ = os.Unsetenv("CAPPY_ENV_FILE_PROBE")
	t.Setenv("HOME", clitest.WriteEnvFile(t, envFileName, "CAPPY_ENV_FILE_PROBE=http://from.file\n", 0o640))
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"corpus", "overrides"}, &stdout, &stderr); code != cli.ExitDependencyUnavailable {
		t.Fatalf("execute = %d, want %d; stderr = %s", code, cli.ExitDependencyUnavailable, stderr.String())
	}
	if !strings.Contains(stderr.String(), "chmod 600") {
		t.Errorf("stderr = %q, want the refusal in words", stderr.String())
	}
}
