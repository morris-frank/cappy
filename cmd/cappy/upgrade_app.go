package main

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/selfupdate"
)

// appAsset is the release's notarised Cappy.app, which a bundle install takes
// whole.
func appAsset() string { return "Cappy-" + runtime.GOOS + "-" + runtime.GOARCH + ".zip" }

// prevApp is where the replaced Cappy.app is kept for a rollback: beside it,
// hidden, so Launchpad does not list two.
const prevApp = ".Cappy.app.prev"

// installApp replaces the Cappy.app around live with the release's. A
// Developer ID signature seals the bundle's resources into its executable, so
// a new executable inside an old bundle is killed at exec: v3.32.0's upgrade
// staged the bare cappy and macOS refused it.
func (u deskUpgrade) installApp(ctx context.Context, live string) error {
	app := filepath.Dir(filepath.Dir(filepath.Dir(live)))
	staging := filepath.Join(filepath.Dir(app), ".cappy-upgrade")
	if err := os.RemoveAll(staging); err != nil {
		return err
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(staging) }()

	archive := filepath.Join(staging, appAsset())
	if _, err := u.app.Stage(ctx, archive); err != nil {
		return stageError(err)
	}
	if err := unzip(archive, staging); err != nil {
		return err
	}
	candidate := filepath.Join(staging, "Cappy.app")
	if err := u.svc.Check.Check(ctx, filepath.Join(candidate, "Contents", "MacOS", filepath.Base(live))); err != nil {
		return fmt.Errorf("%w: %w", selfupdate.ErrUnusable, err)
	}

	prev := filepath.Join(filepath.Dir(app), prevApp)
	if err := os.RemoveAll(prev); err != nil {
		return err
	}
	if err := os.Rename(app, prev); err != nil {
		return err
	}
	if err := os.Rename(candidate, app); err != nil {
		_ = os.Rename(prev, app)
		return err
	}
	return nil
}

// unzip extracts the release's archive under dir in Go and not through ditto,
// which would be a twenty-sixth process: Cappy.app holds plain files and
// directories alone, its notarisation ticket stapled inside Contents.
func unzip(archive, dir string) error {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	for _, f := range r.File {
		path := filepath.Join(dir, f.Name)
		if !strings.HasPrefix(path, filepath.Clean(dir)+string(os.PathSeparator)) {
			return fmt.Errorf("upgrade: %s escapes the archive", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := extract(f, path); err != nil {
			return err
		}
	}
	return nil
}

func extract(f *zip.File, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}
