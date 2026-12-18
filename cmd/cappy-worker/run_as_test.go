package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
)

// fakeHarnesses puts a `claude` and a `codex` on an otherwise empty PATH, each
// printing the directory variable it was started under and its arguments, one
// per line, so stdout is both the evidence and the passthrough.
func fakeHarnesses(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	for name, variable := range map[string]string{"claude": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME"} {
		script := "#!/bin/sh\nprintf '%s\\n' \"" + name + "\" \"$" + variable + "\" \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

// rotationOf configures one Claude profile stating fraser's account and one
// codex home, and returns their directories.
func rotationOf(t *testing.T) (claudeDir, codexHome string) {
	t.Helper()
	claudeDir = filepath.Join(t.TempDir(), "profile-a")
	codexHome = filepath.Join(t.TempDir(), "codex-b")
	for _, dir := range []string{claudeDir, codexHome} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(claudeDir, ".claude.json"), []byte(`{"oauthAccount":{"emailAddress":"fraser@example.com"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(agentrun.EnvClaudeCredentials, claudeDir)
	t.Setenv(agentrun.EnvCodexCredentials, codexHome)
	return claudeDir, codexHome
}

func TestRunAsStartsTheSlotsHarnessUnderItsDirectory(t *testing.T) {
	dataRoot(t, "")
	claudeDir, codexHome := rotationOf(t)
	fakeHarnesses(t)

	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"session", "start", "fraser", "--", "--resume", "abc"}, []string{"claude", claudeDir, "--resume", "abc"}},
		{[]string{"session", "start", "codex-b"}, []string{"codex", codexHome}},
	} {
		var stdout, stderr bytes.Buffer
		if code := execute(tc.args, &stdout, &stderr); code != exitOK {
			t.Fatalf("%v = %d, want %d; stderr = %s", tc.args, code, exitOK, stderr.String())
		}
		if got := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n"); strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%v: the harness received %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestRunAsAnUnknownSlotIsExit2ListingTheSlots(t *testing.T) {
	dataRoot(t, "")
	rotationOf(t)
	fakeHarnesses(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"session", "start", "nobody"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Fatalf("run-as nobody = %d, want %d", code, exitInvalidInvocation)
	}
	if !strings.Contains(stderr.String(), "fraser, codex-b") {
		t.Errorf("stderr = %q, want it to list the rotation's slots", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want no harness started", stdout.String())
	}
}

func TestRunAsWithNoSlotTakesTheFirstUsableEntryNoOneOwns(t *testing.T) {
	dataRoot(t, "")
	claudeDir, _ := rotationOf(t)
	fakeHarnesses(t)
	rows := subscriptionQuotaRows
	t.Cleanup(func() { subscriptionQuotaRows = rows })
	subscriptionQuotaRows = func(context.Context) []subscriptionQuota {
		return []subscriptionQuota{{Name: "theirs", Owner: "someone@example.com"}, {Name: "fraser"}, {Name: "codex-b"}}
	}

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"session", "start", "--", "--resume"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("session start = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	if got, want := strings.TrimSuffix(stdout.String(), "\n"), "claude\n"+claudeDir+"\n--resume"; got != want {
		t.Errorf("the harness received %q, want %q", got, want)
	}
	if !strings.Contains(stderr.String(), "fraser") {
		t.Errorf("stderr = %q, want it to name the entry taken", stderr.String())
	}
}

func TestRunAsWithNoUsableSlotIsExit4(t *testing.T) {
	dataRoot(t, "")
	rotationOf(t)
	fakeHarnesses(t)
	rows := subscriptionQuotaRows
	t.Cleanup(func() { subscriptionQuotaRows = rows })
	subscriptionQuotaRows = func(context.Context) []subscriptionQuota {
		return []subscriptionQuota{{Name: "theirs", Owner: "someone@example.com"}}
	}

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"session", "start"}, &stdout, &stderr); code != exitDependencyUnavailable {
		t.Fatalf("session start = %d, want %d", code, exitDependencyUnavailable)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want no harness started", stdout.String())
	}
}

func TestRunAsWithAnEmptyRotationIsExit2NamingTheVariables(t *testing.T) {
	dataRoot(t, "")
	t.Setenv(agentrun.EnvClaudeCredentials, "")
	t.Setenv(agentrun.EnvCodexCredentials, "")
	fakeHarnesses(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"session", "start", "nobody"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Fatalf("session start nobody = %d, want %d", code, exitInvalidInvocation)
	}
	if got := stderr.String(); !strings.Contains(got, "nor any") || !strings.Contains(got, agentrun.EnvClaudeCredentials) || !strings.Contains(got, agentrun.EnvCodexCredentials) {
		t.Errorf("stderr = %q, want it to say the rotation is empty and name both variables", got)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want no harness started", stdout.String())
	}
}
