// Package fence names the one directory inside the workspace that agent runs
// write in.
//
// It sits in internal/platform because two bounded contexts pull on it from
// opposite sides and neither may hold it for the other: internal/workspace
// discovery must refuse to walk the directory, internal/agentrun must create
// inside it, and `foreign-workspace-internals` denies internal/workspace/domain
// to everything outside that context — contexts collaborate through application
// APIs, never another's domain types. A rule shared by two contexts and owned by
// neither is what internal/platform means here, which is the same reading okf
// and console arrived at. The rejected alternative was passing the destination
// down from cmd/cappy-worker: it would leave the location rule stated nowhere, so the
// two halves could drift apart silently and the walk would go back to reporting
// a fence as a project — which is the exact failure this package exists to make
// impossible by construction.
//
// agentrun's WorktreeCreator cuts every task worktree inside the fences
// directory, and the work loop's wave every lane's. Enforced by New's refusal
// of any name that is not a single directory, and by each half's tests, in
// internal/agentrun/adapter and internal/workspace/app.
package fence

import (
	"errors"
	"fmt"
	"path/filepath"
)

// Dir is the one directory inside the workspace that agent runs may write in,
// and the only child of the workspace root repository discovery refuses to
// walk.
//
// It is named rather than hidden on purpose. A fence used to be cut as a
// sibling of the repositories it came from — `tasks-tg-18` sitting beside
// fourteen projects — so one namespace held both projects and scratch space and
// the workspace walk reported a task worktree as a project. Giving fences a
// directory of their own makes that impossible by construction rather than by a
// dot prefix that any other tool could also claim.
const Dir = "fences"

// ErrName is returned for a name that is not a single directory, which is every
// name that could place a fence outside the workspace's fences directory. A
// fence name reaches cappy from message text.
var ErrName = errors.New("fence: name must be a single directory")

// Fence is a working directory inside the one workspace that an agent run
// owns. It is a value, not a directory that exists: a Fence says where a run
// may write, and the caller about to launch is what creates it.
//
// The validation is the point. A fence name reaches cappy from a message an
// agent or a person wrote, and a name containing a separator or a parent
// reference would place the run's writes anywhere on the host. New is therefore
// the only way to obtain one, and it resolves against the workspace root the
// operator configured rather than against anything in the message.
//
// Deliberately absent: nothing here prunes or lists a fence. A run that ended
// leaves its worktree behind for the operator to read, and reclaiming one is a
// decision about when a finished run stops being evidence — which nothing has
// made. What would bring it back is a caller that needs to reclaim space
// without being asked.
type Fence struct {
	root string
	name string
}

// New resolves name to a fence under root's fences directory, refusing any name
// that would escape it.
func New(root, name string) (Fence, error) {
	if root == "" {
		return Fence{}, errors.New("fence: no workspace root")
	}
	if name == "" || name == "." || name == ".." || name != filepath.Base(name) {
		return Fence{}, fmt.Errorf("%w, got %q", ErrName, name)
	}
	return Fence{root: root, name: name}, nil
}

// Path is where the fence lives, always inside Root of the workspace it was
// resolved against.
func (f Fence) Path() string { return filepath.Join(Root(f.root), f.name) }

// Root is the directory fences live in for the workspace rooted at root.
// Repository discovery skips exactly this path — not every directory named
// "fences", which under an owner directory is somebody's actual project.
func Root(root string) string { return filepath.Join(root, Dir) }
