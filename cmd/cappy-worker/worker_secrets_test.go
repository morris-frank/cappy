package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

type countingStore struct{ asked int }

func (c *countingStore) Access(context.Context, string) (secrets.Value, error) {
	c.asked++
	return "value", nil
}

// Off GCE nothing is fetched, a project named or not: a workstation's
// cappy-worker never reaches for the worker's keys.
func TestWorkerSecretsAreFetchedOnlyOnGCE(t *testing.T) {
	// Every key the worker fetches, not a copy of the list: one set in the
	// environment running the test is not fetched, and the count comes up short.
	for key := range workerSecrets {
		t.Setenv(key, "")
	}
	offGCE := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(offGCE.Close)
	onGCE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Metadata-Flavor", "Google")
	}))
	t.Cleanup(onGCE.Close)

	for _, tc := range []struct {
		name, project, metadata string
		want                    int
	}{
		{"off GCE", "example-project", offGCE.URL, 0},
		{"no project", "", onGCE.URL, 0},
		{"on GCE", "example-project", onGCE.URL, len(workerSecrets)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envSecretsProject, tc.project)
			store := &countingStore{}
			fetchWorkerSecrets(t.Context(), tc.metadata, func(string) secrets.Store { return store })
			if store.asked != tc.want {
				t.Errorf("asked Secret Manager %d times, want %d", store.asked, tc.want)
			}
			for key := range workerSecrets {
				t.Setenv(key, "")
			}
		})
	}
}

// withoutGitHubApp clears the worker's GitHub App for a test assuming a token,
// since githubToken prefers the App and the hosted worker exports one.
func withoutGitHubApp(t *testing.T) {
	t.Helper()
	for _, key := range []string{envGitHubAppKey, envGitHubAppClientID, envGitHubAppInstallation} {
		t.Setenv(key, "")
	}
}

// What the worker launches as itself reads GH_TOKEN, as gh and the git
// credential helper do, so the worker's token is exported under it; one
// already set wins.
func TestTheWorkerGitHubTokenIsExportedAsGHToken(t *testing.T) {
	withoutGitHubApp(t)
	t.Setenv("CAPPY_GITHUB_TOKEN", "worker")
	t.Setenv("GH_TOKEN", "")
	exportGitHubToken()
	if got := os.Getenv("GH_TOKEN"); got != "worker" {
		t.Errorf("GH_TOKEN = %q, want the worker's", got)
	}
	t.Setenv("GH_TOKEN", "own")
	exportGitHubToken()
	if got := os.Getenv("GH_TOKEN"); got != "own" {
		t.Errorf("GH_TOKEN = %q, want the one already set", got)
	}
}

// With the worker's GitHub App, nothing it launches holds a token that dies in
// an hour: gh, first on PATH, is a shim asking `cappy-worker github token` each
// call, and no GH_TOKEN is exported to go stale. A child cappy-worker leaves it.
func TestTheWorkerGitHubAppReachesGhThroughAShim(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv(datadir.EnvRoot, t.TempDir())
	t.Setenv("GH_TOKEN", "")
	t.Setenv("CAPPY_GITHUB_TOKEN", "personal")
	t.Setenv("CAPPY_GITHUB_APP_KEY", "pem")
	t.Setenv("CAPPY_GITHUB_APP_CLIENT_ID", "Iv23client")
	t.Setenv("CAPPY_GITHUB_APP_INSTALLATION_ID", "177")

	exportGitHubToken()
	exportGitHubToken()
	dir, _, _ := strings.Cut(os.Getenv("PATH"), string(os.PathListSeparator))
	if os.Getenv("PATH") != dir+string(os.PathListSeparator)+bin {
		t.Fatalf("PATH = %q, want the shim's directory once ahead of %s", os.Getenv("PATH"), bin)
	}
	shim, err := os.ReadFile(filepath.Join(dir, "gh"))
	if err != nil || !strings.Contains(string(shim), " github token)") || !strings.Contains(string(shim), filepath.Join(bin, "gh")) {
		t.Errorf("shim = %q, %v; want it to mint and exec %s", shim, err, filepath.Join(bin, "gh"))
	}
	if got := os.Getenv("GH_TOKEN"); got != "" {
		t.Errorf("GH_TOKEN = %q, want none exported beside the app", got)
	}
}

// A PATH already carrying the shim's directory, but not first, still gets a
// shim that execs the real gh: one finding itself would exec itself forever,
// hanging every gh and every git push its credential helper serves.
func TestTheGitHubShimNeverExecsItself(t *testing.T) {
	data, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(datadir.EnvRoot, data)
	dir, err := datadir.Path("github-shim")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/nonexistent"+string(os.PathListSeparator)+dir+string(os.PathListSeparator)+bin)

	githubShim()
	shim, err := os.ReadFile(filepath.Join(dir, "gh"))
	if err != nil || !strings.Contains(string(shim), "exec '"+filepath.Join(bin, "gh")+"'") {
		t.Errorf("shim = %q, %v; want it to exec %s, never itself", shim, err, filepath.Join(bin, "gh"))
	}
}

// The worker's Claude token stores exist only under a named project, a blank
// one naming none, and each is a nil interface where there is none.
func TestTheWorkerSecretManagerNeedsAProjectNamed(t *testing.T) {
	t.Setenv(datadir.EnvRoot, t.TempDir())
	for _, project := range []string{"", "  "} {
		getenv := func(string) string { return project }
		if namedSecretManager(getenv) != nil || claudeTokenStore(getenv) != nil || ownerTokens(getenv) != nil {
			t.Errorf("project %q: a store was built", project)
		}
	}
	getenv := func(key string) string {
		if key == envSecretsProject {
			return " example-core "
		}
		return ""
	}
	if namedSecretManager(getenv) == nil || claudeTokenStore(getenv) == nil || ownerTokens(getenv) == nil {
		t.Error("a named project built no store")
	}
}
