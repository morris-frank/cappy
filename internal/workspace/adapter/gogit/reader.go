package gogit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"

	"github.com/morris-frank/cappy/internal/platform/gitdir"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// ActivityDays is how far back the per-repository commit histogram reaches.
// Two weeks is the window the board's sparkline is drawn over, and it is short
// enough that the walk stays bounded on a repository with years of history.
const ActivityDays = 14

// Reader answers the board's question about one repository: every local
// branch, where each is checked out, how far each has diverged from its
// upstream, which are already contained in the default branch, and what the
// last fortnight of commits looks like.
//
// It reports no working-tree dirtiness. That one fact is measured separately —
// see internal/workspace/adapter/worktreestatus for why go-git cannot answer it.
type Reader struct{}

func NewReader() Reader { return Reader{} }

// Read opens the repository at path and reports it. Only a repository that
// cannot be opened at all is an error; a repository whose individual facts are
// unreadable degrades to the zero value for those facts, because a board that
// drops a whole repository over one unreadable ref is worse than one that
// shows it with a gap.
func (Reader) Read(ctx context.Context, path string) (domain.Repo, error) {
	if err := ctx.Err(); err != nil {
		return domain.Repo{}, err
	}

	repo, err := git.PlainOpen(path)
	if err != nil {
		return domain.Repo{}, fmt.Errorf("gogit: open %s: %w", path, err)
	}

	out := domain.Repo{
		Path:          path,
		Remote:        remoteOf(repo),
		DefaultBranch: defaultBranchOf(repo),
	}

	worktrees := worktreesOf(path)

	// Resolved once and reused: containment is asked of every branch, and
	// resolving the default branch per branch would reopen the same ref
	// dozens of times in a repository with many branches.
	defaultHash := branchHash(repo, out.DefaultBranch)

	iter, err := repo.Branches()
	if err != nil {
		return domain.Repo{}, fmt.Errorf("gogit: list branches for %s: %w", path, err)
	}
	var tips []plumbing.Hash
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		tips = append(tips, ref.Hash())
		out.Branches = append(out.Branches, readBranch(repo, ref, out.DefaultBranch, defaultHash, worktrees))
		return nil
	})
	if err != nil {
		return domain.Repo{}, fmt.Errorf("gogit: list branches for %s: %w", path, err)
	}

	// A detached worktree — a `git worktree add` at a bare commit, or a
	// rebase in progress — has no branch ref of its own, so the loop above
	// never produced a row for it. Left out, its uncommitted work would be
	// invisible on the board, which is the one thing the board must never do.
	out.Branches = append(out.Branches, detachedBranches(worktrees)...)

	out.Activity = readActivity(repo, out.Branches, tips)

	return out, nil
}

// readBranch assembles one branch's facts. Every step degrades to a zero value
// rather than failing: a branch whose tip object is missing is still a branch
// the operator has, and still worth a row.
func readBranch(
	repo *git.Repository,
	ref *plumbing.Reference,
	defaultBranch string,
	defaultHash plumbing.Hash,
	worktrees map[string]*domain.Worktree,
) domain.Branch {
	name := ref.Name().Short()

	branch := domain.Branch{
		Name:      name,
		IsDefault: name == defaultBranch,
		Worktree:  worktrees[name],
	}

	if commit, err := repo.CommitObject(ref.Hash()); err == nil {
		branch.Head = domain.Commit{Subject: subjectOf(commit), At: commit.Committer.When}
	}

	branch.Upstream = upstreamOf(repo, ref)

	if !branch.IsDefault && !defaultHash.IsZero() {
		branch.Merged = contains(repo, defaultHash, ref.Hash())
	}

	return branch
}

// subjectOf is a commit message's first line, which is all a row has space for.
func subjectOf(commit *object.Commit) string {
	subject, _, _ := strings.Cut(commit.Message, "\n")
	return strings.TrimSpace(subject)
}

// upstreamOf reports how ref compares to its configured upstream, or nil when
// none is configured. An upstream that is configured but whose remote-tracking
// ref no longer resolves is reported as Gone rather than as nil: "never had
// one" and "the remote deleted it" call for opposite responses from the
// operator, and collapsing them would hide every merged-and-deleted branch.
func upstreamOf(repo *git.Repository, ref *plumbing.Reference) *domain.Upstream {
	cfg, err := repo.Config()
	if err != nil {
		return nil
	}

	branchCfg, ok := cfg.Branches[ref.Name().Short()]
	if !ok || branchCfg.Remote == "" || branchCfg.Merge == "" {
		return nil
	}

	remoteRef := plumbing.NewRemoteReferenceName(branchCfg.Remote, branchCfg.Merge.Short())
	upstream := &domain.Upstream{Ref: remoteRef.Short()}

	target, err := repo.Reference(remoteRef, true)
	if err != nil {
		upstream.Gone = true
		return upstream
	}

	upstream.Ahead, upstream.Behind = divergence(repo, ref.Hash(), target.Hash())
	return upstream
}

