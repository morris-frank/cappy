package datadir_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/datadir"
)

func TestRoot(t *testing.T) {
	t.Run("CAPPY_DATA_DIR wins", func(t *testing.T) {
		t.Setenv("CAPPY_DATA_DIR", "/tmp/explicit")
		t.Setenv("XDG_DATA_HOME", "/tmp/xdg")

		dir, err := datadir.Root()
		if err != nil {
			t.Fatalf("Root() error = %v, want nil", err)
		}
		if dir != "/tmp/explicit" {
			t.Errorf("Root() = %q, want the explicit override", dir)
		}
	})

	t.Run("falls back to XDG_DATA_HOME", func(t *testing.T) {
		t.Setenv("CAPPY_DATA_DIR", "")
		t.Setenv("XDG_DATA_HOME", "/tmp/xdg")

		dir, err := datadir.Root()
		if err != nil {
			t.Fatalf("Root() error = %v, want nil", err)
		}
		if dir != filepath.Join("/tmp/xdg", "cappy") {
			t.Errorf("Root() = %q, want it under XDG_DATA_HOME", dir)
		}
	})

	t.Run("falls back to the home directory", func(t *testing.T) {
		t.Setenv("CAPPY_DATA_DIR", "")
		t.Setenv("XDG_DATA_HOME", "")
		t.Setenv("HOME", t.TempDir())

		dir, err := datadir.Root()
		if err != nil {
			t.Fatalf("Root() error = %v, want nil", err)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			t.Skipf("no home directory on this host: %v", err)
		}
		if want := filepath.Join(home, ".local", "share", "cappy"); dir != want {
			t.Errorf("Root() = %q, want %q", dir, want)
		}
	})

	t.Run("keeps a root still named mario until it is moved", func(t *testing.T) {
		xdg := t.TempDir()
		t.Setenv("CAPPY_DATA_DIR", "")
		t.Setenv("XDG_DATA_HOME", xdg)
		if err := os.Mkdir(filepath.Join(xdg, "mario"), 0o755); err != nil {
			t.Fatal(err)
		}

		dir, err := datadir.Root()
		if err != nil || dir != filepath.Join(xdg, "mario") {
			t.Fatalf("Root() = %q, %v, want the existing mario root", dir, err)
		}
		if err := os.Mkdir(filepath.Join(xdg, "cappy"), 0o755); err != nil {
			t.Fatal(err)
		}
		if dir, _ := datadir.Root(); dir != filepath.Join(xdg, "cappy") {
			t.Errorf("Root() = %q, want cappy once it exists", dir)
		}
	})
}

// The run store's path is the one this extraction had to leave byte-identical:
// an existing store is on disk under <root>/runs, and a moved resolver that
// shifted it would orphan every run already recorded.
func TestPath(t *testing.T) {
	t.Setenv("CAPPY_DATA_DIR", "/tmp/explicit")

	dir, err := datadir.Path("runs")
	if err != nil {
		t.Fatalf("Path() error = %v, want nil", err)
	}
	if want := filepath.Join("/tmp/explicit", "runs"); dir != want {
		t.Errorf("Path(%q) = %q, want %q", "runs", dir, want)
	}
}

func TestPathCreatesNothing(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CAPPY_DATA_DIR", root)

	if _, err := datadir.Path("intake", "teams"); err != nil {
		t.Fatalf("Path() error = %v, want nil", err)
	}
	if _, err := os.Stat(filepath.Join(root, "intake")); !os.IsNotExist(err) {
		t.Errorf("Stat(intake) error = %v, want it to still not exist", err)
	}
}
