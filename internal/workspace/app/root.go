package app

import (
	"os"
	"path/filepath"
)

// EnvRoot overrides the one directory the workspace is walked from. It is
// optional; $HOME/code is the default.
//
// It is the whole of the workspace's configuration. There is no list of
// members to go with it: which repositories are in the workspace is answered
// by walking, so a repository nobody has ever named still reaches the board.
// A list of places would be a second thing to keep true, and it goes wrong
// silently. The walk is bounded-depth and finds repositories flat or nested,
// and a repository's name is where it sits under the root rather than an owner
// and a name, because a root is not obliged to have a level of owners.
//
// It is exported alongside Root for the reason datadir.EnvRoot is: a deployment
// has to set it and nothing about a host says so, and cmd/cappy-worker's service
// template test asserts the unit files still name it by this name rather than
// by a copy of it.
const EnvRoot = "CAPPY_WORKSPACE_ROOT"

// Root resolves the workspace root from the environment: $CAPPY_WORKSPACE_ROOT,
// else $HOME/code.
//
// It lives beside discover rather than at a composition root because there is
// more than one binary that walks the workspace — cmd/cappy-worker's board, dispatch
// and serve API, and cmd/cappy's desk plan — and two `main` packages each
// resolving it independently is exactly the second setting AGENTS.md says must
// not exist, arriving by copy rather than by configuration. Discover's own
// input is still only the root, so nothing about the walk learns where the root
// came from.
func Root() string {
	if root := os.Getenv(EnvRoot); root != "" {
		return root
	}
	home, err := os.UserHomeDir()
	if err != nil {
		// A process with no resolvable home has no $HOME/code to default to;
		// the relative path fails visibly at the walk rather than silently
		// here.
		return "code"
	}
	return filepath.Join(home, "code")
}
