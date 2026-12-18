package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

// readPlist decodes the top-level dict of an XML property list into its keys'
// values: a string as itself, a boolean as "true" or "false". Nothing in
// Cappy.app's two plists is nested, so nothing else is needed to read them.
func readPlist(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = false
	got := map[string]string{}
	var key, text string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return got
		}
		if err != nil {
			t.Fatalf("%s is not a plist: %v", path, err)
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			text = ""
		case xml.CharData:
			text += string(tok)
		case xml.EndElement:
			switch tok.Name.Local {
			case "key":
				key = text
			case "string":
				got[key] = text
			case "true", "false":
				got[key] = tok.Name.Local
			}
		}
	}
}

// The bundle is what macOS reads an identity from: the notification centre
// and every TCC grant are keyed by this identifier. No version, as Info.plist's comment says
// why: `cappy upgrade` now replaces the bundle whole, so the seal no longer
// demands it.
func TestInfoPlistNamesCappysIdentityAndNoVersion(t *testing.T) {
	info := readPlist(t, filepath.Join("bundle", "Info.plist"))
	for key, want := range map[string]string{
		"CFBundleIdentifier":  bundleID,
		"CFBundleExecutable":  "cappy",
		"CFBundlePackageType": "APPL",
		"CFBundleName":        "Cappy",
		"LSUIElement":         "true",
	} {
		if info[key] != want {
			t.Errorf("Info.plist %s = %q, want %q", key, info[key], want)
		}
	}
	if _, ok := info["NSAudioCaptureUsageDescription"]; ok {
		t.Error("Info.plist asks for system audio, which nothing in cappy captures")
	}
	for _, key := range []string{"CFBundleVersion", "CFBundleShortVersionString"} {
		if _, ok := info[key]; ok {
			t.Errorf("Info.plist carries %s, which nobody has chosen to add", key)
		}
	}
}

func TestOnlyABundlesExecutableIsInABundle(t *testing.T) {
	for exe, want := range map[string]bool{
		"/Applications/Cappy.app/Contents/MacOS/cappy":         true,
		"/Users/x/Applications/Cappy.app/Contents/MacOS/cappy": true,
		"/Users/x/bin/cappy":                                   false,
		"/Users/x/Contents/MacOS/cappy":                        false,
		"/Applications/Cappy.app/Contents/cappy":               false,
	} {
		if got := inBundle(exe); got != want {
			t.Errorf("inBundle(%q) = %v, want %v", exe, got, want)
		}
	}
}

// An unbundled cappy installing the desk while Cappy.app is installed points
// the service, and so `cappy upgrade`, at the bundle: the grants and the
// notification centre are the bundle's, and a plist naming ~/bin/cappy would
// run a desk with neither.
func TestTheDeskRunsTheInstalledBundle(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "Applications", "Cappy.app")
	exe := filepath.Join(app, "Contents", "MacOS", "cappy")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "nowhere", "Cappy.app")

	if got := deskBinary("/Users/x/bin/cappy", []string{missing, app}); got != exe {
		t.Errorf("unbundled with Cappy.app installed: %q, want %q", got, exe)
	}
	if got := deskBinary("/Users/x/bin/cappy", []string{missing}); got != "/Users/x/bin/cappy" {
		t.Errorf("unbundled with no Cappy.app: %q, want this binary", got)
	}
	other := "/Volumes/x/Cappy.app/Contents/MacOS/cappy"
	if got := deskBinary(other, []string{app}); got != other {
		t.Errorf("already bundled: %q, want the bundle it runs from", got)
	}
}

