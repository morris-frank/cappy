package fence_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/fence"
)

func TestNew_ResolvesUnderTheWorkspaceFencesDirectory(t *testing.T) {
	f, err := fence.New("/srv/agent/projects", "tasks-tg-18")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	want := filepath.Join("/srv/agent/projects", fence.Dir, "tasks-tg-18")
	if got := f.Path(); got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}
}

// The name reaches cappy from message text. Every one of these placed a run's
// writes outside the workspace's own scratch space, which is the whole reason
// a fence is resolved rather than joined.
func TestNew_RejectsAnyNameThatIsNotOneDirectory(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../escape", "a/b", "/absolute", "trailing/"} {
		t.Run(name, func(t *testing.T) {
			f, err := fence.New("/srv/agent/projects", name)
			if !errors.Is(err, fence.ErrName) {
				t.Fatalf("New(%q) error = %v, want ErrName; fence = %+v", name, err, f)
			}
		})
	}
}

func TestNew_RejectsAnEmptyRoot(t *testing.T) {
	if _, err := fence.New("", "tasks-tg-18"); err == nil {
		t.Error("New with no root = nil error, want a refusal")
	}
}

// Every fence in the one workspace shares one namespace, and it is a directory
// discovery can name and skip rather than a naming convention it has to guess.
func TestRoot_IsOneDirectoryUnderTheRoot(t *testing.T) {
	root := filepath.FromSlash("/srv/agent/projects")

	got := fence.Root(root)
	if want := filepath.Join(root, fence.Dir); got != want {
		t.Errorf("Root() = %q, want %q", got, want)
	}
	if !strings.HasPrefix(got, root+string(filepath.Separator)) {
		t.Errorf("Root() = %q, want it inside %q", got, root)
	}
}
