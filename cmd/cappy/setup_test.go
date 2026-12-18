package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/datadir"
)

func TestSetupRefusesWithoutAVaultRoot(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, "")
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"setup"}, &stdout, &stderr); code != cli.ExitInvalidInvocation {
		t.Fatalf("execute() = %d, want 2; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), envVaultDir) {
		t.Errorf("the refusal does not name %s: %s", envVaultDir, stderr.String())
	}
}

// Setup's first step signs in where nothing pasted covers the components and
// the Keychain holds no sign-in, and leaves a held sign-in as it is.
func TestSetupSignsInUnlessSignedInOrPasted(t *testing.T) {
	l, store := fakeLogin(t)
	var out bytes.Buffer
	s := setupIO{out: &out, errOut: &out, login: &l}
	none := envOf(map[string]string{envWorkerToken: "iap"})
	if signedIn, err := setupSignIn(t.Context(), s, none, true); err != nil || !signedIn || store.value != "refresh-1" {
		t.Fatalf("setup without a corpus token: %v, %v, kept %q\n%s", signedIn, err, store.value, out.String())
	}
	if signedIn, err := setupSignIn(t.Context(), s, none, true); err != nil || !signedIn || store.value != "refresh-1" ||
		!strings.Contains(out.String(), "already signed in") {
		t.Fatalf("a second setup: %v, %v, kept %q\n%s", signedIn, err, store.value, out.String())
	}
	store.value = ""
	if signedIn, err := setupSignIn(t.Context(), s, none, false); err != nil || signedIn || store.value != "" {
		t.Fatalf("a pasted worker token without the team vault signed in: %v, %v", signedIn, err)
	}
}

