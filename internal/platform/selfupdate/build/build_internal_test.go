package build

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The property that makes building from a ref safer than building a checkout:
// the shared checkout on a machine that runs agents sits on whatever branch the
// last task left it, and a daemon that compiled that would ship somebody's work
// in progress to itself without saying so.
func TestExtractTakesTheNamedRefAndNotTheWorkingTree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "which.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	run("init", "--quiet", "--initial-branch=main")
	write("the ref")
	run("add", ".")
	run("commit", "--quiet", "-m", "on main")
	run("checkout", "--quiet", "-b", "someone-elses-branch")
	write("the working tree")
	run("add", ".")
	run("commit", "--quiet", "-m", "on a feature branch")

	tree := t.TempDir()
	if err := (SourceBuilder{Dir: repo}).extract(context.Background(), "main", tree); err != nil {
		t.Fatalf("extract: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(tree, "which.txt"))
	if err != nil {
		t.Fatalf("the ref's tree did not arrive: %v", err)
	}
	if string(got) != "the ref" {
		t.Errorf("extracted %q, want %q — the checkout is on another branch and that must not matter", got, "the ref")
	}
}

func TestBuildRefusesWithoutACheckoutToReadFrom(t *testing.T) {
	if _, err := (SourceBuilder{}).Build(context.Background(), t.TempDir()+"/out"); err == nil {
		t.Fatal("Build with no Dir returned no error")
	}
	if _, err := (SourceBuilder{Dir: t.TempDir()}).Build(context.Background(), t.TempDir()+"/out"); err == nil {
		t.Fatal("Build against a directory that is not a checkout returned no error")
	}
}
