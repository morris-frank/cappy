package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/meeting/adapter/hostedcustody"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// The agent's reads of the corpus: serve's search and fetch as whoever
// tokenSource says this is, a shared reader's service account included, and
// the team vault as a read-only shallow checkout. What may be read is serve's
// to decide; --source only narrows what it answered.

type corpusHit struct {
	Source  string          `json:"source"`
	Title   string          `json:"title"`
	Locator string          `json:"locator"`
	Line    string          `json:"line"`
	Marks   json.RawMessage `json:"marks,omitempty"`
}

func newSearchCmd() *cobra.Command {
	var (
		in      string
		sources []string
		limit   int
		asJSON  bool
	)
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "document-search")
	cmd.Long = "Search what this identity may read on " + envCorpusURL + "'s serve, as " + envCorpusToken + "\n" +
		"or else the signed-in account or this VM's service account. One hit a line,\n" +
		"source, locator, line and title tab-separated; --json writes {query, hits}.\n" +
		"--in content leaves out who spoke, a meeting's turn labels, so a name finds\n" +
		"where it was said; --in meta searches titles, speakers and participants alone."
	cmd.Flags().StringVar(&in, "in", "all", "Search all of a document, its content or its meta(data)")
	cmd.Flags().StringSliceVar(&sources, "source", nil, "Keep only hits from this source kind; repeatable")
	cmd.Flags().IntVar(&limit, "limit", 20, "Write at most this many hits")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write one JSON object instead of lines")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !slices.Contains([]string{"all", "content", "meta"}, in) {
			return cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("--in is all, content or meta, not %q", in))
		}
		return corpusSearch(cmd.Context(), args[0], in, sources, limit, asJSON, cmd.OutOrStdout(), os.Getenv)
	}
	return cmd
}

// corpusSearch asks serve for query in in, which serve reads as the query
// line's in: term (corpusapp's searchIn), "all" sent as no term at all.
func corpusSearch(ctx context.Context, query, in string, sources []string, limit int, asJSON bool, out io.Writer, getenv func(string) string) error {
	corpus, err := readerCorpus(ctx, getenv)
	if err != nil {
		return err
	}
	var result struct {
		Hits []corpusHit `json:"hits"`
	}
	asked := query
	if in != "" && in != "all" {
		asked = "in:" + in + " " + query
	}
	if err := corpus.hosted.Read(ctx, corpusPrefix+"/search", url.Values{"query": {asked}}, &result); errors.Is(err, hostedcustody.ErrUnavailable) {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("search: %w", err))
	} else if err != nil {
		return fmt.Errorf("search: %w", err)
	}
	hits := []corpusHit{}
	for _, hit := range result.Hits {
		if len(hits) == limit {
			break
		}
		if len(sources) == 0 || slices.Contains(sources, hit.Source) {
			hits = append(hits, hit)
		}
	}
	if asJSON {
		return json.NewEncoder(out).Encode(map[string]any{"query": query, "hits": hits})
	}
	flat := strings.NewReplacer("\t", " ", "\n", " ", "\r", " ")
	for _, hit := range hits {
		cli.Writef(out, "%s\t%s\t%s\t%s\n", hit.Source, hit.Locator, flat.Replace(hit.Line), flat.Replace(hit.Title))
	}
	return nil
}

func newFetchCmd() *cobra.Command {
	var asJSON bool
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "document-read")
	cmd.Long = "Write the markdown of the document a search hit's locator names, as search\n" +
		"reads; --json writes the document object. One this identity may not read is\n" +
		"not found, exit 1."
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write the document as one JSON object")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return corpusFetch(cmd.Context(), args[0], asJSON, cmd.OutOrStdout(), os.Getenv)
	}
	return cmd
}

func corpusFetch(ctx context.Context, locator string, asJSON bool, out io.Writer, getenv func(string) string) error {
	corpus, err := readerCorpus(ctx, getenv)
	if err != nil {
		return err
	}
	var result struct {
		Document json.RawMessage `json:"document"`
	}
	err = corpus.hosted.Read(ctx, corpusPrefix+"/fetch", url.Values{"locator": {locator}}, &result)
	if errors.Is(err, objectstore.ErrNotFound) {
		return fmt.Errorf("fetch: no document this identity may read at %s", locator)
	}
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	if asJSON {
		cli.Writef(out, "%s\n", result.Document)
		return nil
	}
	var document struct {
		Markdown string `json:"markdown"`
	}
	if err := json.Unmarshal(result.Document, &document); err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	_, err = io.WriteString(out, document.Markdown)
	return err
}

func readerCorpus(ctx context.Context, getenv func(string) string) (corpusCustody, error) {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return corpusCustody{}, err
	}
	return corpusSource(ctx, cfg.Fetch, getenv)
}

func newVaultCloneCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "vault-clone")
	cmd.Long = "Clone the team vault from " + envVaultURL + " into dir, one commit deep, as\n" +
		"search reads. The token is handed to git in its environment, never written to\n" +
		"disk or argv; git 2.39 or later. Nothing is ever pushed."
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return vaultGit(cmd.Context(), os.Getenv, cmd.ErrOrStderr(), "", "clone", "--depth", "1", "--single-branch", "{url}", args[0])
	}
	return cmd
}

func newVaultPullCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "vault-pull")
	cmd.Long = "Bring a checkout vault clone made to the remote's head, one commit deep, or\n" +
		"clone one where dir holds none: a read-only copy, so any local change is discarded."
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx, getenv, stderr := cmd.Context(), os.Getenv, cmd.ErrOrStderr()
		if _, err := os.Stat(filepath.Join(args[0], ".git")); errors.Is(err, fs.ErrNotExist) {
			return vaultGit(ctx, getenv, stderr, "", "clone", "--depth", "1", "--single-branch", "{url}", args[0])
		}
		if err := vaultGit(ctx, getenv, stderr, args[0], "fetch", "--depth", "1", "{url}", "HEAD"); err != nil {
			return err
		}
		return vaultGit(ctx, getenv, stderr, args[0], "reset", "--quiet", "--hard", "FETCH_HEAD")
	}
	return cmd
}

// vaultGit runs git in dir ("" for here), "{url}" in args the vault's remote,
// with the bearer as http.extraHeader through GIT_CONFIG_*: git 2.31's, where
// a credential helper's bearer needs 2.46.
func vaultGit(ctx context.Context, getenv func(string) string, stderr io.Writer, dir string, args ...string) error {
	remote := strings.TrimSpace(getenv(envVaultURL))
	if remote == "" {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("vault: %s names no remote", envVaultURL))
	}
	tokens := newTokenSource(getenv, envVaultToken, gceAccount)
	token, err := tokens.token(ctx, remote)
	if err != nil {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("vault: %w", err))
	}
	for i, arg := range args {
		if arg == "{url}" {
			args[i] = tokens.hosted(remote)
		}
	}
	verb := args[0]
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	git := exec.CommandContext(ctx, "git", args...)
	git.Stdout, git.Stderr = stderr, stderr
	git.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Bearer "+token)
	if err := git.Run(); err != nil {
		return fmt.Errorf("vault: git %s: %w", verb, err)
	}
	return nil
}
