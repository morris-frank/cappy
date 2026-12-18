package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	agentrunadapter "github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/spf13/cobra"
)

// envSecretsProject names the project whose Secret Manager holds the hosted
// worker's keys: the worker container's deploy.env sets it, and the loop's
// passes, run in that container, inherit it.
const envSecretsProject = "CAPPY_SECRETS_PROJECT"

// The worker's GitHub App: its private key (PEM), its client ID, which GitHub
// takes as the JWT's issuer, and the GitHub App installation's id.
const (
	envGitHubAppKey          = "CAPPY_GITHUB_APP_KEY"
	envGitHubAppClientID     = "CAPPY_GITHUB_APP_CLIENT_ID"
	envGitHubAppInstallation = "CAPPY_GITHUB_APP_INSTALLATION_ID"
)

// envGitHubWebhookSecret is the shared secret every GitHub webhook delivery
// is signed with (surfaceapi's GitHubWebhookPath), the one key here no
// outbound call spends: it verifies what arrives. Unset, every delivery is
// refused.
const envGitHubWebhookSecret = "CAPPY_GITHUB_WEBHOOK_SECRET"

// workerSecrets is each key the worker reads and the secret holding it, ids
// the infrastructure repository grants the worker VM's service account.
var workerSecrets = map[string]string{
	"ASSEMBLYAI_API_KEY":       "mario-worker-assemblyai-api-key",
	envGitHubAppKey:            "mario-worker-github-app-key",
	envGitHubAppClientID:       "mario-worker-github-app-client-id",
	envGitHubAppInstallation:   "mario-worker-github-app-installation-id",
	envGitHubWebhookSecret:     "mario-worker-github-webhook-secret",
	"CAPPY_LINEAR_API_KEY":     "mario-worker-linear-api-key",
	"CAPPY_OPENROUTER_API_KEY": "mario-worker-openrouter-api-key",
	envSlackBotToken:           "mario-worker-slack-bot-token",
	envSlackAppToken:           "mario-worker-slack-app-token",
}

// fetchWorkerSecrets fills the worker's unset keys from Secret Manager before
// any command runs, by the VM's own identity, and only on GCE with a project
// named: anywhere else it asks nothing. A key it cannot read stays unset, and
// the capability needing it says so as it would have without this.
func fetchWorkerSecrets(ctx context.Context, metadata string, store func(project string) secrets.Store) {
	project := os.Getenv(envSecretsProject)
	if project == "" || !secrets.OnGCE(ctx, metadata) {
		return
	}
	if err := secrets.FillEnv(ctx, store(project), workerSecrets); err != nil {
		slog.WarnContext(ctx, "secrets: a worker key was not read from Secret Manager", "project", project, "err", err)
	}
}

// secretManager is the worker's Secret Manager in project, reached by the
// VM's own identity.
func secretManager(project string) *secrets.SecretManager {
	return secrets.NewSecretManager(project, gcs.NewMetadataTokens())
}

// namedSecretManager is secretManager in the project getenv names, nil where
// it names none.
func namedSecretManager(getenv func(string) string) *secrets.SecretManager {
	project := strings.TrimSpace(getenv(envSecretsProject))
	if project == "" {
		return nil
	}
	return secretManager(project)
}

// claudeTokenStore keeps a person's Claude token in the same Secret Manager,
// by the same identity, and only cappy-worker links the writer: a model key is
// cappy-worker's, so neither cappy-corpus nor cappy wires it. The API's
// account-token rows reach it; with no project named the worker keeps none.
func claudeTokenStore(getenv func(string) string) agentrun.ClaudeTokenStore {
	if store := namedSecretManager(getenv); store != nil {
		return store
	}
	return nil
}

// ownerTokens is every person's stored Claude token as the rotation reads it,
// each spending only on its owner's attributed launches from a config
// directory of its own under the data root; nil where the worker keeps none.
func ownerTokens(getenv func(string) string) agentrun.OwnerTokens {
	store := namedSecretManager(getenv)
	root, err := datadir.Path("claude-owners")
	if store == nil || err != nil {
		return nil
	}
	return agentrunadapter.StoredClaudeTokens{Store: store, Root: root}
}

