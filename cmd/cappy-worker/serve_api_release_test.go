package main

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
)

// The worker reads the private repository's release with its own token, and
// says a missing token or file in the API's words for each; the repository is
// CAPPY_RELEASE_REPOSITORY's, so a moved one is configuration.
func TestTheWorkerServesTheLatestReleaseWithItsGitHubToken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	withoutGitHubApp(t)
	for _, name := range githubCredentialNames {
		t.Setenv(name, "")
	}
	if _, _, err := (apiWorker{}).ReleaseFile(t.Context(), "SHA256SUMS"); !errors.Is(err, surfaceapi.ErrUnavailable) {
		t.Errorf("no token = %v, want ErrUnavailable", err)
	}

	var api *httptest.Server
	api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer worker-token" {
			http.Error(w, "no token", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/acme/mario/releases/latest":
			_, _ = io.WriteString(w, `{"tag_name":"v3.133.0","assets":[{"name":"SHA256SUMS","url":"`+api.URL+`/asset"}]}`)
		case "/asset":
			_, _ = io.WriteString(w, "sums")
		}
	}))
	t.Cleanup(api.Close)
	prev := releaseAPI
	releaseAPI = api.URL
	t.Cleanup(func() { releaseAPI = prev })
	t.Setenv("CAPPY_GITHUB_TOKEN", "worker-token")
	t.Setenv("CAPPY_RELEASE_REPOSITORY", "acme/mario")

	var logged bytes.Buffer
	prevLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(prevLog) })
	body, _, err := (apiWorker{}).ReleaseFile(t.Context(), "SHA256SUMS")
	if err != nil {
		t.Fatal(err)
	}
	if line := logged.String(); !strings.Contains(line, "asset=SHA256SUMS") || !strings.Contains(line, "version=v3.133.0") || !strings.Contains(line, "caller=") {
		t.Errorf("logged %q, want the caller, asset and version of the file served", line)
	}
	got, _ := io.ReadAll(body)
	_ = body.Close()
	if string(got) != "sums" {
		t.Errorf("served %q", got)
	}
	if _, _, err := (apiWorker{}).ReleaseFile(t.Context(), "cappy-plan9-mips"); !errors.Is(err, surfaceapi.ErrNotFound) {
		t.Errorf("a file the release lacks = %v, want ErrNotFound", err)
	}
}
