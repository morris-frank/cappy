// Package build compiles an upgrade candidate from a git ref in a local
// checkout. It is a subpackage rather than a sibling because depguard matches
// by import-path prefix and by nothing else: a rule that denies
// internal/platform/selfupdate denies this too, with no second entry, while a
// rule that needs to allow the install half and refuse this one can name the
// child.
//
// It is refused to every root but cappy-worker, and the reason is the one that
// makes it the sharpest half of the split: SourceBuilder shells to git and go,
// so a binary that links it can compile and stage arbitrary source as itself.
// A binary somebody downloaded has no checkout to build from and no business
// having one.
package build

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// DefaultRef is what a build with no ref of its own compiles.
//
// It is a remote-tracking ref and not a working tree on purpose. The shared
// checkout on a machine that runs agents is on whatever branch the last task
// left it — `/srv/agent/projects/cappy` was sitting on a feature branch when
// this was written — so "build the checkout" is a daemon that silently ships
// somebody's work in progress to itself. Naming the ref makes the answer to
// "what am I about to run" a fact rather than a coincidence.
const DefaultRef = "origin/main"

const (
	fetchTimeout = 60 * time.Second
	buildTimeout = 10 * time.Minute
)

// SourceBuilder compiles a candidate from a git ref in a local checkout.
//
// It shells out, which is an exception to reading git through go-git, and
// every call carries its gap here rather than in a document:
//
//   - `git fetch`, and the `rev-parse` that reads what it fetched, because
//     go-git cannot use a credential helper or read ~/.ssh/config — the gap
//     workloop's Origin names — so a fetch made in process fails where the
//     operator's own fetches succeed.
//   - `git archive` because the tree of a ref has to become files somewhere
//     that is not the checkout. go-git can walk a tree, but reproducing
//     archive's mode and symlink handling by hand is more code than this, and
//     the alternative it replaced — `git worktree add` — mutates the source
//     repository's administrative state for the duration of a build, which is
//     the same gap `agentrun`'s WorktreeCreator already carries once.
//   - `go build` because compiling is a program, not an API. There is no
//     second reading of that one.
//
// The extracted tree is a temporary directory outside the workspace: the
// workspace walk enumerates git repositories, and this deliberately is not one.
type SourceBuilder struct {
	// Dir is a checkout of cappy to read the ref out of. It is never
	// modified: nothing is fetched into its working tree and no worktree is
	// registered against it.
	Dir string
	// Ref is what to build. Empty means DefaultRef.
	Ref string
}

// Build extracts Ref into a temporary tree, compiles cmd/cappy-worker into dest, and
// returns the ref and the commit it resolved to — which is what a caller shows
// a human, because "origin/main" alone does not say when.
func (b SourceBuilder) Build(ctx context.Context, dest string) (string, error) {
	if b.Dir == "" {
		return "", errors.New("selfupdate: no cappy checkout to build from")
	}
	if _, err := os.Stat(filepath.Join(b.Dir, ".git")); err != nil {
		return "", fmt.Errorf("selfupdate: %s is not a git checkout: %w", b.Dir, err)
	}
	ref := b.Ref
	if ref == "" {
		ref = DefaultRef
	}

	// A fetch that fails is not a reason to refuse: the ref that is already
	// here is still a named ref, and the commit travels back with it so the
	// human sees what they got. Silence would be the problem, not staleness.
	fetchCtx, cancelFetch := context.WithTimeout(ctx, fetchTimeout)
	defer cancelFetch()
	if out, err := b.git(fetchCtx, "fetch", "--quiet", "origin"); err != nil {
		slog.WarnContext(ctx, "selfupdate: could not refresh the ref before building",
			"ref", ref, "err", err, "output", out)
	}

	commit, err := b.git(ctx, "rev-parse", "--short", ref)
	if err != nil {
		return "", fmt.Errorf("selfupdate: %s is not a ref in %s: %w", ref, b.Dir, err)
	}

	tree, err := os.MkdirTemp("", "cappy-build-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tree) }()

	if err := b.extract(ctx, ref, tree); err != nil {
		return "", err
	}
	if err := build(ctx, tree, dest); err != nil {
		return "", err
	}
	return ref + " " + commit, nil
}

// extract streams `git archive <ref>` straight into tree. In process, because
// tar(1) is not in every image cappy runs in and a build that depends on it
// fails at the least useful moment.
func (b SourceBuilder) extract(ctx context.Context, ref, tree string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", b.Dir, "archive", "--format=tar", ref)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}

	if err := untar(stdout, tree); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("selfupdate: extracting %s: %w", ref, err)
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("selfupdate: git archive %s: %w: %s", ref, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func untar(r io.Reader, dest string) error {
	archive := tar.NewReader(r)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		// git archive writes relative paths, but a tar reader is a place
		// where "../" costs a directory outside the destination and the
		// check is one line.
		target := filepath.Join(dest, filepath.Clean("/"+header.Name))
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			file, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(header.Mode).Perm())
			if err != nil {
				return err
			}
			if _, err := io.Copy(file, archive); err != nil { //nolint:gosec // the source is this repository's own tree, read from a local ref
				_ = file.Close()
				return err
			}
			if err := file.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(header.Linkname, target); err != nil {
				return err
			}
		}
	}
}

// build compiles cmd/cappy-worker out of tree into dest.
//
// Through mise when it is there, because mise owns the toolchain in this
// repository and the pinned Go is often the only one installed — the Fly image
// has no `go` on PATH at all, only mise's. Falling back to a bare `go` keeps a
// developer machine working where mise is not.
func build(ctx context.Context, tree, dest string) error {
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()

	args := []string{"build", "-trimpath", "-buildvcs=false", "-o", dest, "./cmd/cappy-worker"}
	name := "go"
	if _, err := exec.LookPath("mise"); err == nil {
		name, args = "mise", append([]string{"x", "--", "go"}, args...)
	}

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = tree
	// mise refuses an untrusted mise.toml, and a fresh temporary tree is
	// never trusted; this one is the ref's own bytes, trusted for this run.
	cmd.Env = append(os.Environ(), "MISE_TRUSTED_CONFIG_PATHS="+tree)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("selfupdate: %s %s: %w: %s", name, strings.Join(args, " "), err, lastLine(strings.TrimSpace(string(out))))
	}
	return nil
}

func (b SourceBuilder) git(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", b.Dir}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// lastLine is the tail of a failed command's output, which is where a
// toolchain puts the sentence a person can act on. A copy of the parent
// package's, four lines, rather than an exported helper that would exist only
// to be shared between two callers.
func lastLine(s string) string {
	lines := strings.Split(s, "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
