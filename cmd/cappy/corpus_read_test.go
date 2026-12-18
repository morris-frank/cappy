package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

// An agent's search sends CAPPY_CORPUS_TOKEN as its bearer, keeps the sources
// it asked for, and fetch writes the markdown a hit's locator names.
func TestAnAgentSearchesAndFetchesWithTheInjectedToken(t *testing.T) {
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	serve := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer jwt" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/search":
			_, _ = w.Write([]byte(`{"data":{"hits":[{"source":"slack","title":"a","locator":"s/1","line":"x"},{"source":"zotero","title":"b\tc","locator":"n/1","line":"y"}]}}`))
		case "/v1/fetch":
			_, _ = w.Write([]byte(`{"data":{"document":{"locator":"n/1","markdown":"# b\n"}}}`))
		}
	}))
	defer serve.Close()
	env := envOf(map[string]string{envCorpusURL: serve.URL, envCorpusToken: "jwt"})

	var out bytes.Buffer
	if err := corpusSearch(t.Context(), "q", "all", []string{"zotero"}, 20, false, &out, env); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "zotero\tn/1\ty\tb c\n" {
		t.Errorf("search = %q", got)
	}
	out.Reset()
	if err := corpusFetch(t.Context(), "n/1", false, &out, env); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "# b\n" {
		t.Errorf("fetch = %q", got)
	}
}

// --in reaches serve as the query line's in: term, and all as none.
func TestSearchInAsksServeForThatPart(t *testing.T) {
	var asked []string
	serve := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Query().Get("query"))
		_, _ = w.Write([]byte(`{"data":{"hits":[]}}`))
	}))
	defer serve.Close()
	env := envOf(map[string]string{envCorpusURL: serve.URL, envCorpusToken: "jwt"})
	for _, in := range []string{"content", "meta", "all"} {
		if err := corpusSearch(t.Context(), "Ada Lovelace", in, nil, 20, false, io.Discard, env); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"in:content Ada Lovelace", "in:meta Ada Lovelace", "Ada Lovelace"}; !slices.Equal(asked, want) {
		t.Errorf("serve was asked %q, want %q", asked, want)
	}
}

// A corpus index not consulted is a dependency unavailable, in the
// listener's words, never a capability failure.
func TestSearchWhileTheIndexIsNotConsultedIsADependency(t *testing.T) {
	serve := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "0")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"operation":"document-search","error":"the index was not consulted: the corpus index is being upgraded"}`))
	}))
	defer serve.Close()
	env := envOf(map[string]string{envCorpusURL: serve.URL, envCorpusToken: "jwt"})

	err := corpusSearch(t.Context(), "q", "all", nil, 20, false, io.Discard, env)
	if cli.ExitCode(t.Context(), err) != cli.ExitDependencyUnavailable || !strings.Contains(fmt.Sprint(err), "being upgraded") {
		t.Errorf("search = %v (exit %d), want exit %d naming the reason", err, cli.ExitCode(t.Context(), err), cli.ExitDependencyUnavailable)
	}
}

// vault pull clones where there is no checkout, and after that brings it to
// the remote's head, a local edit discarded.
func TestVaultPullClonesThenResetsToTheRemote(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.email=a@b", "-c", "user.name=a"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	remote, work, clone := filepath.Join(dir, "r.git"), filepath.Join(dir, "w"), filepath.Join(dir, "c")
	git("init", "-q", "--bare", remote)
	git("clone", "-q", remote, work)
	commit := func(body string) {
		if err := os.WriteFile(filepath.Join(work, "note.md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		git("-C", work, "add", "note.md")
		git("-C", work, "commit", "-qm", body)
		git("-C", work, "push", "-q", "origin", "HEAD")
	}
	t.Setenv(envVaultURL, "file://"+remote)
	t.Setenv(envVaultToken, "jwt")
	pull := func() string {
		t.Helper()
		cmd := newVaultPullCmd()
		cmd.SetArgs([]string{clone})
		cmd.SetErr(io.Discard)
		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(filepath.Join(clone, "note.md"))
		return string(got)
	}
	commit("one")
	if got := pull(); got != "one" {
		t.Errorf("first pull = %q, want a clone", got)
	}
	commit("two")
	_ = os.WriteFile(filepath.Join(clone, "note.md"), []byte("local"), 0o600)
	if got := pull(); got != "two" {
		t.Errorf("second pull = %q, want the remote's head", got)
	}
}
