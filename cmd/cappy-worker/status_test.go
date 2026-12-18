package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing/object"
)

var statusTestSignature = &object.Signature{
	Name:  "Test",
	Email: "test@example.com",
	When:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
}

// initRepo creates a git repository at dir with one committed file, so it is
// discoverable as a repo and reports a clean status.
func initRepo(t *testing.T, dir string) {
	t.Helper()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatalf("PlainInit: %v", err)
	}

	readme := filepath.Join(dir, "README.md")
	if err := os.WriteFile(readme, []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	wt, err := repo.Worktree()
	if err != nil {
		t.Fatalf("Worktree: %v", err)
	}
	if _, err := wt.Add("README.md"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := wt.Commit("initial commit", &git.CommitOptions{Author: statusTestSignature}); err != nil {
		t.Fatalf("Commit: %v", err)
	}
}

// The tasks tab's draft keeps the typed words beside the model's rewrite, and
// with no key is the words themselves with the reason said.
func TestTheBoardsDraftKeepsTheWordsAndFallsBackWithNoKey(t *testing.T) {
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "key")
	withCompleter(t, &fakeCompleter{answer: `{"title": "Fix the runlog flake", "prompt": "Find why the runlog test flakes."}`})

	got := boardTaskDrafter{}.DraftTask(t.Context(), "the runlog test flakes")
	if got.Title != "Fix the runlog flake" || got.Note != "" ||
		got.Prompt != "Find why the runlog test flakes.\n\nAs typed:\nthe runlog test flakes" {
		t.Errorf("draft = %+v, want the rewrite with the typed words beside it", got)
	}

	t.Setenv("CAPPY_OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	got = boardTaskDrafter{}.DraftTask(t.Context(), "the runlog test flakes")
	if got.Title != "the runlog test flakes" || got.Prompt != "the runlog test flakes" || got.Note == "" {
		t.Errorf("draft = %+v, want the words as title and prompt and the reason", got)
	}
}

// The help once described five tabs, two of which had gone, because nothing
// held it to the strip. It is held now.
