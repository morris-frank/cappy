package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// fakeClaudeInstall is an httptest installer, a runner that records each
// script it is handed and, unless it fails, puts claude in ~/.local/bin.
type fakeClaudeInstall struct {
	home    string
	scripts []string
	fail    error
}

func (f *fakeClaudeInstall) installer(t *testing.T, onPath bool) claudeInstaller {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "echo installing claude\n")
	}))
	t.Cleanup(srv.Close)
	return claudeInstaller{
		url:    srv.URL,
		client: srv.Client(),
		home:   f.home,
		shell:  "/bin/zsh",
		lookPath: func(string) (string, error) {
			if onPath {
				return "/opt/claude/bin/claude", nil
			}
			return "", exec.ErrNotFound
		},
		run: func(_ context.Context, script io.Reader, output io.Writer) error {
			body, _ := io.ReadAll(script)
			f.scripts = append(f.scripts, string(body))
			_, _ = io.WriteString(output, "installer said this\n")
			if f.fail != nil {
				return f.fail
			}
			return writeExecutable(filepath.Join(f.home, ".local", "bin", "claude"))
		},
	}
}

func writeExecutable(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("#!/bin/sh\n"), 0o700) //nolint:gosec // a fake claude
}

func TestSetupClaudeSkipsAClaudeAlreadyOnPath(t *testing.T) {
	fake := &fakeClaudeInstall{home: t.TempDir()}
	var out, errOut bytes.Buffer
	fake.installer(t, true).ensure(t.Context(), &out, &errOut)
	if len(fake.scripts) != 0 {
		t.Errorf("the installer ran %d times with claude present", len(fake.scripts))
	}
	if !strings.Contains(out.String(), "/opt/claude/bin/claude") {
		t.Errorf("setup does not say where claude is:\n%s", out.String())
	}
}

func TestSetupClaudeRunsTheInstallerOnceAndPutsItsBinOnThePath(t *testing.T) {
	fake := &fakeClaudeInstall{home: t.TempDir()}
	var out, errOut bytes.Buffer
	installer := fake.installer(t, false)
	installer.ensure(t.Context(), &out, &errOut)
	if len(fake.scripts) != 1 || fake.scripts[0] != "echo installing claude\n" {
		t.Fatalf("the installer ran with %q, want the fetched script once", fake.scripts)
	}
	if !strings.Contains(errOut.String(), "installer said this") || strings.Contains(out.String(), "installer said this") {
		t.Errorf("the installer's output is not on stderr alone:\nstdout: %s\nstderr: %s", out.String(), errOut.String())
	}
	profile := filepath.Join(fake.home, ".zprofile")
	got, err := os.ReadFile(profile)
	if err != nil || !strings.Contains(string(got), `export PATH="$HOME/.local/bin:$PATH"`) {
		t.Fatalf("%s holds %q, %v", profile, got, err)
	}
	if !strings.Contains(out.String(), "claude-code: installed") {
		t.Errorf("setup does not say claude was installed:\n%s", out.String())
	}

	installer.ensure(t.Context(), &out, &errOut)
	again, _ := os.ReadFile(profile)
	if !bytes.Equal(got, again) {
		t.Errorf("a second pass changed %s:\n%s", profile, again)
	}
}

// A failing installer is said, and setup's later steps still run: the vault
// root is made and setup returns no error.
func TestSetupGoesOnAfterAFailedClaudeInstall(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "vault")
	t.Setenv(envVaultDir, root)
	t.Setenv(envWorkerToken, "a-token")
	t.Setenv(envCorpusToken, "")
	fake := &fakeClaudeInstall{home: t.TempDir(), fail: errors.New("exit status 1")}
	installer := fake.installer(t, false)
	var out bytes.Buffer
	err := setup(t.Context(), setupIO{
		in: strings.NewReader(""), out: &out, errOut: &out,
		without: []string{"team-vault"},
		claude:  &installer,
	})
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out.String())
	}
	if len(fake.scripts) != 1 {
		t.Errorf("the installer ran %d times, want once", len(fake.scripts))
	}
	if !strings.Contains(out.String(), "claude-code: not installed") {
		t.Errorf("the failed install is not said:\n%s", out.String())
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("setup stopped before the vault root: %v\n%s", err, out.String())
	}
}

// fakeClaudeCLI is a claude whose marketplaces and plugins are two lists,
// listed as `--json` lists them and grown by add and install, unless the
// command named in fail fails.
type fakeClaudeCLI struct {
	marketplaces, plugins []string
	calls                 []string
	fail                  string
}

