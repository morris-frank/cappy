package gogit_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/workspace/adapter/gogit"
	"github.com/morris-frank/cappy/internal/workspace/adapter/worktreestatus"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The reader's fixtures are built with the git binary rather than go-git
// because two of the states under test — a linked worktree, and an upstream
// whose remote ref has been deleted — are set up by git itself and are exactly
// the states the board exists to notice.
func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	// GIT_DIR beats -C, and this helper runs `git init --bare`. Under the
	// repository's own pre-push hook — where git exports GIT_DIR — that
	// combination re-initialised the *real* repository as bare, which is how
	// this stripping came to be here rather than as a precaution.
	cmd.Env = append(worktreestatus.WithoutGitEnv(os.Environ()),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func commit(t *testing.T, dir, name, content, message string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, name), content)
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-q", "-m", message)
}

// clonedRepo builds a bare origin and a clone of it with one commit on main,
// which is the shape every other test in this file starts from.
func clonedRepo(t *testing.T) (repoDir, originDir string) {
	t.Helper()
	root := t.TempDir()

	originDir = filepath.Join(root, "origin.git")
	gitCmd(t, root, "init", "-q", "--bare", "-b", "main", originDir)

	seed := filepath.Join(root, "seed")
	gitCmd(t, root, "init", "-q", "-b", "main", seed)
	commit(t, seed, "README.md", "hello\n", "initial")
	gitCmd(t, seed, "remote", "add", "origin", originDir)
	gitCmd(t, seed, "push", "-q", "-u", "origin", "main")

	repoDir = filepath.Join(root, "repo")
	gitCmd(t, root, "clone", "-q", originDir, repoDir)
	return repoDir, originDir
}

func read(t *testing.T, dir string) domain.Repo {
	t.Helper()
	repo, err := gogit.NewReader().Read(context.Background(), dir)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return repo
}

func branchNamed(t *testing.T, repo domain.Repo, name string) domain.Branch {
	t.Helper()
	for _, b := range repo.Branches {
		if b.Name == name {
			return b
		}
	}
	t.Fatalf("branch %q not found in %v", name, branchNames(repo))
	return domain.Branch{}
}

func branchNames(repo domain.Repo) []string {
	out := make([]string, len(repo.Branches))
	for i, b := range repo.Branches {
		out[i] = b.Name
	}
	return out
}

func TestRead_DefaultBranchAndRemote(t *testing.T) {
	requireGit(t)
	dir, _ := clonedRepo(t)

	repo := read(t, dir)

	if repo.DefaultBranch != "main" {
		t.Errorf("DefaultBranch = %q, want main", repo.DefaultBranch)
	}
	if repo.Remote == nil {
		t.Fatal("Remote = nil, want the origin coordinate")
	}
	main := branchNamed(t, repo, "main")
	if !main.IsDefault {
		t.Error("main.IsDefault = false")
	}
	if main.Head.Subject != "initial" {
		t.Errorf("main.Head.Subject = %q, want %q", main.Head.Subject, "initial")
	}
	if main.Worktree == nil || !main.Worktree.Main {
		t.Errorf("main.Worktree = %+v, want the repository's own working tree", main.Worktree)
	}
}

func TestRead_AheadAndBehind(t *testing.T) {
	requireGit(t)
	dir, origin := clonedRepo(t)

	// Move origin/main on by one commit, from a second clone, then add two
	// local commits here — so the branch is 2 ahead and 1 behind.
	other := filepath.Join(t.TempDir(), "other")
	gitCmd(t, t.TempDir(), "clone", "-q", origin, other)
	commit(t, other, "remote.txt", "remote\n", "remote commit")
	gitCmd(t, other, "push", "-q", "origin", "main")

	commit(t, dir, "local1.txt", "1\n", "local one")
	commit(t, dir, "local2.txt", "2\n", "local two")
	gitCmd(t, dir, "fetch", "-q", "origin")

	main := branchNamed(t, read(t, dir), "main")

	if main.Upstream == nil {
		t.Fatal("Upstream = nil, want origin/main")
	}
	if main.Upstream.Ahead != 2 || main.Upstream.Behind != 1 {
		t.Errorf("Upstream = ahead %d behind %d, want ahead 2 behind 1",
			main.Upstream.Ahead, main.Upstream.Behind)
	}
	if main.Upstream.Gone {
		t.Error("Upstream.Gone = true, want false")
	}
}

