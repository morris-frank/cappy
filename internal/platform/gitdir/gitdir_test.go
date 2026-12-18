package gitdir_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/gitdir"
)

func TestCommonDir_OrdinaryCheckout(t *testing.T) {
	root := t.TempDir()
	dotGit := filepath.Join(root, ".git")
	if err := os.MkdirAll(dotGit, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	got, err := gitdir.CommonDir(root)
	if err != nil {
		t.Fatalf("CommonDir: %v", err)
	}
	if got != dotGit {
		t.Errorf("CommonDir(%q) = %q, want %q", root, got, dotGit)
	}
}

// A linked worktree's .git file points at a private directory under the main
// checkout's .git/worktrees/, which names the shared directory in turn. This
// is the indirection `git worktree add` produces.
func TestCommonDir_LinkedWorktree(t *testing.T) {
	root := t.TempDir()
	mainGit := filepath.Join(root, "main", ".git")
	private := filepath.Join(mainGit, "worktrees", "side")
	if err := os.MkdirAll(private, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(private, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatalf("WriteFile commondir: %v", err)
	}

	linked := filepath.Join(root, "side")
	if err := os.MkdirAll(linked, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: "+private+"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile .git: %v", err)
	}

	got, err := gitdir.CommonDir(linked)
	if err != nil {
		t.Fatalf("CommonDir: %v", err)
	}
	want, err := filepath.EvalSymlinks(mainGit)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	gotResolved, err := filepath.EvalSymlinks(got)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", got, err)
	}
	if gotResolved != want {
		t.Errorf("CommonDir(%q) = %q, want %q", linked, got, mainGit)
	}
	wantMain, err := filepath.EvalSymlinks(filepath.Join(root, "main"))
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if got := filepath.Dir(gotResolved); got != wantMain {
		t.Errorf("CommonDir's parent = %q, want the main checkout's path %q", got, wantMain)
	}
}

// A worktree pointed straight at a bare repository has a private gitdir with
// no commondir file: the private directory is the shared directory.
func TestCommonDir_NoCommondirFileUsesThePrivateDirectory(t *testing.T) {
	root := t.TempDir()
	private := filepath.Join(root, "bare.git", "worktrees", "side")
	if err := os.MkdirAll(private, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	linked := filepath.Join(root, "side")
	if err := os.MkdirAll(linked, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: "+private+"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile .git: %v", err)
	}

	got, err := gitdir.CommonDir(linked)
	if err != nil {
		t.Fatalf("CommonDir: %v", err)
	}
	if got != private {
		t.Errorf("CommonDir(%q) = %q, want %q", linked, got, private)
	}
}

func TestCommonDir_NoGitDirectoryIsAnError(t *testing.T) {
	root := t.TempDir()
	if _, err := gitdir.CommonDir(root); err == nil {
		t.Error("CommonDir() = nil error, want one for a directory with no .git at all")
	}
}

// Dir is the checkout's own directory, where its HEAD and index are: .git
// itself for an ordinary checkout, the private directory for a linked one.
func TestDir_IsTheCheckoutsOwnDirectory(t *testing.T) {
	root := t.TempDir()
	mainGit := filepath.Join(root, "main", ".git")
	private := filepath.Join(mainGit, "worktrees", "side")
	linked := filepath.Join(root, "side")
	for _, dir := range []string{private, linked} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: "+private+"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile .git: %v", err)
	}

	for path, want := range map[string]string{filepath.Join(root, "main"): mainGit, linked: private} {
		got, err := gitdir.Dir(path)
		if err != nil || got != want {
			t.Errorf("Dir(%q) = %q, %v, want %q", path, got, err, want)
		}
	}
	if _, err := gitdir.Dir(t.TempDir()); err == nil {
		t.Error("Dir of no checkout is no error")
	}
}
