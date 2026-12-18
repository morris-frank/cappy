// Package gitdir resolves the one piece of git-repository-layout knowledge
// two independent workspace packages both need: the shared ".git" directory a
// path's checkout actually reads from. An ordinary checkout's ".git" is that
// directory; a linked worktree's ".git" is a file pointing at a private
// directory under the main checkout's ".git/worktrees/", which itself names
// the shared directory in a "commondir" file. Resolving that indirection here
// once means a repository can be identified, and its worktrees enumerated,
// the same way regardless of which one of its worktrees was handed a path.
package gitdir

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CommonDir resolves path's shared .git directory: itself for an ordinary
// checkout, or the main checkout's .git for a linked worktree. Two properties
// hold regardless of which worktree path was passed in: the parent of the
// result is always the main checkout's path, and a "worktrees" subdirectory
// underneath it always lists every worktree linked to the repository.
func CommonDir(path string) (string, error) {
	private, err := Dir(path)
	if err != nil {
		return "", err
	}
	if private == filepath.Join(path, ".git") {
		return private, nil
	}

	common, err := readPointer(filepath.Join(private, "commondir"), "")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// No commondir file: the private directory is its own root, as
			// when a worktree is pointed straight at a bare repository.
			return filepath.Clean(private), nil
		}
		return "", err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(private, common)
	}
	return filepath.Clean(common), nil
}

// Dir resolves path's own git directory, where its HEAD and index are: the
// ".git" directory of an ordinary checkout, or the private directory a
// linked worktree's ".git" file points at.
func Dir(path string) (string, error) {
	dotGit := filepath.Join(path, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", fmt.Errorf("gitdir: stat %s: %w", dotGit, err)
	}
	if info.IsDir() {
		return dotGit, nil
	}
	private, err := readPointer(dotGit, "gitdir: ")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(private) {
		private = filepath.Join(path, private)
	}
	return filepath.Clean(private), nil
}

// readPointer reads a one-line indirection file — a ".git" file's "gitdir: "
// line, or a "commondir" file's bare path — and returns the target it names.
func readPointer(path, prefix string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("gitdir: read %s: %w", path, err)
	}
	line := strings.TrimSpace(string(raw))
	if prefix == "" {
		return line, nil
	}
	target, ok := strings.CutPrefix(line, prefix)
	if !ok {
		return "", fmt.Errorf("gitdir: %s: missing %q prefix", path, prefix)
	}
	return strings.TrimSpace(target), nil
}