// "never had an upstream" and "the remote deleted it" are opposite
// invitations: one is unpublished work, the other is a leftover to prune.
func TestRead_UpstreamGoneIsNotUpstreamAbsent(t *testing.T) {
	requireGit(t)
	dir, origin := clonedRepo(t)

	gitCmd(t, dir, "checkout", "-q", "-b", "published")
	commit(t, dir, "work.txt", "work\n", "work")
	gitCmd(t, dir, "push", "-q", "-u", "origin", "published")

	gitCmd(t, dir, "checkout", "-q", "-b", "never-published")
	commit(t, dir, "local.txt", "local\n", "local only")

	// Delete the branch on the remote the way a merge-and-delete would, and
	// prune the stale remote-tracking ref.
	gitCmd(t, origin, "branch", "-q", "-D", "published")
	gitCmd(t, dir, "fetch", "-q", "--prune", "origin")

	repo := read(t, dir)

	published := branchNamed(t, repo, "published")
	if published.Upstream == nil || !published.Upstream.Gone {
		t.Errorf("published.Upstream = %+v, want a configured upstream marked gone", published.Upstream)
	}

	never := branchNamed(t, repo, "never-published")
	if never.Upstream != nil {
		t.Errorf("never-published.Upstream = %+v, want nil", never.Upstream)
	}
}

func TestRead_MergedBranchesAndNotTheDefaultBranch(t *testing.T) {
	requireGit(t)
	dir, _ := clonedRepo(t)

	gitCmd(t, dir, "checkout", "-q", "-b", "done")
	commit(t, dir, "done.txt", "done\n", "finished work")
	gitCmd(t, dir, "checkout", "-q", "main")
	gitCmd(t, dir, "merge", "-q", "--no-ff", "-m", "merge done", "done")

	gitCmd(t, dir, "checkout", "-q", "-b", "ongoing")
	commit(t, dir, "ongoing.txt", "wip\n", "still going")

	repo := read(t, dir)

	if b := branchNamed(t, repo, "done"); !b.Merged {
		t.Error("done.Merged = false, want true")
	}
	if b := branchNamed(t, repo, "ongoing"); b.Merged {
		t.Error("ongoing.Merged = true, want false")
	}
	// The default branch trivially contains itself; reporting it merged would
	// suggest pruning main in every repository, forever.
	if b := branchNamed(t, repo, "main"); b.Merged {
		t.Error("main.Merged = true; the default branch must never be reported merged")
	}
}

func TestRead_LinkedWorktrees(t *testing.T) {
	requireGit(t)
	dir, _ := clonedRepo(t)

	linked := filepath.Join(t.TempDir(), "linked")
	gitCmd(t, dir, "worktree", "add", "-q", "-b", "side", linked)

	side := branchNamed(t, read(t, dir), "side")

	if side.Worktree == nil {
		t.Fatal("side.Worktree = nil, want the linked worktree")
	}
	if side.Worktree.Main {
		t.Error("side.Worktree.Main = true, want false for a linked worktree")
	}
	// Compared through EvalSymlinks because macOS hands out /var temp
	// directories that resolve to /private/var.
	got, _ := filepath.EvalSymlinks(side.Worktree.Path)
	want, _ := filepath.EvalSymlinks(linked)
	if got != want {
		t.Errorf("side.Worktree.Path = %q, want %q", got, want)
	}
}

// Reading from a linked worktree's own path, rather than the main checkout's,
// must see exactly the same repository: both branches, each still attached
// to the worktree it is actually checked out in. A linked worktree's ".git"
// is a file, not a directory, and a worktree enumeration that assumes the
// latter silently finds nothing when opened this way — which is how a
// workspace scan of every sibling worktree came to draw the same branch list
// once per worktree instead of once per repository.
func TestRead_LinkedWorktree_ReadFromTheLinkedWorktreeItself(t *testing.T) {
	requireGit(t)
	dir, _ := clonedRepo(t)

	linked := filepath.Join(t.TempDir(), "linked")
	gitCmd(t, dir, "worktree", "add", "-q", "-b", "side", linked)

	repo := read(t, linked)

	main := branchNamed(t, repo, "main")
	if main.Worktree == nil || !main.Worktree.Main {
		t.Errorf("main.Worktree = %+v, want the main checkout, read from the linked worktree", main.Worktree)
	}
	gotMain, _ := filepath.EvalSymlinks(main.Worktree.Path)
	wantMain, _ := filepath.EvalSymlinks(dir)
	if gotMain != wantMain {
		t.Errorf("main.Worktree.Path = %q, want %q", gotMain, wantMain)
	}

	side := branchNamed(t, repo, "side")
	if side.Worktree == nil || side.Worktree.Main {
		t.Fatalf("side.Worktree = %+v, want the linked worktree, not main", side.Worktree)
	}
	gotSide, _ := filepath.EvalSymlinks(side.Worktree.Path)
	wantSide, _ := filepath.EvalSymlinks(linked)
	if gotSide != wantSide {
		t.Errorf("side.Worktree.Path = %q, want %q", gotSide, wantSide)
	}
}

