package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing/object"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

// teamCheckout is a team repository at <vault>/team with one committed note,
// and the working directory moved into it, as a pre-commit hook runs.
func teamCheckout(t *testing.T) (string, *git.Worktree) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "team")
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	writeNote(t, wt, dir, "projects/plan.md", "The plan.\n")
	if _, err := wt.Commit("plan", &git.CommitOptions{
		Author: &object.Signature{Name: "t", Email: "t@example.com", When: time.Now()},
	}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	return dir, wt
}

func writeNote(t *testing.T, wt *git.Worktree, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if wt != nil {
		if _, err := wt.Add(name); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVaultCheckPassesAStagedNoteLinkingTheTeamTree(t *testing.T) {
	dir, wt := teamCheckout(t)
	writeNote(t, wt, dir, "projects/index.md", "See [[plan]] and [the plan](plan.md).\n")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"vault", "check"}, &stdout, &stderr); code != cli.ExitOK {
		t.Fatalf("exit %d, want 0; stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestVaultCheckRefusesAStagedLinkOutsideTheTeamTreeNamingNoteAndLink(t *testing.T) {
	dir, wt := teamCheckout(t)
	writeNote(t, wt, dir, "projects/index.md",
		"[[plan]], [[meetings/2026-10-01 Standup]], ![[private/me.png]], [x](../meetings/y.md)\n")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"vault", "check"}, &stdout, &stderr); code != cli.ExitCapabilityFailure {
		t.Fatalf("exit %d, want 1; stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
	for _, want := range []string{
		"projects/index.md: [[meetings/2026-10-01 Standup]]",
		"projects/index.md: ![[private/me.png]]",
		"projects/index.md: [x](../meetings/y.md)",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout %q does not name %q", stdout.String(), want)
		}
	}
	if strings.Contains(stdout.String(), "[[plan]]") {
		t.Errorf("stdout %q refuses a link the team tree holds", stdout.String())
	}
}

// A committed note is not changed, and an unstaged edit is not what the
// commit will carry: only the staged bytes are checked.
func TestVaultCheckReadsOnlyStagedNotes(t *testing.T) {
	dir, _ := teamCheckout(t)
	writeNote(t, nil, dir, "projects/plan.md", "[[Nowhere]]\n")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"vault", "check"}, &stdout, &stderr); code != cli.ExitOK {
		t.Fatalf("exit %d, want 0; stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestVaultCheckRefusesAGivenNotesDanglingLink(t *testing.T) {
	dir, _ := teamCheckout(t)
	writeNote(t, nil, dir, "draft.md", "[[plan]] but [[Nowhere at all]]\n")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"vault", "check", "draft.md"}, &stdout, &stderr); code != cli.ExitCapabilityFailure {
		t.Fatalf("exit %d, want 1; stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
	if got := stdout.String(); got != "draft.md: [[Nowhere at all]]\n" {
		t.Fatalf("stdout %q", got)
	}
}
