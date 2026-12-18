package selfupdate_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/selfupdate"
)

// GitHub answers the asset by redirecting to storage that refuses a token, so
// the token must reach the API and never the storage.
func TestGitHubReleaseReadsTheLatestReleasesFileWithoutHandingStorageTheToken(t *testing.T) {
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			http.Error(w, "a token was sent to storage", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "the asset")
	}))
	t.Cleanup(storage.Close)
	var api *httptest.Server
	api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, "no token", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/morris-frank/cappy/releases/latest":
			_, _ = io.WriteString(w, `{"assets":[{"name":"SHA256SUMS","url":"`+api.URL+`/assets/1"}]}`)
		case "/assets/1":
			if r.Header.Get("Accept") != "application/octet-stream" {
				http.Error(w, "asked for metadata", http.StatusBadRequest)
				return
			}
			// Storage at localhost and the API at 127.0.0.1: two hosts, as GitHub's are.
			http.Redirect(w, r, strings.Replace(storage.URL, "127.0.0.1", "localhost", 1)+"/blob", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	release := selfupdate.GitHubRelease{Repository: "morris-frank/cappy", Token: "secret", Client: api.Client(), API: api.URL}

	body, _, _, err := release.Open(context.Background(), selfupdate.ManifestName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	got, _ := io.ReadAll(body)
	if string(got) != "the asset" {
		t.Errorf("read %q", got)
	}

	if _, _, _, err := release.Open(context.Background(), "cappy-plan9-mips"); !errors.Is(err, selfupdate.ErrNoReleaseFile) {
		t.Errorf("a file the release lacks = %v, want ErrNoReleaseFile", err)
	}
	if _, _, _, err := (selfupdate.GitHubRelease{Client: api.Client(), API: api.URL}).Open(context.Background(), "x"); err == nil {
		t.Error("no token was not refused")
	}
}