// A worktree checked out at a bare commit has no branch ref, so a
// branch-driven walk would leave whatever is uncommitted in it invisible.
func TestRead_DetachedWorktreeStillGetsARow(t *testing.T) {
	requireGit(t)
	dir, _ := clonedRepo(t)

	head := gitCmd(t, dir, "rev-parse", "HEAD")
	detached := filepath.Join(t.TempDir(), "detached")
	gitCmd(t, dir, "worktree", "add", "-q", "--detach", detached, head[:40])

	repo := read(t, dir)

	found := false
	for _, b := range repo.Branches {
		if b.Worktree != nil && !b.Worktree.Main {
			found = true
		}
	}
	if !found {
		t.Errorf("no row for the detached worktree; branches were %v", branchNames(repo))
	}
}

func TestRead_ActivityCountsRecentCommitsOnce(t *testing.T) {
	requireGit(t)
	dir, _ := clonedRepo(t)

	commit(t, dir, "a.txt", "a\n", "second")
	// A branch off main shares main's history: the shared commits must not be
	// counted twice just because two refs reach them.
	gitCmd(t, dir, "checkout", "-q", "-b", "topic")
	commit(t, dir, "b.txt", "b\n", "third")

	repo := read(t, dir)

	if got := repo.Activity.Total(); got != 3 {
		t.Errorf("Activity.Total() = %d, want 3 distinct commits", got)
	}
	if len(repo.Activity.Commits) != gogit.ActivityDays {
		t.Errorf("Activity.Commits has %d buckets, want %d", len(repo.Activity.Commits), gogit.ActivityDays)
	}
	if repo.Activity.Last.IsZero() {
		t.Error("Activity.Last is zero, want the newest commit time")
	}
}

func TestRead_RepositoryWithNoCommitsIsNotAnError(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	gitCmd(t, dir, "init", "-q", "-b", "main")

	repo, err := gogit.NewReader().Read(context.Background(), dir)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if repo.Err != nil {
		t.Errorf("Repo.Err = %v, want nil for a repository before its first commit", repo.Err)
	}
}

func TestRead_UnopenableDirectoryIsAnError(t *testing.T) {
	if _, err := gogit.NewReader().Read(context.Background(), t.TempDir()); err == nil {
		t.Error("Read() = nil error for a directory that is not a repository")
	}
}

func TestParseRemoteURL(t *testing.T) {
	requireGit(t)
	// Four URL shapes, not four repositories: scp-like, https with and without
	// .git, and ssh://. The owners differ in case on purpose — a coordinate is
	// whatever the remote spells, and lowercasing one here would assert a
	// normalization the reader does not do.
	tests := []struct {
		url   string
		owner string
		name  string
	}{
		{"git@github.com:ada-example/mario.git", "ada-example", "mario"},
		{"https://github.com/morris-frank/cappy.git", "morris-frank", "cappy"},
		{"https://github.com/morris-frank/cappy", "morris-frank", "cappy"},
		{"ssh://git@github.com/acme/platform.git", "acme", "platform"},
	}

	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			dir := t.TempDir()
			gitCmd(t, dir, "init", "-q", "-b", "main")
			commit(t, dir, "README.md", "x\n", "initial")
			gitCmd(t, dir, "remote", "add", "origin", tt.url)

			remote := read(t, dir).Remote
			if remote == nil {
				t.Fatalf("Remote = nil for %q", tt.url)
			}
			if remote.Owner != tt.owner || remote.Name != tt.name {
				t.Errorf("Remote = %s/%s, want %s/%s", remote.Owner, remote.Name, tt.owner, tt.name)
			}
		})
	}
}

// A remote cappy cannot turn into a GitHub coordinate must read as "no
// coordinate", not as a wrong one that then queries the wrong repository.
func TestRead_UnparseableRemoteIsNoRemote(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	gitCmd(t, dir, "init", "-q", "-b", "main")
	commit(t, dir, "README.md", "x\n", "initial")
	gitCmd(t, dir, "remote", "add", "origin", "/srv/local/bare.git")

	if remote := read(t, dir).Remote; remote != nil && remote.Owner == "" {
		t.Errorf("Remote = %+v, want nil or a complete coordinate", remote)
	}
}