// fakeBundle writes a Cappy.app at app whose executable holds body, and
// returns that executable.
func fakeBundle(t *testing.T, app, body string) string {
	t.Helper()
	exe := filepath.Join(app, "Contents", "MacOS", "cappy")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

// A Cappy.app opened from Downloads runs translocated, at a path nobody chose;
// setup moves the downloaded bundle the mount names into ~/Applications, and
// only then drops its quarantine, so the desk's plist names the installed one.
func TestSetupMovesATranslocatedDownloadIntoApplications(t *testing.T) {
	dir := t.TempDir()
	downloaded := filepath.Join(dir, "Downloads", "Cappy.app")
	fakeBundle(t, downloaded, "cappy")
	translocation := filepath.Join(dir, "AppTranslocation", "5A1B")
	live := fakeBundle(t, filepath.Join(translocation, "d", "Cappy.app"), "cappy")
	apps := []string{filepath.Join(dir, "Applications", "Cappy.app"), filepath.Join(dir, "nowhere", "Cappy.app")}

	var cleared []string
	unquarantine := func(app string) error {
		if _, err := os.Stat(app); err != nil {
			t.Errorf("quarantine dropped before the move: %v", err)
		}
		cleared = append(cleared, app)
		return nil
	}
	got, err := installBundle(live, apps, []mount{{from: downloaded, on: translocation}}, unquarantine, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(apps[0], "Contents", "MacOS", "cappy"); got != want {
		t.Errorf("re-exec from %q, want %q", got, want)
	}
	if _, err := os.Stat(downloaded); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the download is still in Downloads: %v", err)
	}
	if len(cleared) != 1 || cleared[0] != apps[0] {
		t.Errorf("quarantine dropped from %v, want the installed bundle alone", cleared)
	}
}

func TestSetupRefusesWhenADifferentCappyIsInstalled(t *testing.T) {
	dir := t.TempDir()
	downloaded := filepath.Join(dir, "Downloads", "Cappy.app")
	live := fakeBundle(t, downloaded, "new cappy")
	installed := filepath.Join(dir, "Applications", "Cappy.app")
	fakeBundle(t, installed, "old cappy")

	_, err := installBundle(live, []string{installed}, nil, func(string) error { return nil }, io.Discard)
	if code := cli.ExitCode(context.Background(), err); code != cli.ExitConflict {
		t.Fatalf("exit %d (%v), want 5", code, err)
	}
	if !strings.Contains(err.Error(), installed) {
		t.Errorf("the refusal does not say where: %v", err)
	}
	if _, err := os.Stat(downloaded); err != nil {
		t.Errorf("the refusal moved the download: %v", err)
	}
}

func TestSetupLeavesAnInstalledOrUnbundledCappyWhereItIs(t *testing.T) {
	dir := t.TempDir()
	installed := filepath.Join(dir, "Applications", "Cappy.app")
	exe := fakeBundle(t, installed, "cappy")
	never := func(string) error { t.Error("quarantine touched"); return nil }
	for _, live := range []string{exe, filepath.Join(dir, "bin", "cappy")} {
		if got, err := installBundle(live, []string{installed}, nil, never, io.Discard); got != "" || err != nil {
			t.Errorf("installBundle(%q) = %q, %v; want it left where it is", live, got, err)
		}
	}
}

// Finder and the notification centre draw Cappy.app's icon from the file
// Info.plist names in Resources; bundle.sh must carry it under the signature,
// which it verifies before answering.
func TestTheBuiltBundleNamesAndCarriesItsIcon(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("bundle.sh signs with codesign, macOS's alone")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "cappy")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join("..", "..", "scripts", "bundle.sh"), exe, dir)
	cmd.Env = append(os.Environ(), "CODESIGN_IDENTITY=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bundle.sh: %v\n%s", err, out)
	}
	contents := filepath.Join(dir, "Cappy.app", "Contents")
	name := readPlist(t, filepath.Join(contents, "Info.plist"))["CFBundleIconFile"]
	if name == "" {
		t.Fatal("Info.plist names no CFBundleIconFile")
	}
	got, err := os.ReadFile(filepath.Join(contents, "Resources", name+".icns"))
	if err != nil {
		t.Fatalf("the bundle does not carry its icon: %v", err)
	}
	want, err := os.ReadFile(filepath.Join("bundle", "AppIcon.icns"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("the bundle's icon is not cmd/cappy/bundle/AppIcon.icns")
	}
}
