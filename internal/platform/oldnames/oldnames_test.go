package oldnames_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/oldnames"
)

// The fallback came in 3.133.0. It may go only once the worker's release log
// ("release: a file served") shows every desk on 3.133.0 or later, which no
// version number predicts: releases land several a day, desks upgrade daily.
// 3.150.0 is a backstop so the fallback cannot outlive that gate unnoticed,
// not the gate itself. Delete the package, its callers and this test then.
func TestTheFallbackIsGoneByItsRelease(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", ".release-please-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]string
	if err := json.Unmarshal(b, &manifest); err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(manifest["."], ".")
	major, _ := strconv.Atoi(parts[0])
	minor, _ := strconv.Atoi(parts[1])
	if major > 3 || minor >= 150 {
		t.Fatalf("release %s still carries the MARIO_ fallback and the ~/.config/mario move: delete internal/platform/oldnames", manifest["."])
	}
}

func TestBridgeReadsMarioAsCappyAndANewNameWins(t *testing.T) {
	env := map[string]string{"MARIO_WORKER_URL": "old", "MARIO_VAULT_DIR": "old", "CAPPY_VAULT_DIR": "new", "MARIO_POLTERGUST_HTTP_ADDR": "0.0.0.0", "HOME": "/h"}
	var environ []string
	for k, v := range env {
		environ = append(environ, k+"="+v)
	}
	err := oldnames.Bridge(environ, func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		func(k, v string) error { env[k] = v; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if env["CAPPY_WORKER_URL"] != "old" || env["CAPPY_VAULT_DIR"] != "new" || env["CAPPY_CORPUS_HTTP_ADDR"] != "0.0.0.0" || len(env) != 7 {
		t.Errorf("env = %v, want CAPPY_WORKER_URL filled and CAPPY_VAULT_DIR kept", env)
	}
}

func TestMoveDeskRenamesTheRolesFilesAndKeepsTheirMode(t *testing.T) {
	home := t.TempDir()
	old := filepath.Join(home, ".config", "mario")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"rosalina.env":   "MARIO_SLACK_TOKEN=x\n",
		"poltergust.env": "  MARIO_ZOTERO_API_KEY=y=z\n# MARIO_ kept in a comment\nOTHER=1",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(old, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	share := filepath.Join(home, ".local", "share", "mario")
	if err := os.MkdirAll(share, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := oldnames.MoveDesk(home); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"worker.env": "CAPPY_SLACK_TOKEN=x\n",
		"corpus.env": "  CAPPY_ZOTERO_API_KEY=y=z\n# MARIO_ kept in a comment\nOTHER=1",
	} {
		path := filepath.Join(home, ".config", "cappy", name)
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want %q", name, got, err, want)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v (%v), want 0600", name, info.Mode().Perm(), err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "share", "cappy")); err != nil {
		t.Errorf("the data root did not move: %v", err)
	}
	if got := oldnames.EnvFiles(home, "worker.env"); got[1] != filepath.Join(old, "rosalina.env") {
		t.Errorf("EnvFiles = %v, want the old name in the old directory after the new", got)
	}
}

// A worker host already has a worker.env, its container's, beside
// rosalina.env: neither overwrites the other.
func TestMoveDeskKeepsAWorkerEnvAlreadyThere(t *testing.T) {
	home := t.TempDir()
	old := filepath.Join(home, ".config", "mario")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"rosalina.env": "MARIO_A=1\n", "worker.env": "MARIO_B=2\n"} {
		if err := os.WriteFile(filepath.Join(old, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := oldnames.MoveDesk(home); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"rosalina.env": "CAPPY_A=1\n", "worker.env": "CAPPY_B=2\n"} {
		if got, err := os.ReadFile(filepath.Join(home, ".config", "cappy", name)); err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
}

// A config directory terraform already moved, leaving the old one a symlink
// to it, is moved no further.
func TestMoveDeskLeavesAMovedHostAlone(t *testing.T) {
	home := t.TempDir()
	cappy := filepath.Join(home, ".config", "cappy")
	if err := os.MkdirAll(cappy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cappy, filepath.Join(home, ".config", "mario")); err != nil {
		t.Fatal(err)
	}
	if err := oldnames.MoveDesk(home); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(filepath.Join(home, ".config", "mario")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the old directory's symlink was touched: %v", err)
	}
}
