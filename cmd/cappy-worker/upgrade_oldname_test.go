package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A worker installed under its old name keeps a path that starts the new
// binary after the first upgrade across the rename.
func TestTheOldNameStartsTheUpgradedWorker(t *testing.T) {
	bin := t.TempDir()
	live, old := filepath.Join(bin, "cappy-worker"), filepath.Join(bin, "rosalina")
	if err := os.WriteFile(live, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := linkOldName(live); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(old)
	if err != nil || string(got) != "new" {
		t.Fatalf("the old path reads %q (%v), want the upgraded binary", got, err)
	}
	if err := linkOldName(live); err != nil {
		t.Fatalf("a second upgrade: %v", err)
	}
}
