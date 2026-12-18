// Package worktreestatus counts the paths in a working tree that differ from
// HEAD, in process with go-git, so the board needs no git binary — which macOS
// does not ship until the Command Line Tools are installed.
//
// go-git v6.0.0-alpha.5's status is not git's, and three gaps were measured
// against `git status` over 32 real repositories on 2026-10-03:
//
//   - It reads core.excludesfile only when set, never the XDG default
//     ~/.config/git/ignore. Not bridged: nobody installing cappy relies on
//     the default, and the operator now sets the option.
//   - Its status never reads .git/info/exclude. Bridged here, because Claude
//     Code writes its own rules there on every machine it runs on.
//   - It never applies core.ignorecase. Not bridged: the one repository it hit
//     was ignoring a directory by accident (`Icon?` folding onto `icons/`),
//     and TestCount_DoesNotFoldCaseInIgnoreRules says when go-git catches up.
//
// The extra rules are appended after the repository's own, so a global or
// info/exclude rule outranks a .gitignore negation, which git ranks the other
// way. Rare enough to leave.
//
// The rejected alternative was `git status --porcelain`, the one shell-out
// to git cappy had: correct on all three, and the whole of the board's
// dependency on a git binary.
package worktreestatus

import (
	"bufio"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/go-git/go-billy/v6/osfs"
	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing/format/gitignore"
	"github.com/go-git/go-git/v6/storage/filesystem"
)

// DefaultTimeout bounds a single status call. A working tree slow enough to
// exceed it is one the board should report as unmeasured rather than block on:
// the dashboard repaints on a timer and cannot wait for a stalled network
// filesystem.
const DefaultTimeout = 5 * time.Second

// Counter measures working trees with go-git.
type Counter struct {
	timeout time.Duration
}

func New() Counter {
	return Counter{timeout: DefaultTimeout}
}

// Count reports how many paths in the working tree at path differ from HEAD,
// staged or not, plus untracked files. Unlike `git status`, an untracked
// directory counts each file in it rather than once.
//
// go-git's status takes no context, so a walk that outlives the timeout is
// abandoned rather than stopped: the board gets its answer, and the walk ends
// on its own.
func (c Counter) Count(ctx context.Context, path string) (int, error) {
	return bounded(ctx, c.timeout, "status", path, func() (int, error) { return count(path) })
}

// bounded runs read for at most timeout, abandoning a walk that outlives it.
func bounded[T any](ctx context.Context, timeout time.Duration, what, path string, read func() (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := read()
		done <- result{value, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		var zero T
		return zero, fmt.Errorf("worktreestatus: %s in %s: %w", what, path, ctx.Err())
	}
}

func count(path string) (int, error) {
	repo, err := git.PlainOpen(path)
	if err != nil {
		return 0, fmt.Errorf("worktreestatus: open %s: %w", path, err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		return 0, fmt.Errorf("worktreestatus: worktree %s: %w", path, err)
	}
	wt.Excludes = append(wt.Excludes, excludes(repo)...)
	status, err := wt.Status()
	if err != nil {
		return 0, fmt.Errorf("worktreestatus: status in %s: %w", path, err)
	}
	n := 0
	for _, s := range status {
		if s.Staging != git.Unmodified || s.Worktree != git.Unmodified {
			n++
		}
	}
	return n, nil
}

// excludes is what go-git's status leaves to its caller: the system and
// global excludes files, then info/exclude. An unreadable one is no rules, as
// it is to git.
func excludes(repo *git.Repository) []gitignore.Pattern {
	root := osfs.New("/")
	system, _ := gitignore.LoadSystemPatterns(root)
	global, _ := gitignore.LoadGlobalPatterns(root)
	return append(append(system, global...), infoExclude(repo)...)
}

func infoExclude(repo *git.Repository) []gitignore.Pattern {
	storage, ok := repo.Storer.(*filesystem.Storage)
	if !ok {
		return nil
	}
	f, err := storage.Filesystem().Open("info/exclude")
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var ps []gitignore.Pattern
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "#") && strings.TrimSpace(line) != "" {
			ps = append(ps, gitignore.ParsePattern(line, nil))
		}
	}
	return ps
}

// WithoutGitEnv returns env with every GIT_* variable removed.
//
// git reads GIT_DIR, GIT_WORK_TREE and GIT_INDEX_FILE from the environment and
// they win over -C, so a fixture built from inside a git hook — where git sets
// exactly those — lands in the hook's repository. Count reads none of them;
// this exists for the tests that build fixture repositories with git.
func WithoutGitEnv(env []string) []string {
	clean := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_") {
			continue
		}
		clean = append(clean, kv)
	}
	return clean
}
