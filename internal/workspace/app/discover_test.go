package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/fence"
)

// tree lays out one directory per path under a fresh root. A path ending in
// "/.git" makes the directory above it a repository, which is all discovery
// looks for.
func tree(t *testing.T, paths ...string) string {
	t.Helper()

	root := t.TempDir()
	for _, p := range paths {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(p)), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
	}
	return root
}

func names(found []discovered) []string {
	out := make([]string, len(found))
	for i, d := range found {
		out[i] = d.name
	}
	return out
}

func discoverNames(t *testing.T, root string) []string {
	t.Helper()

	found, err := discover(root)
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	return names(found)
}

func assertNames(t *testing.T, got []string, want ...string) {
	t.Helper()

	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("discover() = %v, want %v", got, want)
	}
}

// TestDiscover_FlatAndNestedInOneRoot is the whole point of the walk. The two
// layouts cappy meets are /srv/agent/projects, which is flat, and ~/code, which
// has a level of owners; a root is not required to be one or the other, and
// nothing declares which it is.
func TestDiscover_FlatAndNestedInOneRoot(t *testing.T) {
	root := tree(t,
		"tasks-tg-18/.git",
		"ada-example/mario/.git",
		"acme/atlas/.git",
		"unbiases/.git",
	)

	assertNames(t, discoverNames(t, root),
		"acme/atlas", "ada-example/mario", "tasks-tg-18", "unbiases")
}

// TestDiscover_StopsAtMaxDepth keeps a status command from becoming a
// filesystem scan. The bound is the reason walking is safe to do at all, so a
// repository filed below it is deliberately not a member.
func TestDiscover_StopsAtMaxDepth(t *testing.T) {
	deep := strings.Repeat("down/", MaxDepth) + "repo/.git"
	root := tree(t, "shallow/.git", deep)

	assertNames(t, discoverNames(t, root), "shallow")
}

// TestDiscover_FindsARepositoryAtTheDepthLimit is the other half of the bound:
// MaxDepth is inclusive, or the layout it was chosen for would fall outside it.
func TestDiscover_FindsARepositoryAtTheDepthLimit(t *testing.T) {
	root := tree(t, strings.Repeat("down/", MaxDepth-1)+"repo/.git")

	assertNames(t, discoverNames(t, root), strings.Repeat("down/", MaxDepth-1)+"repo")
}

// TestDiscover_DoesNotDescendIntoARepository stops a checkout's own contents
// being read as workspace members — and, on a repository with vendored
// dependencies, stops the walk costing far more than the bound suggests.
func TestDiscover_DoesNotDescendIntoARepository(t *testing.T) {
	root := tree(t, "widget/.git", "widget/vendor/gadget/.git")

	assertNames(t, discoverNames(t, root), "widget")
}

// TestDiscover_SkipsDotDirectories leaves out caches, editor state and agent
// worktrees. None of them is work the operator filed there.
func TestDiscover_SkipsDotDirectories(t *testing.T) {
	root := tree(t, "widget/.git", ".cache/gadget/.git", ".claude/worktrees/thing/.git")

	assertNames(t, discoverNames(t, root), "widget")
}

// TestDiscover_SkipsTheWorkspaceFencesDirectory is the half of the fence rule
// that discovery owns. A fence holds a linked worktree, whose .git is a file and
// which discovery would otherwise report as a repository in its own right — so
// `tasks-tg-18` beside fourteen projects made the board show fifteen. The
// worktree is still there and still readable; it is simply not a member.
func TestDiscover_SkipsTheWorkspaceFencesDirectory(t *testing.T) {
	root := tree(t, "widget/.git", filepath.Join(fence.Dir, "tasks-tg-18", ".git"))

	assertNames(t, discoverNames(t, root), "widget")
}

// TestDiscover_SkipsOnlyTheWorkspacesOwnFencesDirectory is why the skip is a
// path rather than a name. One level down, "fences" is a repository somebody
// named that, and hiding it would be discovery deciding what the operator meant.
func TestDiscover_SkipsOnlyTheWorkspacesOwnFencesDirectory(t *testing.T) {
	root := tree(t, filepath.Join("ada-example", fence.Dir, ".git"))

	assertNames(t, discoverNames(t, root), "ada-example/"+fence.Dir)
}

// TestDiscover_RootItselfIsARepository covers cappy pointed at one checkout
// rather than at a directory of them. It is named for its own directory,
// because "." is not a name anyone would recognise on a board.
func TestDiscover_RootItselfIsARepository(t *testing.T) {
	root := tree(t, ".git")

	assertNames(t, discoverNames(t, root), filepath.Base(root))
}

// TestDiscover_LinkedWorktreeIsARepository: a linked worktree's .git is a file,
// not a directory, and it is still somewhere work is checked out. Collapsing it
// with its main checkout is the board's job, not discovery's.
func TestDiscover_LinkedWorktreeIsARepository(t *testing.T) {
	root := tree(t, "widget/.git", "widget-fix")
	if err := os.WriteFile(filepath.Join(root, "widget-fix", ".git"), nil, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	assertNames(t, discoverNames(t, root), "widget", "widget-fix")
}

// TestDiscover_MissingRootIsNotAnError: a root that is not checked out on this
// machine contributes no repositories. An operator who has not cloned anything
// yet is not making a mistake, and neither is a directory that disappeared
// while the walk was running.
func TestDiscover_MissingRootIsNotAnError(t *testing.T) {
	assertNames(t, discoverNames(t, filepath.Join(t.TempDir(), "nowhere")))
}

// TestDiscover_UnreadableDirectoryIsAnError is the distinction the missing case
// rests on: "nothing there" and "mario is not allowed to look" must not both
// draw an empty board.
//
// The unreadable directory is a file standing where a directory would be, not a
// chmod: CI runs as root, and root reads every directory whatever its mode, so
// a permissions fixture would prove nothing there.
func TestDiscover_UnreadableDirectoryIsAnError(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notadir"), nil, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if _, err := discover(filepath.Join(root, "notadir")); err == nil {
		t.Error("discover() = nil error over a root that is not a directory")
	}
}

// Members is the walk a lane's set is validated against: named by where each
// repository sits, with its checkout, and never a lane's own trees.
func TestMembers_AreTheWalkNamedAndLocatedAndNeverAFence(t *testing.T) {
	root := tree(t, "morris-frank/cappy/.git", "platform/.git", fence.Dir+"/feat-x/morris-frank/cappy/.git")
	members, err := Members(root)
	if err != nil {
		t.Fatalf("Members: %v", err)
	}
	if len(members) != 2 || members[1].Name != "platform" || members[0].Name != "morris-frank/cappy" ||
		members[0].Path != filepath.Join(root, "morris-frank", "cappy") {
		t.Fatalf("members = %+v", members)
	}
}
