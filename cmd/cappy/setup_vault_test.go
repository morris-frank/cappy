package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Setup hands the root's Obsidian settings to the team's own vault-setup,
// unattended: everything on but the terminal themes, which reach past the vault.
func TestSetupRunsTheTeamsVaultSetupUnattended(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	root := t.TempDir()
	writeFile(t, filepath.Join(root, teamDir, ".bin", "vault-setup"),
		"import sys, pathlib\npathlib.Path(sys.argv[0]).parent.parent.parent.joinpath('args').write_text(' '.join(sys.argv[1:]))\n")

	var out bytes.Buffer
	setupVaultSettings(t.Context(), root, &out, &out)
	got, err := os.ReadFile(filepath.Join(root, "args"))
	if err != nil {
		t.Fatalf("vault-setup never ran: %v\n%s", err, out.String())
	}
	if want := "--root " + root + " --yes --no-term"; string(got) != want {
		t.Errorf("vault-setup ran with %q, want %q", got, want)
	}
}

// A checkout without the script, or a desk without python3, skips the step
// and says how to do it later; setup goes on.
func TestSetupSaysVaultSettingsSkippedWithoutTheScript(t *testing.T) {
	var out bytes.Buffer
	setupVaultSettings(t.Context(), t.TempDir(), &out, &out)
	if !strings.Contains(out.String(), "vault settings: skipped") {
		t.Errorf("setup never said the vault settings were skipped:\n%s", out.String())
	}
}
