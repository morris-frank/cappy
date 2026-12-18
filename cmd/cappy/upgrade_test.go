package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/blake2b"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/selfupdate"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// A release as the worker serves it, each file the workflow published at
// /v1/release/<file> to the dev's IAP bearer, signed by the key cappy carries:
// testdata/release was signed with release-signing.key, so this also proves
// the embedded key is the one CI signs with and the format is minisign's own.
func servedRelease(t *testing.T, edit func(files map[string][]byte)) string {
	t.Helper()
	files := map[string][]byte{}
	for name, file := range map[string]string{
		selfupdate.ManifestName:  "SHA256SUMS",
		selfupdate.SignatureName: "SHA256SUMS.minisig",
		releaseAsset():           "asset",
	} {
		body, err := os.ReadFile(filepath.Join("testdata", "release", file))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = body
	}
	if edit != nil {
		edit(files)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer iap" {
			http.Error(w, `{"error":"unverified"}`, http.StatusUnauthorized)
			return
		}
		body, ok := files[strings.TrimPrefix(r.URL.Path, "/v1/release/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

type ranChecker struct{ ran []string }

func (c *ranChecker) Check(_ context.Context, path string) error {
	c.ran = append(c.ran, path)
	return nil
}

type signalled struct {
	pidFiles []string
	err      error
}

func (s *signalled) signal(pidFile string) (int, error) {
	s.pidFiles = append(s.pidFiles, pidFile)
	return 4242, s.err
}

func testUpgrade(t *testing.T, base string) (deskUpgrade, *ranChecker, *signalled) {
	t.Helper()
	return testUpgradeAt(t, base, filepath.Join(t.TempDir(), "cappy"))
}

func testUpgradeAt(t *testing.T, base, live string) (deskUpgrade, *ranChecker, *signalled) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(live), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(live, []byte("the old cappy"), 0o755); err != nil {
		t.Fatal(err)
	}
	check, sig := &ranChecker{}, &signalled{}
	w, err := newWorker(func(name string) string {
		return map[string]string{envWorkerURL: base, envWorkerToken: "iap"}[name]
	})
	if err != nil {
		t.Fatal(err)
	}
	u, err := deskUpgradeFor(t.Context(), w, live, filepath.Join(t.TempDir(), deskPIDFile))
	if err != nil {
		t.Fatal(err)
	}
	u.svc.Check = check
	u.signal = sig.signal
	return u, check, sig
}

// signedRelease serves files under a manifest signed by a key made for the
// test, as minisign 0.11 signs by default, and answers the key's public half.
func signedRelease(t *testing.T, files map[string][]byte) (url, key string) {
	t.Helper()
	pub, sec, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	id := []byte("testkey!")
	var manifest strings.Builder
	for name, body := range files {
		sum := sha256.Sum256(body)
		fmt.Fprintf(&manifest, "%s  %s\n", hex.EncodeToString(sum[:]), name)
	}
	hash := blake2b.Sum512([]byte(manifest.String()))
	sig := ed25519.Sign(sec, hash[:])
	trusted := "timestamp:1 file:SHA256SUMS"
	global := ed25519.Sign(sec, append(append([]byte{}, sig...), trusted...))
	files[selfupdate.ManifestName] = []byte(manifest.String())
	files[selfupdate.SignatureName] = []byte("untrusted comment: test\n" +
		base64.StdEncoding.EncodeToString(append(append([]byte("ED"), id...), sig...)) + "\n" +
		"trusted comment: " + trusted + "\n" + base64.StdEncoding.EncodeToString(global) + "\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[strings.TrimPrefix(r.URL.Path, "/v1/release/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server.URL, base64.StdEncoding.EncodeToString(append(append([]byte("Ed"), id...), pub...))
}

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range files {
		h := &zip.FileHeader{Name: name}
		h.SetMode(0o755)
		f, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A Developer ID signature seals the bundle with its executable, so inside
// Cappy.app the upgrade replaces the whole app — checked before the swap, the
// old one kept beside it — and never the executable alone.
func TestUpgradeInABundleReplacesTheWholeApp(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "Cappy.app", "Contents", "MacOS", "cappy")
	base, key := signedRelease(t, map[string][]byte{
		releaseAsset(): []byte("the bare new cappy"),
		appAsset(): zipOf(t, map[string]string{
			"Cappy.app/Contents/MacOS/cappy":   "the new cappy",
			"Cappy.app/Contents/Info.plist":    "plist",
			"Cappy.app/Contents/CodeResources": "seal",
		}),
	})
	u, check, sig := testUpgradeAt(t, base, live)
	u.release.PublicKey, u.app.PublicKey = key, key
	if err := os.WriteFile(filepath.Join(dir, "Cappy.app", "Contents", "Info.plist"), []byte("old plist"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := u.run(context.Background(), &bytes.Buffer{}); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if got, _ := os.ReadFile(live); string(got) != "the new cappy" {
		t.Errorf("live cappy = %q, want the app's", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "Cappy.app", "Contents", "CodeResources")); string(got) != "seal" {
		t.Errorf("CodeResources = %q, want the new app's seal", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, prevApp, "Contents", "MacOS", "cappy")); string(got) != "the old cappy" {
		t.Errorf("%s holds %q, want the replaced app", prevApp, got)
	}
	if len(check.ran) != 1 || strings.HasPrefix(check.ran[0], filepath.Dir(live)) {
		t.Errorf("checked %v, want the candidate checked once before it replaced the live app", check.ran)
	}
	if len(sig.pidFiles) != 1 {
		t.Errorf("signalled %v, want the desk handed over", sig.pidFiles)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("beside the app: %v, want Cappy.app and %s alone", entries, prevApp)
	}
}

func TestUpgradeInstallsTheSignedReleaseAndHandsTheDeskOver(t *testing.T) {
	u, check, sig := testUpgrade(t, servedRelease(t, nil))
	var out bytes.Buffer

	if err := u.run(context.Background(), &out); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	want, _ := os.ReadFile(filepath.Join("testdata", "release", "asset"))
	if got, _ := os.ReadFile(u.svc.Live); !bytes.Equal(got, want) {
		t.Errorf("live cappy = %q, want the released asset", got)
	}
	if len(check.ran) != 1 {
		t.Errorf("the candidate was checked %d times, want once", len(check.ran))
	}
	if len(sig.pidFiles) != 1 || !strings.Contains(out.String(), "handed pid 4242 over") {
		t.Errorf("signalled %v, said %q; want the desk handed over", sig.pidFiles, out.String())
	}
}

func TestUpgradeRefusesAReleaseItCannotVouchForAndRunsNothing(t *testing.T) {
	cases := map[string]struct {
		edit func(map[string][]byte)
		want error
	}{
		"tampered asset": {
			edit: func(f map[string][]byte) { f[releaseAsset()] = []byte("#!/bin/sh\necho not the release\n") },
			want: selfupdate.ErrWrongDigest,
		},
		"unsigned manifest": {
			edit: func(f map[string][]byte) { delete(f, selfupdate.SignatureName) },
			want: selfupdate.ErrUnsigned,
		},
		"manifest rewritten for a tampered asset": {
			edit: func(f map[string][]byte) {
				f[releaseAsset()] = []byte("tampered")
				f[selfupdate.ManifestName] = []byte(strings.Repeat("0", 64) + "  " + releaseAsset() + "\n")
			},
			want: selfupdate.ErrUnsigned,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			u, check, sig := testUpgrade(t, servedRelease(t, c.edit))

			err := u.run(context.Background(), &bytes.Buffer{})
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if code := cli.ExitCode(context.Background(), err); code != cli.ExitCapabilityFailure {
				t.Errorf("exit %d, want %d", code, cli.ExitCapabilityFailure)
			}
			if len(check.ran) != 0 || len(sig.pidFiles) != 0 {
				t.Errorf("ran %v and signalled %v for a refused release", check.ran, sig.pidFiles)
			}
			if got, _ := os.ReadFile(u.svc.Live); string(got) != "the old cappy" {
				t.Errorf("live cappy = %q, want it untouched", got)
			}
		})
	}
}

func TestUpgradeWithNoReleaseToReachIsADependency(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	u, _, _ := testUpgrade(t, server.URL)

	err := u.run(context.Background(), &bytes.Buffer{})
	if code := cli.ExitCode(context.Background(), err); code != cli.ExitDependencyUnavailable {
		t.Errorf("err = %v (exit %d), want exit %d", err, code, cli.ExitDependencyUnavailable)
	}
}

// The installed release is current: nothing is staged, run or handed over.
func TestUpgradeOfTheInstalledReleaseIsANoOp(t *testing.T) {
	asset, err := os.ReadFile(filepath.Join("testdata", "release", "asset"))
	if err != nil {
		t.Fatal(err)
	}
	u, check, sig := testUpgrade(t, servedRelease(t, nil))
	if err := os.WriteFile(u.svc.Live, asset, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := u.run(context.Background(), &bytes.Buffer{}); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if len(check.ran) != 0 || len(sig.pidFiles) != 0 {
		t.Errorf("ran %v and signalled %v for the release already installed", check.ran, sig.pidFiles)
	}
	if _, err := os.Stat(u.svc.Previous()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a previous cappy was kept: %v", err)
	}
}

func TestTheDeskUpgradesShortlyAfterStartThenOnceADay(t *testing.T) {
	var daily upgradeDaily
	start := time.Date(2026, 10, 4, 9, 0, 0, 0, time.Local)
	for _, step := range []struct {
		at   time.Time
		want bool
	}{
		{start, true},
		{start.Add(time.Minute), false},
		{start.Add(23 * time.Hour), false},
		{start.Add(24 * time.Hour), true},
		{start.Add(25 * time.Hour), false},
	} {
		if got := daily.due(step.at); got != step.want {
			t.Errorf("due(%s) = %v, want %v", step.at.Format(time.DateTime), got, step.want)
		}
	}
}

// A refused release is said in the menu, and the next upgrade that succeeds
// takes it back.
func TestAFailedUpgradeIsSaidInTheMenuUntilOneSucceeds(t *testing.T) {
	capturedLog(t)
	said := &upgradeSaid{}
	menu := said.with(func() menubar.Desk { return menubar.Desk{} })

	refused, _, _ := testUpgrade(t, servedRelease(t, func(f map[string][]byte) { delete(f, selfupdate.SignatureName) }))
	said.tried(t.Context(), refused.run(t.Context(), io.Discard))
	if got := menu().UpdateFailed; got != "release not signed" {
		t.Errorf("after a refused release, UpdateFailed = %q", got)
	}

	ok, _, _ := testUpgrade(t, servedRelease(t, nil))
	said.tried(t.Context(), ok.run(t.Context(), io.Discard))
	if got := menu().UpdateFailed; got != "" {
		t.Errorf("after an upgrade, UpdateFailed = %q, want it cleared", got)
	}
}

// A local install's `git describe` version is a dev build too: the desk's
// daily upgrade would otherwise swap it for the release a minute after start.
func TestOnlyAReleasesVersionUpgradesItself(t *testing.T) {
	for v, want := range map[string]bool{"3.115.0": true, "dev": false, "3.115.0-2-g50bb9301": false, "3.115.0-dirty": false} {
		if got := releaseBuild(v); got != want {
			t.Errorf("releaseBuild(%q) = %v, want %v", v, got, want)
		}
	}
}
