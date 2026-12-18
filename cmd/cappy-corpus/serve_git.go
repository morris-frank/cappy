package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/entra"
	"github.com/morris-frank/cappy/internal/platform/iap"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
	"github.com/morris-frank/cappy/internal/teamvault/adapter/gitremote"
)

const (
	// envVaultDeployKey is the team vault's write deploy key, a private key
	// the hosted service reads from Secret Manager: serve's one credential,
	// and the only GitHub credential the team vault has.
	envVaultDeployKey = "CAPPY_VAULT_DEPLOY_KEY"
	// envVaultRepository is the repository the key writes, owner/name.git.
	envVaultRepository = "CAPPY_VAULT_REPOSITORY"
	// vaultPath is where serve answers it: `git clone https://<serve>/vault.git`.
	vaultPath = "/vault.git"
	// vaultLFSPath is Git LFS's API under it, vaultLFSPrefix where its
	// objects are kept in the data root, under mario/ where serve may create
	// and never replace.
	vaultLFSPath   = "/info/lfs"
	vaultLFSPrefix = "teamvault/lfs/"
	// vaultEntraPrefix is the gateway's ungated path cappy's git reaches
	// the vault by (the gateway stack's routes).
	vaultEntraPrefix = "/entra"
)

// vaultRemote is the team vault's git remote, or nil where serve offers
// none. A fifth kind of request cappy answers, on serve's listener rather
// than a listener of its own because its argument is the corpus's: teammates
// with no GitHub seat reaching the team's notes, gated by the same assertion.
// So it exists only behind IAP, and a key stated without it is exit 2.
// reader is [serve] vault_reader, the one service account that may fetch.
//
// Beside it, where data can sign URLs (the bucket), Git LFS's API: the vault's
// recordings, kept under vaultLFSPrefix rather than in GitHub's LFS, git-lfs
// finding it at the remote's /info/lfs by default.
func vaultRemote(identified bool, upstream gitremote.Upstream, reader string, data objectstore.Store) (http.Handler, error) {
	key := strings.TrimSpace(os.Getenv(envVaultDeployKey))
	if !identified {
		if key != "" {
			return nil, cli.NewExitError(exitInvalidInvocation, fmt.Errorf(
				"%s is set and %s is not: the team vault is never served to a caller nobody verified", envVaultDeployKey, envIAPWorkforcePool))
		}
		return nil, nil
	}
	if upstream == nil {
		if key == "" {
			return nil, nil
		}
		repo := os.Getenv(envVaultRepository)
		if repo == "" {
			return nil, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%s is set and %s is not", envVaultDeployKey, envVaultRepository))
		}
		github, err := gitremote.GitHub(repo, []byte(key+"\n"))
		if err != nil {
			return nil, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%s: %w", envVaultDeployKey, err))
		}
		upstream = github
	}
	caller := func(r *http.Request) (string, bool) { return corpusapp.ReaderFrom(r.Context()) }
	proxy := gitremote.New(upstream, caller, slog.Default())
	var lfs http.Handler
	if objects, ok := data.(gitremote.LFSObjects); ok {
		lfs = http.StripPrefix(vaultLFSPath, gitremote.NewLFS(objects, vaultLFSPrefix, caller, vaultLFSVerifyURL, slog.Default()))
	}
	reader = strings.ToLower(strings.TrimSpace(reader))
	return http.StripPrefix(vaultPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if lfs != nil && strings.HasPrefix(r.URL.Path, vaultLFSPath+"/") {
			lfs.ServeHTTP(w, r)
			return
		}
		if caller, _ := corpusapp.ReaderFrom(r.Context()); reader != "" && caller == reader && vaultService(r, "") != "git-upload-pack" {
			// git prints a text/plain refusal as remote: lines.
			http.Error(w, reader+" fetches only: a push to the team vault is a teammate's", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	})), nil
}

// vaultLFSVerifyURL is where git-lfs reaches verify, by the address it
// called: the gateway's /entra/ twin cuts its prefix and marks the request.
func vaultLFSVerifyURL(r *http.Request) string {
	prefix := ""
	if r.Header.Get(entra.RouteHeader) != "" {
		prefix = vaultEntraPrefix
	}
	return "https://" + r.Host + prefix + vaultPath + vaultLFSPath + "/verify"
}

// vaultService is which git service r, under prefix, is one of the two
// requests of — "git-upload-pack" (a fetch) or "git-receive-pack" (a push) —
// or "", matched exactly so no dot-segment reaches another route.
func vaultService(r *http.Request, prefix string) string {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/info/refs":
		if service := r.URL.Query().Get("service"); service == "git-upload-pack" || service == "git-receive-pack" {
			return service
		}
	case r.Method == http.MethodPost && (r.URL.Path == prefix+"/git-upload-pack" || r.URL.Path == prefix+"/git-receive-pack"):
		return strings.TrimPrefix(r.URL.Path, prefix+"/")
	}
	return ""
}

// vaultReaderIdentifier is IAP's verifier, admitting beside the workforce
// pool the one service account [serve] vault_reader names, on the vault's
// git routes alone: its fetch, and its push so that one is refused in words
// rather than 401. Every other route verifies only an employee.
type vaultReaderIdentifier struct {
	verifier *iap.Verifier
	account  string
}

func (v vaultReaderIdentifier) Identify(r *http.Request) (string, error) {
	reader, err := v.verifier.Identify(r)
	if err == nil || vaultService(r, vaultPath) == "" {
		return reader, err
	}
	return v.verifier.IdentifyAccount(r, v.account)
}
