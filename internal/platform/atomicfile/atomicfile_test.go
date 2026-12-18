package atomicfile_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
)

func TestWriteNewPublishesContentAndMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact.txt")

	if err := atomicfile.WriteNew(path, []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteNew: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "hello" {
		t.Errorf("content = %q, want %q", got, "hello")
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		// CreateTemp opens 0600; without the explicit chmod the artifact would
		// silently be more private than the caller asked for.
		t.Errorf("perm = %o, want 644", perm)
	}
}

func TestWriteNewRefusesToClobber(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact.txt")

	if err := atomicfile.WriteNew(path, []byte("first"), 0o644); err != nil {
		t.Fatalf("first WriteNew: %v", err)
	}

	err := atomicfile.WriteNew(path, []byte("second"), 0o644)
	if !errors.Is(err, atomicfile.ErrExists) {
		t.Fatalf("second WriteNew error = %v, want ErrExists", err)
	}

	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("read back: %v", readErr)
	}
	if string(got) != "first" {
		t.Errorf("the existing artifact was modified: %q", got)
	}
}

// Replace is the one call here that clobbers, and it must do so leaving the
// same nothing behind that WriteNew does.
func TestReplaceOverwritesAndLeavesNoDebris(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact.txt")

	if err := atomicfile.Replace(path, []byte("first"), 0o644); err != nil {
		t.Fatalf("Replace onto a free name: %v", err)
	}
	if err := atomicfile.Replace(path, []byte("second"), 0o644); err != nil {
		t.Fatalf("Replace onto an existing file: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "second" {
		t.Errorf("content = %q, want the replacement", got)
	}
	assertOnlyFiles(t, dir, "artifact.txt")
}

func TestWriteNewLeavesNoStagingDebris(t *testing.T) {
	// A staging file that outlives the call would accumulate next to every
	// artifact cappy writes, which is the sort of thing nobody notices for
	// months.
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact.txt")

	if err := atomicfile.WriteNew(path, []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteNew: %v", err)
	}
	// Provoke the failure path too.
	if err := atomicfile.WriteNew(path, []byte("hello"), 0o644); !errors.Is(err, atomicfile.ErrExists) {
		t.Fatalf("expected ErrExists, got %v", err)
	}

	assertOnlyFiles(t, dir, "artifact.txt")
}

func TestWriteNewSetIsAllOrNothing(t *testing.T) {
	// This is transcribe's case: a .jsonl and a .md that must not exist
	// separately. Today's os.Stat-then-write pair leaves the first on disk when
	// the second fails.
	dir := t.TempDir()
	first := filepath.Join(dir, "transcript.jsonl")
	second := filepath.Join(dir, "transcript.md")

	if err := os.WriteFile(second, []byte("in the way"), 0o644); err != nil {
		t.Fatalf("seed conflict: %v", err)
	}

	err := atomicfile.WriteNewSet(
		atomicfile.File{Path: first, Data: []byte("{}\n"), Perm: 0o644},
		atomicfile.File{Path: second, Data: []byte("# transcript\n"), Perm: 0o644},
	)
	if !errors.Is(err, atomicfile.ErrExists) {
		t.Fatalf("WriteNewSet error = %v, want ErrExists", err)
	}

	if _, statErr := os.Stat(first); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("the first file survived a failed set: %v", statErr)
	}
	got, readErr := os.ReadFile(second)
	if readErr != nil {
		t.Fatalf("read back: %v", readErr)
	}
	if string(got) != "in the way" {
		t.Errorf("the conflicting file was modified: %q", got)
	}

	assertOnlyFiles(t, dir, "transcript.md")
}

func TestWriteNewSetPublishesEveryFile(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "transcript.jsonl")
	second := filepath.Join(dir, "transcript.md")

	err := atomicfile.WriteNewSet(
		atomicfile.File{Path: first, Data: []byte("{}\n"), Perm: 0o644},
		atomicfile.File{Path: second, Data: []byte("# transcript\n"), Perm: 0o644},
	)
	if err != nil {
		t.Fatalf("WriteNewSet: %v", err)
	}

	assertOnlyFiles(t, dir, "transcript.jsonl", "transcript.md")
}

func TestWriteNewReportsAMissingDirectory(t *testing.T) {
	err := atomicfile.WriteNew(filepath.Join(t.TempDir(), "nope", "artifact.txt"), []byte("x"), 0o644)
	if err == nil {
		t.Fatal("expected an error writing into a directory that does not exist")
	}
	if errors.Is(err, atomicfile.ErrExists) {
		t.Errorf("a missing directory must not be reported as a conflict: %v", err)
	}
}

// Callers defer Discard unconditionally, so it has to be harmless after a
// successful publish — otherwise every caller needs a flag to track which it is.
func TestDiscardAfterPublishKeepsThePublishedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact.txt")

	staged, err := atomicfile.Stage(path, strings.NewReader("hello"), 0o644)
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if err := atomicfile.Publish(staged); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	staged.Discard()
	staged.Discard() // Idempotent: a deferred Discard can follow an explicit one.

	if _, err := os.Stat(path); err != nil {
		t.Errorf("stat published file: %v, want it to survive Discard", err)
	}
	assertOnlyFiles(t, dir, "artifact.txt")
}

func TestStagedBytesAbandonedLeaveNothing(t *testing.T) {
	dir := t.TempDir()

	staged, err := atomicfile.Stage(filepath.Join(dir, "artifact.txt"), strings.NewReader("hello"), 0o644)
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	staged.Discard()

	assertOnlyFiles(t, dir)
}

func assertOnlyFiles(t *testing.T, dir string, want ...string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}

	got := make([]string, 0, len(entries))
	for _, e := range entries {
		got = append(got, e.Name())
	}

	if len(got) != len(want) {
		t.Fatalf("directory holds %v, want exactly %v", got, want)
	}
	for _, name := range want {
		found := false
		for _, g := range got {
			if g == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected %s in %v", name, got)
		}
	}
}