// exportGitHubToken hands the worker's GitHub credential to what it launches
// as itself; an owner's launch carries its own (agentrun's OwnerEnv), and a
// GH_TOKEN already set wins. With the GitHub App, whose installation tokens
// live an hour while a lane runs longer, gh is the shim githubShim writes, and
// the worker's git asks gh (`gh auth git-credential`, terraform's core/worker
// startup), so both mint on demand. Rejected: exporting one minted token as
// GH_TOKEN, dead an hour into every lane; and a timer rewriting a token file
// gh and git read, as core/claude-runner does: a second process to keep alive.
func exportGitHubToken() {
	if os.Getenv("GH_TOKEN") != "" {
		return
	}
	if githubApp() != nil {
		githubShim()
		return
	}
	if token := os.Getenv("CAPPY_GITHUB_TOKEN"); token != "" {
		_ = os.Setenv("GH_TOKEN", token)
	}
}

// githubApp is the worker's GitHub App, nil unless all three of its keys are
// set; its tokens are cached in the data root, owner-only.
func githubApp() *secrets.GitHubApp {
	key, id, installation := os.Getenv(envGitHubAppKey), os.Getenv(envGitHubAppClientID), os.Getenv(envGitHubAppInstallation)
	if key == "" || id == "" || installation == "" {
		return nil
	}
	app := &secrets.GitHubApp{ClientID: id, Installation: installation, Key: []byte(key)}
	if cache, err := datadir.Path("github-app-token.json"); err == nil {
		app.Cache = cache
	}
	return app
}

// newGitHubTokenCmd is `cappy-worker github token`, what the shim runs: a token of
// the worker's App on stdout, exit 4 where none is configured.
func newGitHubTokenCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "github-token")
	cmd.Annotations = map[string]string{cli.AnnotationBanner: cli.BannerNone}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		app := githubApp()
		if app == nil {
			return cli.NewExitError(exitDependencyUnavailable, errors.New("no GitHub App: set "+envGitHubAppKey+", "+envGitHubAppClientID+" and "+envGitHubAppInstallation))
		}
		token, err := app.Token(cmd.Context())
		if err != nil {
			return cli.NewExitError(exitDependencyUnavailable, err)
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), token)
		return err
	}
	return cmd
}

// githubShim puts a gh first on PATH that runs the real one with the token
// `cappy-worker github token` hands it, unless a parent cappy-worker already did.
// Where there is no gh, or no shim can be written, PATH is left as it was.
func githubShim() {
	dir, err := datadir.Path("github-shim")
	path := os.Getenv("PATH")
	if err != nil || strings.HasPrefix(path, dir+string(os.PathListSeparator)) {
		return
	}
	gh, err := ghOutside(dir, path)
	if err != nil {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	script := "#!/bin/sh\nGH_TOKEN=$(" + shellQuote(self) + " github token) || exit 4\nexport GH_TOKEN\nexec " + shellQuote(gh) + ` "$@"` + "\n"
	shim := filepath.Join(dir, "gh")
	if held, err := os.ReadFile(shim); err != nil || string(held) != script {
		if os.MkdirAll(dir, 0o700) != nil || atomicfile.Replace(shim, []byte(script), 0o700) != nil {
			return
		}
	}
	_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+path)
}

// ghOutside is the first gh on path outside dir, the shim's own directory: a
// PATH carrying dir anywhere but first would otherwise find the shim, and a
// shim exec'ing itself runs forever.
func ghOutside(dir, path string) (string, error) {
	for _, entry := range filepath.SplitList(path) {
		if entry == "" || filepath.Clean(entry) == filepath.Clean(dir) {
			continue
		}
		candidate := filepath.Join(entry, "gh")
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}
