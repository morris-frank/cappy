// Package datadir resolves cappy's single on-disk data root, and the
// subdirectories each capability owns beneath it.
//
// It was runstore.DefaultDir until the meeting slice needed the same root for
// intake bytes and the meeting store. Resolving the root is
// not the run store's job — it happened to be the first thing that needed one —
// and a second copy of the environment lookup is how two capabilities come to
// disagree about where cappy's data lives.
//
// One data root, so the retired daemon's own data-dir variable is deliberately
// not read. The daemon resolved its root from a second copy of
// this lookup that lived beside its task queue; that copy does not travel with
// the code it belongs to, for the reason in the paragraph above. The
// consequence is a deployment one and belongs with the service templates rather
// than here: a host that set that variable to a volume must set CAPPY_DATA_DIR
// to the same path, because otherwise nothing fails — cappy simply starts a
// fresh, empty root under ~/.local/share/mario and the volume goes unread.
//
// The templates now carry it, and cmd/cappy-worker's TestEveryDeploymentPathNamesTheDataRoot
// is what keeps them carrying it. They did not from the commit that dropped the
// duplicate resolver until the one that added that test: this paragraph named an
// owner and no unit was that owner, and .env.example named
// neither.
package datadir

import (
	"fmt"
	"os"
	"path/filepath"
)

// EnvRoot names the environment variable Root reads. It is exported because a
// deployment has to set it and nothing about a host says so: .env.example
// carries it, and cmd/cappy-worker's service template test asserts it still does by this name rather than by a copy of it.
const EnvRoot = "CAPPY_DATA_DIR"

// Root resolves the data root from the environment:
//
//	$CAPPY_DATA_DIR, else $XDG_DATA_HOME/cappy, else ~/.local/share/cappy
//
// A root still named cappy there, and none named cappy, is answered instead,
// so a desk set up before the rename keeps its state until it is moved.
//
// The root is global rather than per-project on purpose. Runs and captures are
// keyed by content, and the same file is routinely reachable from more than one
// working directory; a per-project root would fragment one artifact's history by
// where the terminal happened to be. CAPPY_DATA_DIR exists so a caller that
// genuinely wants isolation — tests above all — can have it.
func Root() (string, error) {
	if dir := os.Getenv(EnvRoot); dir != "" {
		return dir, nil
	}
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("datadir: resolve home directory: %w", err)
		}
		base = filepath.Join(home, ".local", "share")
	}
	root := filepath.Join(base, "cappy")
	if _, err := os.Stat(root); os.IsNotExist(err) {
		if info, err := os.Stat(filepath.Join(base, "mario")); err == nil && info.IsDir() {
			return filepath.Join(base, "mario"), nil
		}
	}
	return root, nil
}

// Path joins parts onto the resolved root. It creates nothing: a caller that
// writes decides when a directory should come into existence, and a caller that
// only reads must not bring one into being by asking where it would be.
func Path(parts ...string) (string, error) {
	root, err := Root()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{root}, parts...)...), nil
}