// A first run makes the vault root, clones the team checkout, installs the
// root's shared files, writes the vault hosted renders for Ada and, on an empty
// answer, installs the desk; a second run says each is already done and changes
// nothing, launchd included.
func TestSetupBuildsTheVaultAndASecondRunChangesNothing(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	data := clitest.IsolatedStore(t)
	work := t.TempDir()
	bare := filepath.Join(work, "vault.git")
	runGit(t, work, "init", "--quiet", "--bare", "--initial-branch=main", bare)
	seed := filepath.Join(work, "seed")
	runGit(t, work, "clone", "--quiet", bare, seed)
	writeFile(t, filepath.Join(seed, "plan.md"), "the plan\n")
	writeFile(t, filepath.Join(seed, "_root", "MANIFEST"), "AGENTS.md\n")
	writeFile(t, filepath.Join(seed, "_root", "AGENTS.md"), "the team's agreement\n")
	runGit(t, seed, "add", "-A")
	runGit(t, seed, "commit", "--quiet", "-m", "seed")
	runGit(t, seed, "push", "--quiet", "origin", "HEAD:main")

	token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"email":"ada@acme.example"}`)) + ".signature"
	weekly := vaultFile("meetings/Weekly.md", sealedNote(intakedomain.SourceKindTeams, "m", "Weekly", "2026-11-10", "words"))
	serve := startVaultServe(t, map[string]map[string]any{
		"":   {"reset": true, "cursor": "c1", "files": []any{weekly}},
		"c1": {"since": "c1", "cursor": "c1"},
	})

	vaultRoot := filepath.Join(work, "vault")
	t.Setenv(envVaultDir, vaultRoot)
	t.Setenv(envVaultURL, bare)
	t.Setenv(envVaultToken, token)
	t.Setenv(envCorpusURL, serve.base)
	t.Setenv(envWorkerToken, "a-token")
	t.Setenv("HOME", t.TempDir())
	desk, launchd := testDeskService(t, "/Users/someone/bin/cappy")

	var first bytes.Buffer
	if err := setup(t.Context(), setupIO{in: strings.NewReader(""), out: &first, errOut: &first, desk: &desk}); err != nil {
		t.Fatalf("setup: %v\n%s", err, first.String())
	}
	if got, err := os.ReadFile(filepath.Join(vaultRoot, teamDir, "plan.md")); err != nil || string(got) != "the plan\n" {
		t.Errorf("the team checkout holds %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(vaultRoot, "AGENTS.md")); err != nil || string(got) != "the team's agreement\n" {
		t.Errorf("the vault root's AGENTS.md is %q, %v", got, err)
	}
	if notes, _ := filepath.Glob(filepath.Join(vaultRoot, "meetings", "*.md")); len(notes) == 0 {
		t.Errorf("no meeting note was published under %s:\n%s", vaultRoot, first.String())
	}
	if _, err := os.Stat(desk.plist()); err != nil {
		t.Errorf("an empty answer installed no desk: %v", err)
	}

	before := snapshot(t, vaultRoot, data, desk.home)
	launchd.calls = nil
	var second bytes.Buffer
	if err := setup(t.Context(), setupIO{in: strings.NewReader(""), out: &second, errOut: &second, desk: &desk}); err != nil {
		t.Fatalf("second setup: %v\n%s", err, second.String())
	}
	if after := snapshot(t, vaultRoot, data, desk.home); !maps.Equal(before, after) {
		t.Errorf("a second run changed files:\nbefore %v\nafter  %v", before, after)
	}
	if len(launchd.calls) != 0 {
		t.Errorf("a second run asked launchd %q", launchd.calls)
	}
	for _, said := range []string{"left as is", "already"} {
		if !strings.Contains(second.String(), said) {
			t.Errorf("the second run never says %q:\n%s", said, second.String())
		}
	}
}

// Without the team vault, setup clones nothing and asks for no corpus token:
// it makes the vault root, skips the vault that token would render, and
// leaves the desk uninstalled on an empty answer.
func TestSetupWithoutTheTeamVaultClonesNothingAndNeedsNoCorpusToken(t *testing.T) {
	clitest.IsolatedStore(t)
	vaultRoot := filepath.Join(t.TempDir(), "vault")
	t.Setenv(envVaultDir, vaultRoot)
	t.Setenv(envVaultURL, filepath.Join(t.TempDir(), "nowhere.git"))
	t.Setenv(envCorpusToken, "")
	t.Setenv(envWorkerToken, "a-token")
	t.Setenv("HOME", t.TempDir())
	desk, launchd := testDeskService(t, "/Users/someone/bin/cappy")

	var out bytes.Buffer
	s := setupIO{in: strings.NewReader(""), out: &out, errOut: &out, without: []string{"team-vault"}, desk: &desk}
	if err := setup(t.Context(), s); err != nil {
		t.Fatalf("setup: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(vaultRoot, teamDir)); err == nil {
		t.Errorf("setup cloned a team vault it was told to leave out:\n%s", out.String())
	}
	if strings.Contains(out.String(), "gcloud") {
		t.Errorf("setup asked for %s:\n%s", envCorpusToken, out.String())
	}
	if _, err := os.Stat(desk.plist()); err == nil || len(launchd.calls) != 0 {
		t.Errorf("an empty answer without the team vault installed the desk: %q", launchd.calls)
	}
	for _, never := range []string{"cappy-worker", "loop schedule", "local worker", "tools:"} {
		if strings.Contains(out.String(), never) {
			t.Errorf("setup said %q, though a desk is cappy alone:\n%s", never, out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "bin", "cappy-worker")); err == nil {
		t.Error("setup placed a cappy-worker on the desk")
	}
}

// No workstation runs cappy-worker, so setup offers it as no component, and
// naming it is a component that does not exist.
func TestSetupOffersNoWorker(t *testing.T) {
	if slices.Contains(setupComponents, "cappy-worker") {
		t.Errorf("setupComponents = %v, want no cappy-worker", setupComponents)
	}
	clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"setup", "--without", "cappy-worker"}, &stdout, &stderr); code != cli.ExitInvalidInvocation {
		t.Errorf("setup --without cappy-worker = %d, want 2; stderr = %s", code, stderr.String())
	}
}

// snapshot is every file under dirs, by path, with its bytes and mtime.
func snapshot(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			body, err := os.ReadFile(path) //nolint:gosec // a test's own temp tree
			if err != nil {
				return err
			}
			files[path] = info.ModTime().String() + " " + string(body)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

// A vault folder typed at setup is used and kept in cappy.env; Enter keeps
// the default.
func TestSetupKeepsAChosenVaultFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(envVaultDir, filepath.Join(home, "vault"))
	var out strings.Builder
	s := setupIO{out: &out, errOut: &out}
	root, chosen, err := chooseVaultRoot(s, bufio.NewReader(strings.NewReader("~/notes/vault\n")), filepath.Join(home, "vault"))
	if err != nil || !chosen || root != filepath.Join(home, "notes", "vault") || os.Getenv(envVaultDir) != root {
		t.Fatalf("chose %q (%v), %v; env %q", root, chosen, err, os.Getenv(envVaultDir))
	}
	env, err := os.ReadFile(filepath.Join(home, ".config", "cappy", envFileName))
	if err != nil || string(env) != envVaultDir+"="+root+"\n" {
		t.Errorf("cappy.env holds %q, %v", env, err)
	}
	if root, chosen, _ := chooseVaultRoot(s, bufio.NewReader(strings.NewReader("\n")), "/x/vault"); root != "/x/vault" || chosen {
		t.Errorf("Enter chose %q (%v)", root, chosen)
	}
}

func TestSharedAccountLeavesMeetingsHosted(t *testing.T) {
	data := t.TempDir()
	t.Setenv(datadir.EnvRoot, data)
	var out strings.Builder
	s := setupIO{out: &out, errOut: &out}
	if err := askSharedAccount(s, bufio.NewReader(strings.NewReader("\n"))); err != nil || fileExists(filepath.Join(data, config.FileName)) {
		t.Fatalf("Enter wrote a config: %v", err)
	}
	held := "[fetch]\nsince = \"2026-01-01\"\n"
	if err := os.WriteFile(filepath.Join(data, config.FileName), []byte(held), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := askSharedAccount(s, bufio.NewReader(strings.NewReader("y\n"))); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		t.Fatal(err)
	}
	scope, err := accountScope(cfg.Fetch)
	if err != nil || cfg.Fetch.Since != "2026-01-01" || !slices.Contains(scope.exclude, "transcript") || !slices.Contains(scope.exclude, "message") || !slices.Contains(scope.exclude, "claude-code") {
		t.Errorf("fetch %+v, scope %+v, %v", cfg.Fetch, scope, err)
	}
}
