package adapter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-git/go-billy/v6/osfs"
	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/plumbing/client"
	githttp "github.com/go-git/go-git/v6/plumbing/transport/http"
	"github.com/go-git/go-git/v6/storage/filesystem"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// ownerSettings is Claude Code's auto permission mode; with none, claude -p
// refuses every edit and a launch ends asking.
const ownerSettings = `{"permissions":{"defaultMode":"auto"}}` + "\n"

// OwnerHome makes an owner's home folder on their first launch, 0700, with
// ownerSettings as its Claude settings where it has none; a home's own
// settings are left as they are.
func OwnerHome(home string) error {
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		return fmt.Errorf("agentrun: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(home, ".claude", "settings.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("agentrun: %w", err)
	}
	_, err = f.WriteString(ownerSettings)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("agentrun: %w", err)
	}
	return nil
}

// OwnerWorktree is where `cappy-worker agent launch` runs an agent as its owner:
// home/work/<branch>, 0700 under the owner's own 0700 home, holding a clone
// of h.Origin on a new branch, branch, cut from its default head; where no
// origin was handed, h.Repositories each cloned at its path, on its default
// branch and one commit deep: the members are the workspace's every
// repository, and full histories run to a gigabyte (terrikus' and platform's). A clone and not the worker's
// checkout, because the worker's home is not mounted in the agent container. An existing
// directory is refused, never reused (os.ErrExist): it is another launch's.
//
// Through go-git, so it is no shell-out: a clone and a branch are what go-git
// answers reliably. The token is spent over HTTPS alone, as GitHub's basic
// auth wants it.
func OwnerWorktree(ctx context.Context, home, branch string, h domain.Handoff) (string, error) {
	if branch == "" || strings.ContainsAny(branch, `/\`) || strings.HasPrefix(branch, ".") {
		return "", fmt.Errorf("agentrun: %q is not a branch an owner's launch can be cut on", branch)
	}
	work := filepath.Join(home, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		return "", fmt.Errorf("agentrun: %w", err)
	}
	dir := filepath.Join(work, branch)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("agentrun: %w", err)
	}
	if h.Origin != "" {
		return dir, cloneOnBranch(ctx, dir, branch, h)
	}
	for _, r := range h.Repositories {
		if !filepath.IsLocal(r.Path) {
			return "", fmt.Errorf("agentrun: %q is not a path under the work directory", r.Path)
		}
		if _, err := clone(ctx, filepath.Join(dir, r.Path), h.GitHubToken, &git.CloneOptions{URL: r.Origin, Depth: 1}); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// cloneOnBranch clones h.Origin into dir and checks out branch, new, at its
// default head.
func cloneOnBranch(ctx context.Context, dir, branch string, h domain.Handoff) error {
	repo, err := clone(ctx, dir, h.GitHubToken, &git.CloneOptions{URL: h.Origin})
	if err != nil {
		return err
	}
	head, err := repo.Head()
	if err != nil {
		return fmt.Errorf("agentrun: %s has no head to branch from: %w", h.Origin, err)
	}
	wt, err := repo.Worktree()
	if err == nil {
		err = wt.Checkout(&git.CheckoutOptions{Branch: plumbing.NewBranchReferenceName(branch), Hash: head.Hash(), Create: true})
	}
	if err != nil {
		return fmt.Errorf("agentrun: branch %s: %w", branch, err)
	}
	return nil
}

func clone(ctx context.Context, into, token string, opts *git.CloneOptions) (*git.Repository, error) {
	if strings.HasPrefix(opts.URL, "https://") && token != "" {
		opts.ClientOptions = []client.Option{client.WithHTTPAuth(&githttp.BasicAuth{Username: "x-access-token", Password: token})}
	}
	// Not PlainClone: it stats into from /, and the worker's home above
	// this one is searchable to this user but not readable.
	gitDir := filepath.Join(into, git.GitDirName)
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		return nil, fmt.Errorf("agentrun: %w", err)
	}
	storage := filesystem.NewStorage(osfs.New(gitDir), cache.NewObjectLRUDefault())
	repo, err := git.CloneContext(ctx, storage, osfs.New(into), opts)
	if err != nil {
		return nil, fmt.Errorf("agentrun: clone %s: %w", opts.URL, err)
	}
	return repo, nil
}

// OwnerEnv is the agent's environment additions in an owner's launch: the
// subscription's, then the token as gh reads it and as git pushes with it,
// through a credential helper that reads it back from that environment, so it
// is written to no file. The launch's mark is added here, the worker's
// environment, where ExecStarter set it, staying outside the agent container.
func OwnerEnv(h domain.Handoff) []string {
	env := append(slices.Clone(h.Env), domain.LaunchEnv+"=1")
	if h.GitHubToken == "" {
		return env
	}
	return append(env, "GH_TOKEN="+h.GitHubToken,
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=credential.https://github.com.helper",
		`GIT_CONFIG_VALUE_0=!f() { test "$1" = get && printf 'username=x-access-token\npassword=%s\n' "$GH_TOKEN"; }; f`,
	)
}