// divergence counts how many commits each side has that the other does not,
// the way `git rev-list --left-right --count a...b` does.
//
// It walks out from the merge base rather than building each side's full
// ancestry, which walks the entire history twice *per branch*; on a repository
// with years of commits and twenty branches the board would spend seconds
// there. Counting from the merge base is bounded by how far the two refs have
// actually diverged, which is almost always a handful of commits.
func divergence(repo *git.Repository, local, remote plumbing.Hash) (ahead, behind int) {
	if local == remote {
		return 0, 0
	}
	localCommit, err := repo.CommitObject(local)
	if err != nil {
		return 0, 0
	}
	remoteCommit, err := repo.CommitObject(remote)
	if err != nil {
		return 0, 0
	}

	bases, err := localCommit.MergeBase(remoteCommit)
	if err != nil || len(bases) == 0 {
		return 0, 0
	}

	stop := make(map[plumbing.Hash]struct{}, len(bases))
	for _, base := range bases {
		stop[base.Hash] = struct{}{}
	}

	return countUntil(repo, local, stop), countUntil(repo, remote, stop)
}

// countUntil counts commits reachable from start without passing through any
// hash in stop.
func countUntil(repo *git.Repository, start plumbing.Hash, stop map[plumbing.Hash]struct{}) int {
	seen := map[plumbing.Hash]struct{}{}
	queue := []plumbing.Hash{start}
	count := 0

	for len(queue) > 0 {
		hash := queue[len(queue)-1]
		queue = queue[:len(queue)-1]

		if _, done := stop[hash]; done {
			continue
		}
		if _, ok := seen[hash]; ok {
			continue
		}
		seen[hash] = struct{}{}
		count++

		commit, err := repo.CommitObject(hash)
		if err != nil {
			continue
		}
		queue = append(queue, commit.ParentHashes...)
	}

	return count
}

// contains reports whether candidate is an ancestor of, or equal to, tip —
// i.e. whether the branch's work is already in the default branch.
func contains(repo *git.Repository, tip, candidate plumbing.Hash) bool {
	if tip == candidate {
		return true
	}
	tipCommit, err := repo.CommitObject(tip)
	if err != nil {
		return false
	}
	candidateCommit, err := repo.CommitObject(candidate)
	if err != nil {
		return false
	}
	ok, err := candidateCommit.IsAncestor(tipCommit)
	return err == nil && ok
}

// branchHash resolves a local branch name to its tip, or the zero hash when
// the branch does not exist. A zero hash is what stops every branch being
// reported merged in a repository whose default branch could not be named.
func branchHash(repo *git.Repository, name string) plumbing.Hash {
	if name == "" {
		return plumbing.ZeroHash
	}
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(name), true)
	if err != nil {
		return plumbing.ZeroHash
	}
	return ref.Hash()
}

// defaultBranchOf names the branch other branches are measured against.
//
// origin/HEAD is asked first because it is what the remote actually says, then
// the conventional names, and only then the checked-out branch. The fallbacks
// matter: a clone made with --single-branch has no origin/HEAD, and guessing
// wrong here would report every branch in the repository as merged.
func defaultBranchOf(repo *git.Repository) string {
	if ref, err := repo.Reference(plumbing.NewRemoteHEADReferenceName(git.DefaultRemoteName), false); err == nil {
		if name := strings.TrimPrefix(ref.Target().Short(), git.DefaultRemoteName+"/"); name != "" {
			return name
		}
	}

	for _, name := range []string{"main", "master", "trunk"} {
		if _, err := repo.Reference(plumbing.NewBranchReferenceName(name), false); err == nil {
			return name
		}
	}

	if head, err := repo.Head(); err == nil && head.Name().IsBranch() {
		return head.Name().Short()
	}
	return ""
}

// remoteOf parses origin's URL into a GitHub owner and repository name, or nil
// when there is no origin or its URL is not a GitHub coordinate cappy can use.
func remoteOf(repo *git.Repository) *domain.Remote {
	remote, err := repo.Remote(git.DefaultRemoteName)
	if err != nil || len(remote.Config().URLs) == 0 {
		return nil
	}
	return parseRemoteURL(remote.Config().URLs[0])
}

// Origin is the GitHub coordinate origin's URL names for the checkout at path,
// or nil where it names none cappy can use — remoteOf for a caller holding a
// path rather than an open repository.
func Origin(path string) *domain.Remote {
	repo, err := git.PlainOpen(path)
	if err != nil {
		return nil
	}
	return remoteOf(repo)
}

// parseRemoteURL handles the two forms git remotes actually take —
// "git@host:owner/name.git" and "https://host/owner/name.git" — and returns
// nil for anything else rather than guessing.
func parseRemoteURL(raw string) *domain.Remote {
	raw = strings.TrimSuffix(strings.TrimSpace(raw), ".git")
	if raw == "" {
		return nil
	}

	path := raw
	if _, after, found := strings.Cut(raw, "://"); found {
		// https://host/owner/name — drop the scheme, then the host.
		_, path, found = strings.Cut(after, "/")
		if !found {
			return nil
		}
	} else if _, after, found := strings.Cut(raw, ":"); found {
		// git@host:owner/name
		path = after
	}

	path = strings.Trim(path, "/")
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return nil
	}

	// The last two segments are owner/name for every host layout cappy meets.
	owner, name := parts[len(parts)-2], parts[len(parts)-1]
	if owner == "" || name == "" {
		return nil
	}
	return &domain.Remote{Owner: owner, Name: name}
}

