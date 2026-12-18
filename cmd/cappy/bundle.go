package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

// bundleID is Cappy.app's CFBundleIdentifier, bundle/Info.plist's (tested
// equal). The notification centre and every TCC grant are keyed by it, so
// changing it costs every dev their grants.
const bundleID = "com.maurice-frank.cappy"

// inBundle reports whether exe is an app bundle's executable.
func inBundle(exe string) bool {
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	return filepath.Base(macos) == "MacOS" && filepath.Base(contents) == "Contents" &&
		strings.HasSuffix(filepath.Dir(contents), ".app")
}

// bundleLocations are where a dev installs Cappy.app, theirs first.
func bundleLocations(home string) []string {
	return []string{filepath.Join(home, "Applications", "Cappy.app"), "/Applications/Cappy.app"}
}

// deskBinary is the cappy the desk's service runs and `cappy upgrade`
// installs over: live when it is already a bundle's, else an installed
// Cappy.app's, else live. One answer for both, so the plist and the upgrade
// never name two binaries.
func deskBinary(live string, apps []string) string {
	if inBundle(live) {
		return live
	}
	for _, app := range apps {
		exe := filepath.Join(app, "Contents", "MacOS", "cappy")
		if info, err := os.Stat(exe); err == nil && info.Mode().IsRegular() {
			return exe
		}
	}
	return live
}

// mount is one mounted filesystem: what is mounted, and where.
type mount struct{ from, on string }

// originalBundle is where app really lives. Opened quarantined from
// ~/Downloads, Cappy.app runs App-Translocated: a read-only nullfs mount of
// the downloaded bundle at a random path, so moving the running path would
// move nothing. The mount table names the bundle it mounts; app is returned
// as it is when no mount holds it.
func originalBundle(app string, mounts []mount) string {
	for _, m := range mounts {
		if strings.HasPrefix(app, m.on+string(filepath.Separator)) && filepath.Ext(m.from) == ".app" {
			return m.from
		}
	}
	return app
}

// installBundle moves the bundle live runs from into apps[0] when it runs from
// none of apps, so the desk's plist never names a download or a translocated
// path, and returns the installed executable to re-exec from; "" means stay.
// A different Cappy.app already there is a conflict, exit 5, and nothing moves.
// The quarantine is dropped only from the moved bundle, never in place.
func installBundle(live string, apps []string, mounts []mount, unquarantine func(string) error, out io.Writer) (string, error) {
	if !inBundle(live) {
		return "", nil
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(live)))
	if slices.Contains(apps, app) {
		return "", nil
	}
	src, dst := originalBundle(app, mounts), apps[0]
	installed := filepath.Join(dst, "Contents", "MacOS", "cappy")
	switch there, err := os.ReadFile(installed); {
	case err == nil:
		running, err := os.ReadFile(live)
		if err != nil {
			return "", err
		}
		if !bytes.Equal(there, running) {
			return "", cli.NewExitError(cli.ExitConflict, fmt.Errorf(
				"a different Cappy.app is already at %s; quit it and move it to the Bin, or run that one, before installing %s", dst, src))
		}
		cli.Writef(out, "Cappy.app: this one is already at %s; running that\n", dst)
		return installed, nil
	case errors.Is(err, fs.ErrNotExist):
		if _, err := os.Lstat(dst); err == nil {
			return "", cli.NewExitError(cli.ExitConflict, fmt.Errorf(
				"%s is there and is not a Cappy.app this cappy can read; move it aside before installing %s", dst, src))
		}
	default:
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(src, dst); err != nil {
		return "", fmt.Errorf("move Cappy.app into %s: %w", filepath.Dir(dst), err)
	}
	if err := unquarantine(dst); err != nil {
		return "", fmt.Errorf("installed at %s, still quarantined: %w", dst, err)
	}
	cli.Writef(out, "Cappy.app: moved %s to %s\n", src, dst)
	return installed, nil
}
