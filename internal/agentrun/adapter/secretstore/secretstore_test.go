package secretstore_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/adapter/secretstore"
)

// Listing what is stored must not require reading a token, and must not bring
// a store into existence by asking about it.
func TestNamesListsTheStoreAndCreatesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "subscriptions")
	s := secretstore.New(dir)
	names, err := s.Names(t.Context())
	if err != nil || names != nil {
		t.Fatalf("Names on an empty store = %v, %v", names, err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("asking what is stored created the store")
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"personal.json", "work.json", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	names, err = s.Names(t.Context())
	if err != nil {
		t.Fatalf("Names: %v", err)
	}
	if slices.Sort(names); !slices.Equal(names, []string{"personal", "work"}) {
		t.Errorf("Names = %v", names)
	}
}

// Default is where the store lives, and it is a sibling of the run log rather
// than a second root beside it.
func TestDefaultSitsBesideTheRunLogUnderTheDataRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CAPPY_DATA_DIR", root)
	dir := filepath.Join(root, secretstore.DirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "personal.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := secretstore.Default()
	if err != nil {
		t.Fatalf("Default: %v", err)
	}
	if names, err := s.Names(t.Context()); err != nil || !slices.Equal(names, []string{"personal"}) {
		t.Errorf("Default().Names() = %v, %v; want the slot under %s", names, err, dir)
	}
}