// worktreesOf maps branch name to the working tree it is checked out in.
//
// It resolves the repository's shared .git directory itself, via
// gitdir.CommonDir, rather than assuming path is the main checkout — reading
// straight from path/.git/worktrees/ only works when path happens to be the
// main checkout, and silently finds nothing from a linked worktree, which is
// how the board came to draw the same branch list once per worktree instead
// of once per repository. The main working tree is read from
// <commonDir>/HEAD, exactly as every linked worktree is read from its own
// <dir>/HEAD below; a bare repository contributes none of either.
func worktreesOf(path string) map[string]*domain.Worktree {
	out := map[string]*domain.Worktree{}

	commonDir, err := gitdir.CommonDir(path)
	if err != nil {
		// An unusual .git layout cappy has never seen degrades to "no
		// worktree information" rather than failing the whole read.
		return out
	}
	// add keys wt by the branch its HEAD names, or, detached, by its path
	// behind a sentinel so detachedBranches can still surface it.
	add := func(dir string, wt *domain.Worktree) {
		if branch, ok := worktreeBranch(filepath.Join(dir, "HEAD")); ok {
			out[branch] = wt
		} else {
			out["\x00"+wt.Path] = wt
		}
	}
	add(commonDir, &domain.Worktree{Path: filepath.Dir(commonDir), Main: true})

	entries, err := os.ReadDir(filepath.Join(commonDir, "worktrees"))
	if err != nil {
		// No linked worktrees is the overwhelmingly common case and reads as
		// a missing directory, not an error.
		return out
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(commonDir, "worktrees", entry.Name())

		gitdirFile, err := os.ReadFile(filepath.Join(dir, "gitdir"))
		if err != nil {
			continue
		}
		// gitdirFile holds the path of the worktree's .git *file*, so the
		// working tree is its parent.
		worktreePath := filepath.Dir(strings.TrimSpace(string(gitdirFile)))

		wt := &domain.Worktree{Path: worktreePath}
		if _, err := os.Stat(filepath.Join(dir, "locked")); err == nil {
			wt.Locked = true
		}
		add(dir, wt)
	}

	return out
}

// worktreeBranch reads the branch name out of a worktree's HEAD file, or
// reports false for a detached HEAD.
func worktreeBranch(headPath string) (string, bool) {
	raw, err := os.ReadFile(headPath)
	if err != nil {
		return "", false
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "ref: ")
	if !ok {
		return "", false
	}
	return plumbing.ReferenceName(target).Short(), true
}

// detachedBranches turns the detached worktrees worktreesOf parked under a
// sentinel key into rows of their own, named for the directory the operator
// would recognise them by.
func detachedBranches(worktrees map[string]*domain.Worktree) []domain.Branch {
	var out []domain.Branch
	for key, wt := range worktrees {
		if !strings.HasPrefix(key, "\x00") {
			continue
		}
		out = append(out, domain.Branch{
			Name:     "(detached) " + filepath.Base(wt.Path),
			Worktree: wt,
		})
	}
	return out
}

// readActivity buckets the last ActivityDays of commits by day, counting each
// commit once however many branches reach it.
//
// It walks out from every branch tip Read listed and stops descending as soon as it leaves
// the window, so the cost is proportional to recent activity rather than to
// the repository's whole history.
func readActivity(repo *git.Repository, branches []domain.Branch, tips []plumbing.Hash) domain.Activity {
	activity := domain.Activity{Commits: make([]int, ActivityDays)}

	// Day 0 is the day ending now, wall-clock, so a quiet repository's buckets
	// drift towards empty as the board refreshes.
	now := time.Now()
	cutoff := now.AddDate(0, 0, -ActivityDays)

	for _, branch := range branches {
		if branch.Head.At.After(activity.Last) {
			activity.Last = branch.Head.At
		}
	}

	seen := map[plumbing.Hash]struct{}{}
	queue := tips

	for len(queue) > 0 {
		hash := queue[len(queue)-1]
		queue = queue[:len(queue)-1]

		if _, ok := seen[hash]; ok {
			continue
		}
		seen[hash] = struct{}{}

		commit, err := repo.CommitObject(hash)
		if err != nil {
			continue
		}
		when := commit.Committer.When
		if when.Before(cutoff) {
			// Everything reachable from here is older still, give or take the
			// clock skew a rebase can introduce. Stopping is what keeps this
			// bounded.
			continue
		}

		if day := int(now.Sub(when).Hours() / 24); day >= 0 && day < ActivityDays {
			activity.Commits[day]++
		}
		queue = append(queue, commit.ParentHashes...)
	}

	return activity
}
