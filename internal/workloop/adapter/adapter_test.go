package adapter_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/fence"
	"github.com/morris-frank/cappy/internal/workloop/adapter"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

func TestThePlanIsReadAsBranchLaneAndRequest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "LAUNCH")
	write(t, path, "# the orchestrator's own note\n\nfeat/one\tA\tdo the first thing\nfix/two\tB\tdo the second\n")

	items, err := adapter.PlanFile{Path: path}.Items(context.Background())
	if err != nil {
		t.Fatalf("Items: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("read %d items, want 2 — a blank line and a comment are not lanes", len(items))
	}
	if items[0].Branch != "feat/one" || items[0].Lane != "A" || items[0].Request != "do the first thing" {
		t.Fatalf("first item = %+v", items[0])
	}
	if items[1].Request != "do the second" {
		t.Fatalf("second item = %+v", items[1])
	}
}

// A request legitimately contains no tabs and every other kind of punctuation,
// so only the first two are separators.
func TestARequestKeepsWhateverItSaysAfterTheSecondTab(t *testing.T) {
	path := filepath.Join(t.TempDir(), "LAUNCH")
	write(t, path, "feat/one\tA\tmake `x` do y\tand z\n")

	items, err := adapter.PlanFile{Path: path}.Items(context.Background())
	if err != nil {
		t.Fatalf("Items: %v", err)
	}
	if items[0].Request != "make `x` do y\tand z" {
		t.Fatalf("request = %q", items[0].Request)
	}
}

// A loop that has never planned has no LAUNCH, and a pass that decided nothing
// should start writes an empty one. Both mean the same thing to a wave.
func TestNoPlanAndAnEmptyPlanAreBothNoItems(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{filepath.Join(dir, "missing"), filepath.Join(dir, "empty")} {
		if filepath.Base(path) == "empty" {
			write(t, path, "")
		}
		items, err := adapter.PlanFile{Path: path}.Items(context.Background())
		if err != nil {
			t.Fatalf("Items(%s): %v", filepath.Base(path), err)
		}
		if len(items) != 0 {
			t.Fatalf("Items(%s) = %+v, want none", filepath.Base(path), items)
		}
	}
}

// A row the orchestrator wrote and this could not read is a lane that silently
// never starts, which looks exactly like a lane with nothing to do.
func TestALineTheOrchestratorMalformedIsReportedAndNotDropped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "LAUNCH")
	write(t, path, "feat/one A do the thing\n")

	if _, err := (adapter.PlanFile{Path: path}).Items(context.Background()); err == nil {
		t.Fatal("expected an error: a plan line with no tabs names no lane and no request")
	}
}

func TestAWorktreeIsCutOnANewBranchInsideTheWorkspaceFence(t *testing.T) {
	root := t.TempDir()
	repo := domain.Repository{Name: "morris-frank/cappy", Checkout: initRepo(t)}
	w := adapter.Worktrees{Root: root, From: "HEAD"}

	if exists, err := w.Exists(context.Background(), repo, "feat/thing"); err != nil || exists {
		t.Fatalf("Exists = %v, %v — the branch has not been cut yet", exists, err)
	}

	dir, trees, err := w.Create(context.Background(), "feat/thing", []domain.Repository{repo})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := filepath.Join(fence.Root(root), "feat-thing", "morris-frank", "cappy")
	if dir != want || len(trees) != 1 || trees[0].Dir != want {
		t.Fatalf("dir = %q, trees = %+v, want one tree at %q — inside the fence the walk skips", dir, trees, want)
	}
	if _, err := os.Stat(filepath.Join(want, ".git")); err != nil {
		t.Fatalf("no checkout at %s: %v", want, err)
	}
	if exists, err := w.Exists(context.Background(), repo, "feat/thing"); err != nil || !exists {
		t.Fatalf("Exists = %v, %v — the branch is there now", exists, err)
	}
}

// A wave cuts its lanes in parallel processes against one checkout, and a
// tracking branch makes each `worktree add` write .git/config, so all but one
// lost the lock and the lane was skipped. A lane branch sets no upstream.
func TestParallelLanesCutFromOneCheckoutAllStart(t *testing.T) {
	root := t.TempDir()
	repo := domain.Repository{Name: "morris-frank/cappy", Checkout: cloneOf(t, initRepo(t), "main")}
	w := adapter.Worktrees{Root: root}
	var wg sync.WaitGroup
	errs := make([]error, 6)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, errs[i] = w.Create(context.Background(), fmt.Sprintf("feat/lane-%d", i), []domain.Repository{repo})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("lane %d: Create: %v", i, err)
		}
	}
	if out, err := exec.CommandContext(context.Background(), "git", "-C", repo.Checkout, "config", "--get-regexp", `^branch\.feat/`).CombinedOutput(); err == nil {
		t.Errorf("a lane branch wrote upstream config, which every parallel cut contends for:\n%s", out)
	}
}

