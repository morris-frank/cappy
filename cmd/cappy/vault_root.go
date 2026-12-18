package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	teamvault "github.com/morris-frank/cappy/internal/teamvault/app"
	"github.com/morris-frank/cappy/internal/teamvault/domain"
)

// vaultRootFiles is the vault root on disk, its shared files read from the
// team checkout's _root/. A source is copied, never linked, and must be a
// regular file: a symlink in the team repository would otherwise copy
// whatever it points at on this machine.
type vaultRootFiles struct{ root string }

func (v vaultRootFiles) Source(name string) ([]byte, error) {
	path := filepath.Join(v.root, teamDir, domain.RootDir, filepath.FromSlash(name))
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return os.ReadFile(path) //nolint:gosec // a manifest-checked name under the checkout
}

func (v vaultRootFiles) Root(name string) ([]byte, error) {
	return os.ReadFile(v.path(name))
}

func (v vaultRootFiles) WriteRoot(name string, data []byte) error {
	path := v.path(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	return atomicfile.Replace(path, data, 0o600)
}

func (v vaultRootFiles) RemoveRoot(name string) error {
	return os.Remove(v.path(name))
}

func (v vaultRootFiles) path(name string) string {
	return filepath.Join(v.root, filepath.FromSlash(name))
}

// installVaultRoot is one pass after a pull, said in the log.
func installVaultRoot(ctx context.Context, root string) {
	out, err := teamvault.InstallRoot(vaultRootFiles{root: root})
	if len(out.Written) > 0 || len(out.Removed) > 0 {
		slog.InfoContext(ctx, "desk: the team vault's shared files are installed in the vault root",
			"written", out.Written, "removed", out.Removed)
	}
	if err != nil {
		slog.ErrorContext(ctx, "desk: the team vault's shared files were not all installed", "err", err)
	}
}
