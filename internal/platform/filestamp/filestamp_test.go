package filestamp_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/filestamp"
)

// settle moves every path under root an hour back, as a file nobody has
// written lately is, so a stamp of it is one a reading may be kept under.
func settle(t *testing.T, root string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	err := filepath.Walk(root, func(path string, _ os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, old, old)
	})
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func treeSum(t *testing.T, root string) (string, bool) {
	t.Helper()
	s := filestamp.New(time.Now())
	if err := s.Tree(root, func(path string) bool { return filepath.Base(path) == ".git" }); err != nil {
		t.Fatalf("Tree: %v", err)
	}
	return s.Sum()
}

func TestATreeNobodyWroteStampsTheSameTwice(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a", "b.txt"), "b")
	settle(t, root)

	first, settled := treeSum(t, root)
	if !settled {
		t.Fatal("a tree untouched for an hour is not settled")
	}
	if second, _ := treeSum(t, root); second != first {
		t.Fatal("two stamps of an unwritten tree differ")
	}
}

// Each write a reading must see moves the stamp: a file edited in place, one
// added deep in the tree, one removed, and a mode changed with no byte moved.
func TestEveryWriteUnderATreeMovesItsStamp(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, root string){
		"edited in place": func(t *testing.T, root string) {
			f, err := os.OpenFile(filepath.Join(root, "a", "b.txt"), os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString("more")
			_ = f.Close()
		},
		"added": func(t *testing.T, root string) { write(t, filepath.Join(root, "a", "c", "d.txt"), "d") },
		"removed": func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, "a", "b.txt")); err != nil {
				t.Fatal(err)
			}
		},
		"chmod": func(t *testing.T, root string) {
			if err := os.Chmod(filepath.Join(root, "a", "b.txt"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			write(t, filepath.Join(root, "a", "b.txt"), "b")
			settle(t, root)
			before, _ := treeSum(t, root)
			change(t, root)
			if after, _ := treeSum(t, root); after == before {
				t.Fatal("the stamp did not move")
			}
		})
	}
}

// What skip names is not read: a write there leaves the stamp as it was.
func TestATreeSkipsWhatItIsToldTo(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "kept.txt"), "k")
	write(t, filepath.Join(root, ".git", "index"), "i")
	settle(t, root)
	before, _ := treeSum(t, root)
	write(t, filepath.Join(root, ".git", "index"), "changed")
	if after, _ := treeSum(t, root); after != before {
		t.Fatal("a write under a skipped directory moved the stamp")
	}
}

// A time this recent cannot tell a second write in the same tick from none,
// so a stamp holding one is not settled and a reading is not kept under it.
func TestARecentWriteIsNotSettled(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "fresh.txt"), "f")
	if _, settled := treeSum(t, root); settled {
		t.Fatal("a file written just now is settled")
	}
}

func TestAFileStampsItsSizeAndTimeAndAnAbsentOneIsNoError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "HEAD")
	stamp := func() string {
		s := filestamp.New(time.Now())
		if err := s.File(path); err != nil {
			t.Fatalf("File: %v", err)
		}
		sum, _ := s.Sum()
		return sum
	}

	absent := stamp()
	write(t, path, "ref: refs/heads/main\n")
	settle(t, dir)
	present := stamp()
	if present == absent {
		t.Fatal("a file appearing did not move the stamp")
	}
	write(t, path, "ref: refs/heads/topic\n")
	if stamp() == present {
		t.Fatal("a file rewritten did not move the stamp")
	}
}

func TestAnAbsentTreeIsNoError(t *testing.T) {
	if _, settled := treeSum(t, filepath.Join(t.TempDir(), "missing")); !settled {
		t.Fatal("an absent tree, which nothing wrote, is not settled")
	}
}