// A cut waits for the lock on its own checkout and not on another's: two
// `git worktree add`s in one checkout race on .git/worktrees, which the test
// above only hits now and then, so the lock is asserted directly.
func TestACutWaitsOnlyForItsOwnCheckout(t *testing.T) {
	root := t.TempDir()
	held := domain.Repository{Name: "morris-frank/cappy", Checkout: cloneOf(t, initRepo(t), "main")}
	other := domain.Repository{Name: "acme/platform", Checkout: cloneOf(t, initRepo(t), "main")}
	w := adapter.Worktrees{Root: root}
	unlock, err := adapter.LockCheckout(held.Checkout)
	if err != nil {
		t.Fatalf("LockCheckout: %v", err)
	}
	if _, _, err := w.Create(context.Background(), "feat/other", []domain.Repository{other}); err != nil {
		t.Fatalf("Create on another checkout: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := w.Create(context.Background(), "feat/held", []domain.Repository{held})
		done <- err
	}()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("Create on a locked checkout finished (%v) while the lock was held", err)
	case <-time.After(300 * time.Millisecond):
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatalf("Create after unlock: %v", err)
	}
}

// Each repository starts from what its own remote calls the default branch,
// and a lane over two starts in the fence holding both.
func TestEachRepositoryIsCutFromItsOwnDefaultBranch(t *testing.T) {
	root := t.TempDir()
	mario := domain.Repository{Name: "morris-frank/cappy", Checkout: cloneOf(t, initRepo(t), "main")}
	platform := domain.Repository{Name: "acme/platform", Checkout: cloneOf(t, initRepo(t, "trunk"), "trunk")}

	dir, trees, err := adapter.Worktrees{Root: root}.Create(context.Background(), "feat/both", []domain.Repository{mario, platform})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if want := filepath.Join(fence.Root(root), "feat-both"); dir != want {
		t.Errorf("dir = %q, want the fence %q", dir, want)
	}
	if len(trees) != 2 || trees[0].From != "origin/main" || trees[1].From != "origin/trunk" {
		t.Errorf("trees = %+v, want each cut from its own origin/HEAD", trees)
	}
}

// A lane is cut in every repository or none: a tree left behind by a later
// failure is a branch the next wave reads as the plan being behind the tree.
func TestALaneThatCannotBeCutEverywhereIsCutNowhere(t *testing.T) {
	root := t.TempDir()
	mario := domain.Repository{Name: "morris-frank/cappy", Checkout: cloneOf(t, initRepo(t), "main")}
	// No origin at all, so there is no default branch to cut from.
	bare := domain.Repository{Name: "acme/bare", Checkout: initRepo(t)}

	w := adapter.Worktrees{Root: root}
	if _, _, err := w.Create(context.Background(), "feat/both", []domain.Repository{mario, bare}); err == nil {
		t.Fatal("expected a refusal: a repository with no default branch on origin")
	}
	if exists, err := w.Exists(context.Background(), mario, "feat/both"); err != nil || exists {
		t.Errorf("Exists = %v, %v — the first repository's branch outlived the failed lane", exists, err)
	}
}

// PLAN's lane headers are read as the domain parses them, and an absent PLAN
// is no lanes rather than a failure.
func TestPlanLanesReadsTheHeadersAndAnAbsentPlanIsNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "PLAN")
	if lanes, err := (adapter.PlanLanes{Path: path}).Lanes(context.Background()); err != nil || lanes != nil {
		t.Fatalf("Lanes() = %+v, %v; want none", lanes, err)
	}
	write(t, path, "## Lane J — the loop [morris-frank/cappy] (`internal/workloop/**`)\n")
	lanes, err := (adapter.PlanLanes{Path: path}).Lanes(context.Background())
	if err != nil || len(lanes) != 1 || lanes[0].Repos[0] != "morris-frank/cappy" {
		t.Fatalf("Lanes() = %+v, %v", lanes, err)
	}
	write(t, path, "## Lane J — the loop (`internal/workloop/**`)\n")
	if _, err := (adapter.PlanLanes{Path: path}).Lanes(context.Background()); !errors.Is(err, domain.ErrUnscoped) {
		t.Fatalf("Lanes() error = %v, want ErrUnscoped", err)
	}
}

// cloneOf clones src so the clone's origin/HEAD names branch.
func cloneOf(t *testing.T, src, branch string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clone")
	if out, err := exec.CommandContext(t.Context(), "git", "clone", "-q", "-b", branch, src, dir).CombinedOutput(); err != nil {
		t.Fatalf("git clone: %v: %s", err, out)
	}
	return dir
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func initRepo(t *testing.T, branch ...string) string {
	t.Helper()
	dir := t.TempDir()
	initial := "main"
	if len(branch) > 0 {
		initial = branch[0]
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", initial},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "test"},
		{"commit", "-q", "--allow-empty", "-m", "first"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}

// LOOP-DENY is never read as an empty list when it cannot be read: absent or
// unreadable, it refuses; an empty one, as setup and the deploy write, denies
// nothing.
func TestDenyFileRefusesWhatItCannotRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), domain.DenyFile)
	if _, err := (adapter.DenyFile{Path: path}).Denylist(t.Context()); err == nil {
		t.Error("an absent LOOP-DENY read as a list")
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deny, err := adapter.DenyFile{Path: path}.Denylist(t.Context())
	if err != nil || deny.Refusal("morris-frank/cappy") != nil {
		t.Errorf("an empty LOOP-DENY: %v, %v; want nothing denied", deny, err)
	}
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("this user reads a mode-000 file")
	}
	if _, err := (adapter.DenyFile{Path: path}).Denylist(t.Context()); err == nil {
		t.Error("an unreadable LOOP-DENY read as a list")
	}
}
