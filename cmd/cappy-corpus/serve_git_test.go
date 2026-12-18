package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/entra"
	"github.com/morris-frank/cappy/internal/platform/iap"
	"github.com/morris-frank/cappy/internal/teamvault/adapter/gitremote"
)

// localVault is GitHub's half run in-process: a bare repository whose
// services are git's own. The SSH transport in front of it is gitremote's
// to prove; this proves serve's gate and route.
type localVault string

func (v localVault) Open(ctx context.Context, service, protocol string) (gitremote.Session, error) {
	cmd := exec.CommandContext(ctx, "git", strings.TrimPrefix(service, "git-"), string(v))
	cmd.Env = append(os.Environ(), "GIT_PROTOCOL="+protocol)
	in, err := cmd.StdinPipe()
	if err != nil {
		return gitremote.Session{}, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return gitremote.Session{}, err
	}
	return gitremote.Session{In: in, Out: out, Wait: cmd.Wait}, cmd.Start()
}

func vaultGit(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=ada@acme.example", "GIT_COMMITTER_NAME=Ada", "GIT_COMMITTER_EMAIL=ada@acme.example")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// startVault runs serve behind IAP over config, with a bare repository as
// the team vault's upstream.
func startVault(t *testing.T, config string) (keys *iapKeys, addr, bare string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	seedTeam(t, config)
	keys = newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	bare = filepath.Join(t.TempDir(), "vault.git")
	if out, err := vaultGit(t, "", "init", "--quiet", "--bare", "--initial-branch=main", bare); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return keys, startServeWith(t, corpusServeOptions{iapKeysURL: keys.url, vault: localVault(bare)}), bare
}

func extraHeader(assertion string) string {
	return fmt.Sprintf("http.extraHeader=x-goog-iap-jwt-assertion: %s", assertion)
}

const vaultReader = "mario-worker@example-project.iam.gserviceaccount.com"

func TestServeBehindIAPIsTheTeamVaultsGitRemote(t *testing.T) {
	keys, addr, bare := startVault(t, "")
	remote := "http://" + addr + vaultPath

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, remote+"/info/refs?service=git-upload-pack", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("an unverified info/refs = %d, want 401", resp.StatusCode)
	}

	header := extraHeader(keys.assertion(t, "ada@acme.example"))
	dir := filepath.Join(t.TempDir(), "clone")
	for _, args := range [][]string{
		{"-c", header, "clone", "--quiet", remote, dir},
		{"-C", dir, "commit", "--quiet", "--allow-empty", "-m", "first note"},
		{"-C", dir, "-c", header, "push", "--quiet", "origin", "HEAD:main"},
	} {
		if out, err := vaultGit(t, "", args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if out, err := vaultGit(t, bare, "log", "--format=%ae", "main"); err != nil || strings.TrimSpace(out) != "ada@acme.example" {
		t.Errorf("upstream main's log = %q (%v), want ada's one commit", out, err)
	}

	// With no [serve] vault_reader, no service account fetches.
	accountHeader := extraHeader(keys.accountAssertion(t, vaultReader))
	if out, err := vaultGit(t, "", "-c", accountHeader, "clone", "--quiet", remote, filepath.Join(t.TempDir(), "worker")); err == nil {
		t.Errorf("an unconfigured service account cloned the team vault:\n%s", out)
	}
}

func TestTheConfiguredServiceAccountFetchesTheTeamVaultAndNothingElse(t *testing.T) {
	keys, addr, bare := startVault(t, "[search]\npublic = [\"slack\"]\n\n[serve]\nvault_reader = \"Mario-Worker@example-project.iam.gserviceaccount.com\"\n")
	remote := "http://" + addr + vaultPath
	seed := filepath.Join(t.TempDir(), "seed")
	ada := extraHeader(keys.assertion(t, "ada@acme.example"))
	for _, args := range [][]string{
		{"-c", ada, "clone", "--quiet", remote, seed},
		{"-C", seed, "commit", "--quiet", "--allow-empty", "-m", "first note"},
		{"-C", seed, "-c", ada, "push", "--quiet", "origin", "HEAD:main"},
	} {
		if out, err := vaultGit(t, "", args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	worker := extraHeader(keys.accountAssertion(t, vaultReader))
	checkout := filepath.Join(t.TempDir(), "worker")
	for _, args := range [][]string{
		{"-c", worker, "clone", "--quiet", remote, checkout},
		{"-C", checkout, "-c", worker, "fetch", "--quiet", "origin"},
	} {
		if out, err := vaultGit(t, "", args...); err != nil {
			t.Fatalf("the vault reader's git %v: %v\n%s", args, err, out)
		}
	}
	if out, err := vaultGit(t, checkout, "log", "--format=%s", "origin/main"); err != nil || strings.TrimSpace(out) != "first note" {
		t.Errorf("the vault reader's origin/main = %q (%v), want ada's note", out, err)
	}

	if _, err := vaultGit(t, checkout, "commit", "--quiet", "--allow-empty", "-m", "the worker's note"); err != nil {
		t.Fatal(err)
	}
	out, err := vaultGit(t, checkout, "-c", worker, "push", "origin", "HEAD:main")
	if err == nil || !strings.Contains(out, "fetches only") {
		t.Errorf("the vault reader's push = %v\n%s\nwant a refusal in words", err, out)
	}
	if log, _ := vaultGit(t, bare, "log", "--format=%s", "main"); strings.TrimSpace(log) != "first note" {
		t.Errorf("upstream main = %q after the vault reader's push, want it untouched", log)
	}

	for name, assertion := range map[string]string{
		"the vault reader": keys.accountAssertion(t, vaultReader),
		"another account":  keys.accountAssertion(t, "someone@example-project.iam.gserviceaccount.com"),
	} {
		for _, target := range []string{
			"/show?locator=slack/channels/C0TRIALS/messages/1754300000.1",
			"/v1/search?query=nitrogen",
			"/",
		} {
			if code, _ := readerGet(t, addr, target, assertion); code != http.StatusUnauthorized {
				t.Errorf("%s's GET %s = %d, want 401", name, target, code)
			}
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+uploadPath, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(iap.Header, assertion)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s's POST %s = %d, want 401", name, uploadPath, resp.StatusCode)
		}
	}
	other := extraHeader(keys.accountAssertion(t, "someone@example-project.iam.gserviceaccount.com"))
	if out, err := vaultGit(t, "", "-c", other, "clone", "--quiet", remote, filepath.Join(t.TempDir(), "other")); err == nil {
		t.Errorf("an unconfigured service account cloned the team vault:\n%s", out)
	}
}

// git-lfs is sent to verify by the address it called, the gateway's /entra/
// twin included, whose prefix serve never sees.
func TestTheLFSVerifyURLIsTheOneTheClientCalled(t *testing.T) {
	r, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://corpus.example.com/vault.git/info/lfs/objects/batch", nil)
	if got := vaultLFSVerifyURL(r); got != "https://corpus.example.com/vault.git/info/lfs/verify" {
		t.Errorf("gated: %s", got)
	}
	r.Header.Set(entra.RouteHeader, "entra")
	if got := vaultLFSVerifyURL(r); got != "https://corpus.example.com/entra/vault.git/info/lfs/verify" {
		t.Errorf("through /entra: %s", got)
	}
}
