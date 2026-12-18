package main

import (
	"os"
	"path/filepath"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
)

func TestTheBoardTellsADigestNoneComposedFromOneUnreadable(t *testing.T) {
	dir := t.TempDir()
	if got, err := boardDigest(dir); err != nil || !got.ComposedAt.IsZero() {
		t.Errorf("none composed: %+v, %v; want the zero record and no error", got, err)
	}

	if err := os.WriteFile(filepath.Join(dir, "task-digest.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := boardDigest(dir); err == nil {
		t.Error("an unreadable record read as a digest, want its error")
	}

	want := agentrun.DigestRecord{InputHash: "sha256:x", Open: agentrun.DigestSection{Text: "- b", Tasks: 1}}
	if err := taskDigestFile(dir).Write(want); err != nil {
		t.Fatal(err)
	}
	if got, err := boardDigest(dir); err != nil || got.Open.Text != "- b" || got.InputHash != want.InputHash {
		t.Errorf("boardDigest = %+v, %v; want the kept record", got, err)
	}
}