func (f *fakeClaudeCLI) run(_ context.Context, path string, _ io.Writer, args ...string) ([]byte, error) {
	if path != "/opt/claude/bin/claude" {
		return nil, errors.New("ran " + path)
	}
	call := strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if f.fail != "" && strings.HasPrefix(call, f.fail) {
		return nil, errors.New("exit status 1")
	}
	var listed []map[string]string
	switch {
	case call == "plugin marketplace list --json":
		for _, name := range f.marketplaces {
			listed = append(listed, map[string]string{"name": name})
		}
	case call == "plugin list --json":
		for _, id := range f.plugins {
			listed = append(listed, map[string]string{"id": id})
		}
	case call == "plugin marketplace add Acme/claude-plugin":
		f.marketplaces = append(f.marketplaces, "acme")
		return nil, nil
	case strings.HasPrefix(call, "plugin install "):
		f.plugins = append(f.plugins, strings.TrimPrefix(call, "plugin install "))
		return nil, nil
	default:
		return nil, errors.New("unexpected " + call)
	}
	return json.Marshal(listed)
}

func (f *fakeClaudeCLI) installer(t *testing.T) claudeInstaller {
	t.Helper()
	installer := (&fakeClaudeInstall{home: t.TempDir()}).installer(t, true)
	installer.claude = f.run
	installer.marketplace = "Acme/claude-plugin"
	installer.teamPlugins = []string{"acme-general@acme", "acme-engineering@acme"}
	return installer
}

func TestSetupClaudeAddsTheTeamMarketplaceAndInstallsBothPluginsOnce(t *testing.T) {
	fake := &fakeClaudeCLI{}
	installer := fake.installer(t)
	var out, errOut bytes.Buffer
	installer.plugins(t.Context(), "/opt/claude/bin/claude", &out, &errOut)
	for _, want := range []string{
		"acme marketplace: installed", "acme-general: installed", "acme-engineering: installed",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("setup does not say %q:\n%s", want, out.String())
		}
	}
	if !slices.Equal(fake.plugins, []string{"acme-general@acme", "acme-engineering@acme"}) {
		t.Errorf("installed %q", fake.plugins)
	}

	fake.calls = nil
	out.Reset()
	installer.plugins(t.Context(), "/opt/claude/bin/claude", &out, &errOut)
	if slices.ContainsFunc(fake.calls, func(c string) bool { return !strings.HasSuffix(c, "--json") }) {
		t.Errorf("a rerun changed something: %q", fake.calls)
	}
	if strings.Count(out.String(), ": present") != 3 {
		t.Errorf("a rerun does not say all three present:\n%s", out.String())
	}
}

// A refused add — no credentials for the private repository — is said with
// the commands that do it by hand, and no install is tried without it.
func TestSetupClaudeSaysAFailedMarketplaceAddByHand(t *testing.T) {
	fake := &fakeClaudeCLI{fail: "plugin marketplace add"}
	installer := fake.installer(t)
	var out, errOut bytes.Buffer
	installer.plugins(t.Context(), "/opt/claude/bin/claude", &out, &errOut)
	for _, want := range []string{
		"acme marketplace: not installed",
		"claude plugin marketplace add Acme/claude-plugin",
		"claude plugin install acme-general@acme",
		"claude plugin install acme-engineering@acme",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("setup does not say %q:\n%s", want, out.String())
		}
	}
	if slices.ContainsFunc(fake.calls, func(c string) bool { return strings.HasPrefix(c, "plugin install") }) {
		t.Errorf("installed without the marketplace: %q", fake.calls)
	}
}

// A fresh machine's add is not stopped at github.com's fingerprint: the
// published keys are trusted first, once, and an add refused over SSH is
// retried over HTTPS.
func TestSetupClaudeTrustsGitHubOnceAndFallsBackToHTTPS(t *testing.T) {
	meta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ssh_keys":["ssh-ed25519 AAAAtest"]}`)
	}))
	t.Cleanup(meta.Close)
	fake := &fakeClaudeCLI{fail: "plugin marketplace add Acme/claude-plugin"}
	installer := fake.installer(t)
	installer.githubMeta = meta.URL
	var out, errOut bytes.Buffer
	if _, err := installer.addMarketplace(t.Context(), "/opt/claude/bin/claude", &errOut); err == nil {
		t.Fatal("the fake accepted an HTTPS add it does not know")
	}
	if !slices.Contains(fake.calls, "plugin marketplace add https://github.com/Acme/claude-plugin.git") {
		t.Errorf("no HTTPS retry: %q", fake.calls)
	}
	_, _ = installer.addMarketplace(t.Context(), "/opt/claude/bin/claude", &out)
	known, err := os.ReadFile(filepath.Join(installer.home, ".ssh", "known_hosts"))
	if err != nil || string(known) != "github.com ssh-ed25519 AAAAtest\n" {
		t.Errorf("known_hosts holds %q, %v", known, err)
	}
}
