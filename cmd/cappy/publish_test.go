package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// Render writes what hosted renders for this account into the vault root,
// beside the team checkout and never inside it: the root itself being a git
// checkout is refused before anything is written.
func TestRender_WritesTheHostedVaultIntoTheRoot(t *testing.T) {
	clitest.IsolatedStore(t)
	meeting := sealedNote(intakedomain.SourceKindZotero, "m", "Weekly", "2026-11-10", "words")
	remote := startVaultServe(t, map[string]map[string]any{
		"":   {"reset": true, "cursor": "c1", "files": []any{vaultFile("meetings/Weekly.md", meeting)}},
		"c1": {"since": "c1", "cursor": "c1"},
	})
	t.Setenv(envCorpusURL, remote.base)
	t.Setenv(envCorpusToken, "ada-token")
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "team", ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envVaultDir, root)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "render"}, &stdout, &stderr); code != cli.ExitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != filepath.Join(root, "meetings", "Weekly.md") {
		t.Fatalf("stdout = %q, want the one note written", got)
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "team")); len(entries) != 1 {
		t.Errorf("the team checkout holds %d entries, want only its .git", len(entries))
	}

	stdout.Reset()
	stderr.Reset()
	if code := execute([]string{"capture", "render", "--json"}, &stdout, &stderr); code != cli.ExitOK {
		t.Fatalf("execute(--json) = %d; stderr = %s", code, stderr.String())
	}
	var envelope struct {
		Operation string `json:"operation"`
		Data      struct {
			SchemaVersion int      `json:"schemaVersion"`
			Cursor        string   `json:"cursor"`
			Written       []string `json:"written"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("stdout is not one result: %v\n%s", err, stdout.String())
	}
	if envelope.Operation != "capture-render" || envelope.Data.SchemaVersion != 3 || envelope.Data.Cursor != "c1" || len(envelope.Data.Written) != 0 {
		t.Errorf("envelope = %+v, want capture-render at c1 with nothing new", envelope)
	}

	checkout := t.TempDir()
	if err := os.Mkdir(filepath.Join(checkout, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envVaultDir, checkout)
	if code := execute([]string{"capture", "render"}, &stdout, &stderr); code != cli.ExitConflict {
		t.Fatalf("render into a git checkout = %d, want %d; stderr = %s", code, cli.ExitConflict, stderr.String())
	}
	if entries, _ := os.ReadDir(checkout); len(entries) != 1 {
		t.Errorf("render wrote into a git checkout: %d entries, want only its .git", len(entries))
	}
}

// An unreachable serve is exit 4 and writes nothing.
func TestRender_AnUnreachableServeIsExit4(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv(envCorpusURL, "http://127.0.0.1:1")
	t.Setenv(envCorpusToken, "ada-token")
	root := t.TempDir()
	t.Setenv(envVaultDir, root)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "render"}, &stdout, &stderr); code != cli.ExitDependencyUnavailable {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, cli.ExitDependencyUnavailable, stderr.String())
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("the vault root holds %d entries after a failed sync", len(entries))
	}
}
