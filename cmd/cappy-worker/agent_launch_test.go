package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing/object"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// originRepo is a repository with one commit, standing in for GitHub.
func originRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Add("README.md"); err != nil {
		t.Fatal(err)
	}
	sig := &object.Signature{Name: "t", Email: "t@example.org", When: time.Unix(0, 0)}
	if _, err := wt.Commit("init", &git.CommitOptions{Author: sig}); err != nil {
		t.Fatal(err)
	}
	return dir
}

// stdinOf makes os.Stdin a pipe carrying data, for one test.
func stdinOf(t *testing.T, data []byte) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = w.Write(data); _ = w.Close() }()
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = old; _ = r.Close() })
}

// The owner's launch clones into its own home on a new branch, runs the agent
// there with the token in its environment and the rest of stdin as its own,
// and refuses a branch another launch already holds.
func TestAgentLaunchRunsTheAgentInItsOwnCloneUnderHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	line, err := domain.Handoff{Origin: originRepo(t), GitHubToken: "ghs_t", Env: []string{"PICKED=ada"}}.Line()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"agent", "launch", "tasks-1", "--", "sh", "-c", `pwd; cat; echo "$GH_TOKEN $PICKED"; cat README.md`}

	stdinOf(t, append(line, "steer\n"...))
	var stdout, stderr bytes.Buffer
	if code := execute(args, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	dir := filepath.Join(home, "work", "tasks-1")
	// pwd resolves macOS's /private symlink in front of TempDir.
	got := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if want := []string{"steer", "ghs_t ada", "hi"}; len(got) != 4 || !strings.HasSuffix(got[0], dir) || strings.Join(got[1:], "|") != strings.Join(want, "|") {
		t.Errorf("agent said %q, want it in %s with %q", got, dir, want)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("worktree %v, %v, want 0700", info, err)
	}
	repo, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	if head, err := repo.Head(); err != nil || head.Name().Short() != "tasks-1" {
		t.Errorf("head = %v, %v, want branch tasks-1", head, err)
	}

	stdinOf(t, line)
	if code := execute(args, &stdout, &stderr); code != exitConflict {
		t.Errorf("a second launch on tasks-1 exited %d, want %d", code, exitConflict)
	}
}

// A slice handed after the handoff line is written into a 0700 directory of
// the owner's user under its home, named to the agent by CAPPY_SLICE_DIR,
// leaves the agent's own input after it, and is removed when the agent ends,
// however it ends.
func TestAgentLaunchHandsTheAgentItsOwnersSliceAndRemovesIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, exit := range []string{"0", "3"} {
		branch := "tasks-" + exit
		dir := filepath.Join(home, "slice", branch)
		line, err := domain.Handoff{Slice: []domain.SliceFile{{Key: "sha256:m", Size: 4}, {Key: "intake/t/1", Size: 3}}}.Line()
		if err != nil {
			t.Fatal(err)
		}
		script := `stat -c '%a %u' "$CAPPY_SLICE_DIR" 2>/dev/null || stat -f '%Lp %u' "$CAPPY_SLICE_DIR"; ` +
			`cat "$CAPPY_SLICE_DIR/sha256:m" "$CAPPY_SLICE_DIR/intake/t/1"; echo; cat; exit ` + exit
		stdinOf(t, append(append(line, "meetabc"...), "steer\n"...))
		var stdout, stderr bytes.Buffer
		code := execute([]string{"agent", "launch", branch, "--", "sh", "-c", script}, &stdout, &stderr)
		if (code == exitOK) != (exit == "0") {
			t.Fatalf("the agent exited %s and the launch %d: %s", exit, code, stderr.String())
		}
		got := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if wantOut := []string{fmt.Sprintf("700 %d", os.Getuid()), "meetabc", "steer"}; !slices.Equal(got, wantOut) {
			t.Errorf("exit %s: agent said %q, want %q", exit, got, wantOut)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("exit %s: the slice outlived the agent: %v", exit, err)
		}
	}
}
