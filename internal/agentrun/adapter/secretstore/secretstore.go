// Package secretstore is the directory of subscription tokens cappy once
// copied, one JSON file per subscription, owner-only, beside the run log in
// cappy's data root. Nothing writes it since `quota add` went, and nothing
// reads a token from it since its Put and Get went with their last caller;
// `quota` lists its names to report them as orphaned, the
// operator's to delete. A reading only a held token can take is what would
// bring the read and write path back, owner-only checked both ways.
//
// # What owner-only buys, and what it does not, on a shared machine
//
// The file was written 0600 and its directory 0700. That keeps the credential
// away from other accounts on the machine, which is the whole of the
// protection. It buys nothing against root, against a backup that copies the home directory somewhere less careful, or
// against another process running as the same user — and that last one is not
// hypothetical here, because an agent launch IS another process running as the
// same user. On a machine several people share an account on, this store is
// exactly as shared as that account.
//
// That is a real step down from where the credential was copied from: a macOS
// keychain item's ACL is per-application, so it distinguishes processes this
// store cannot. It is traded deliberately, for the thing the ACL costs — a
// read that can raise a GUI dialog no daemon can answer. What would reverse the trade is cappy
// needing to hold a credential on a machine whose account is shared by more
// than one person; the answer there is not a stricter mode, it is a per-user
// store or none.
//
// # On the worker
//
// Cappy keeps no token of its own on a host either. The worker VM's rotation
// is account directories somebody logged into over SSH, on its persistent
// disk, measured as a workstation's are: an expired login is refreshed and its
// rotated token written back to the directory's own .credentials.json, where
// Claude Code keeps it (agentrun's ClaudeUsage). The vendor keys are Secret
// Manager's, read at start by the VM's own identity (cmd/cappy-worker's
// worker_secrets.go), an owner-only worker.env an optional override
// (read by the worker's container). Neither is minted by cappy, and owner-only is still the whole of the protection — which holds
// there because the VM's one account is shared by nobody: OS Login gives each
// person their own, and only the worker's runs the daemon. A second person on
// that account is the per-user-store-or-none case above.
package secretstore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/datadir"
)

const (
	// DirName is where the secrets sit under the data root — a sibling of
	// runs/, which is what "beside the run log" means on disk.
	DirName = "subscriptions"
	suffix  = ".json"
)

// Store is one directory of secrets.
type Store struct{ dir string }

// New holds secrets in dir.
func New(dir string) Store { return Store{dir: dir} }

// Default is the store under cappy's data root.
func Default() (Store, error) {
	dir, err := datadir.Path(DirName)
	if err != nil {
		return Store{}, fmt.Errorf("secretstore: resolve data root: %w", err)
	}
	return New(dir), nil
}

// Names lists what is stored, opening no file: a caller that wants to know
// which subscriptions exist must not have to read a token to find out.
func (s Store) Names(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		// Nothing has been stored yet. That is an empty store and not a fault,
		// and saying so here is what keeps Names from creating the directory.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("secretstore: list %s: %w", s.dir, err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), suffix) {
			continue
		}
		names = append(names, strings.TrimSuffix(entry.Name(), suffix))
	}
	return names, nil
}
