package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

func credentialEnv(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

var vaultEnv = credentialEnv(map[string]string{
	envVaultURL:   "https://serve.example.com/vault.git",
	envVaultToken: "iap-token",
})

func TestGitCredentialAnswersTheVaultsHostWithABearer(t *testing.T) {
	in := "protocol=https\nhost=serve.example.com\ncapability[]=authtype\n\n"
	var out bytes.Buffer
	if err := gitCredential(t.Context(), "get", strings.NewReader(in), &out, vaultEnv, noAccount); err != nil {
		t.Fatal(err)
	}
	want := "capability[]=authtype\nauthtype=Bearer\ncredential=iap-token\n"
	if out.String() != want {
		t.Fatalf("answered %q, want %q", out.String(), want)
	}
}

func TestGitCredentialTellsNoOtherHostTheToken(t *testing.T) {
	for _, in := range []string{
		"protocol=https\nhost=github.com\ncapability[]=authtype\n",
		"protocol=http\nhost=serve.example.com\ncapability[]=authtype\n",
	} {
		var out bytes.Buffer
		if err := gitCredential(t.Context(), "get", strings.NewReader(in), &out, vaultEnv, noAccount); err != nil {
			t.Fatal(err)
		}
		if out.Len() != 0 {
			t.Fatalf("%q was answered %q", in, out.String())
		}
	}
}

func TestGitCredentialRefusesAGitThatCannotSendABearer(t *testing.T) {
	var out bytes.Buffer
	err := gitCredential(t.Context(), "get", strings.NewReader("protocol=https\nhost=serve.example.com\n"), &out, vaultEnv, noAccount)
	if err == nil || !strings.Contains(err.Error(), "2.46") || out.Len() != 0 {
		t.Fatalf("answered %q, %v", out.String(), err)
	}
}

func TestGitCredentialStoresAndErasesNothing(t *testing.T) {
	for _, action := range []string{"store", "erase"} {
		var out bytes.Buffer
		if err := gitCredential(t.Context(), action, strings.NewReader("protocol=https\nhost=serve.example.com\n"), &out, vaultEnv, noAccount); err != nil || out.Len() != 0 {
			t.Fatalf("%s: %q, %v", action, out.String(), err)
		}
	}
	if err := gitCredential(t.Context(), "forget", strings.NewReader(""), &bytes.Buffer{}, vaultEnv, noAccount); cli.ExitCode(t.Context(), err) != cli.ExitInvalidInvocation {
		t.Fatalf("an unknown action is %v", err)
	}
}

func TestGitCredentialWithoutATokenIsADependency(t *testing.T) {
	env := credentialEnv(map[string]string{envVaultURL: "https://serve.example.com/vault.git", envEntraTenant: "no-such-tenant"})
	err := gitCredential(t.Context(), "get", strings.NewReader("protocol=https\nhost=serve.example.com\ncapability[]=authtype\n"), &bytes.Buffer{}, env, noAccount)
	if cli.ExitCode(t.Context(), err) != cli.ExitDependencyUnavailable {
		t.Fatalf("no token is %v", err)
	}
}
