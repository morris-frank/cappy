package domain

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// DenyFile is the operator's list of repositories the loop may read and never
// launch in, at the workspace root beside the loop's own files. One path per
// line relative to that root; `#` starts a comment and a blank line is
// nothing.
//
// It is a denylist and not an allowlist, by the operator's decision of
// 2026-09-23: every repository the workspace walk finds is launchable unless
// named here, and no file inside a repository — an AGENTS.md or otherwise —
// is asked for. What it cannot be is absent: a list that could not be read is
// a refusal, never an empty list, because an empty list launches everywhere.
const DenyFile = "LOOP-DENY.md"

// AllRepositories is the one target that is not a path: every launchable
// repository, which is every one the walk found minus the denied.
const AllRepositories = "*"

// ErrDenied is a launch the denylist refuses.
var ErrDenied = errors.New("denied by " + DenyFile)

// Denylist is the parsed file. Its zero value denies nothing, and only
// ParseDenylist should make one: a caller holding a zero value because a read
// failed is exactly the empty list the file must never be read as.
type Denylist struct{ repos []string }

// ParseDenylist reads the file's text. A line that is not a clean path under
// the root is refused rather than skipped, because a skipped line is a
// repository the operator denied and the loop launches in anyway.
func ParseDenylist(text string) (Denylist, error) {
	var d Denylist
	for n, line := range strings.Split(text, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		clean := path.Clean(line)
		if path.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "*") {
			return Denylist{}, fmt.Errorf("workloop: %s line %d: %q is not a repository path relative to the workspace root", DenyFile, n+1, line)
		}
		d.repos = append(d.repos, clean)
	}
	return d, nil
}

// Refusal answers nil for a launchable repository and ErrDenied, naming the
// line that denies it, for one that is not. repo is a slash path relative to
// the workspace root; anything inside a denied repository — a worktree under
// it, a subdirectory — is denied with it.
func (d Denylist) Refusal(repo string) error {
	repo = path.Clean(repo)
	for _, denied := range d.repos {
		if repo == denied || strings.HasPrefix(repo, denied+"/") {
			return fmt.Errorf("workloop: %s: %w (%s)", repo, ErrDenied, denied)
		}
	}
	return nil
}

// Expand resolves a target against the repositories the workspace walk found.
// AllRepositories is the launchable set only, so a denied repository is never
// reached through `*`; a named repository is itself, or refused with the
// reason.
func (d Denylist) Expand(target string, discovered []string) ([]string, error) {
	if target != AllRepositories {
		if err := d.Refusal(target); err != nil {
			return nil, err
		}
		return []string{path.Clean(target)}, nil
	}
	var launchable []string
	for _, repo := range discovered {
		if d.Refusal(repo) == nil {
			launchable = append(launchable, repo)
		}
	}
	return launchable, nil
}
