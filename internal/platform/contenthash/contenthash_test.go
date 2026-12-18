package contenthash_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
)

// The SHA-256 of "hello", so the test pins the actual algorithm rather than
// just "some stable string" — an artifact hash recorded in a run log is a
// promise about which function produced it.
const helloSum = "sha256:2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"

func TestFileHashesContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	got, err := contenthash.File(path)
	if err != nil {
		t.Fatalf("File: %v", err)
	}
	if got != helloSum {
		t.Errorf("File = %q, want %q", got, helloSum)
	}
}

func TestReaderAgreesWithFile(t *testing.T) {
	// localfile hashes an open handle, speak and transcribe hash by path. The
	// two must not be able to disagree.
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	fromReader, err := contenthash.Reader(strings.NewReader("hello"))
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	fromFile, err := contenthash.File(path)
	if err != nil {
		t.Fatalf("File: %v", err)
	}

	if fromReader != fromFile {
		t.Errorf("Reader = %q, File = %q; they must agree", fromReader, fromFile)
	}
}

func TestFileErrorNamesNoCommand(t *testing.T) {
	// The whole point of moving this out of cmd/cappy-worker/speak.go: a transcribe
	// failure used to report itself as "speak: hash ...".
	_, err := contenthash.File(filepath.Join(t.TempDir(), "absent.txt"))
	if err == nil {
		t.Fatal("expected an error for a missing file")
	}
	for _, command := range []string{"speak", "transcribe", "ingest"} {
		if strings.Contains(err.Error(), command+":") {
			t.Errorf("error %q blames the %s command", err, command)
		}
	}
	if !strings.HasPrefix(err.Error(), "contenthash: ") {
		t.Errorf("error %q should be prefixed with the package that produced it", err)
	}
}
