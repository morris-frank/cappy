package main

import (
	"os"
	"path/filepath"
	"testing"

	teamvault "github.com/morris-frank/cappy/internal/teamvault/app"
)

// rootFixture is a vault root whose team checkout carries _root/ with the
// given manifest and files.
func rootFixture(t *testing.T, manifest string, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	shared := filepath.Join(root, teamDir, "_root")
	writeFile(t, filepath.Join(shared, "MANIFEST"), manifest)
	for name, body := range files {
		writeFile(t, filepath.Join(shared, filepath.FromSlash(name)), body)
	}
	return root
}

func installRoot(t *testing.T, root string) teamvault.RootOutcome {
	t.Helper()
	out, err := teamvault.InstallRoot(vaultRootFiles{root: root})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func readRoot(t *testing.T, root, name string) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if os.IsNotExist(err) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data), true
}

func TestAFreshRootReceivesTheListedFiles(t *testing.T) {
	root := rootFixture(t, ".obsidian/app.json\n.claude/skills/note/SKILL.md\nAGENTS.md\n", map[string]string{
		".obsidian/app.json":           `{"theme":"obsidian"}`,
		".claude/skills/note/SKILL.md": "# note\n",
		"AGENTS.md":                    "read team/ first\n",
		"unlisted.md":                  "never installed\n",
	})
	installRoot(t, root)
	for name, want := range map[string]string{
		".obsidian/app.json": `{"theme":"obsidian"}`, ".claude/skills/note/SKILL.md": "# note\n", "AGENTS.md": "read team/ first\n",
	} {
		if got, ok := readRoot(t, root, name); !ok || got != want {
			t.Errorf("%s = %q, %v; want %q", name, got, ok, want)
		}
		if info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name))); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s is not a copy: %v", name, err)
		}
	}
	if _, ok := readRoot(t, root, "unlisted.md"); ok {
		t.Error("an unlisted file was installed")
	}
}

func TestAnUpdatedFileIsReplacedAndALocalEditOverwritten(t *testing.T) {
	root := rootFixture(t, "AGENTS.md\nCLAUDE.md\n", map[string]string{"AGENTS.md": "v1\n", "CLAUDE.md": "same\n"})
	installRoot(t, root)
	writeFile(t, filepath.Join(root, teamDir, "_root", "AGENTS.md"), "v2\n")
	writeFile(t, filepath.Join(root, "CLAUDE.md"), "edited here\n")
	out := installRoot(t, root)
	if got, _ := readRoot(t, root, "AGENTS.md"); got != "v2\n" {
		t.Errorf("AGENTS.md = %q, want the update", got)
	}
	if got, _ := readRoot(t, root, "CLAUDE.md"); got != "same\n" {
		t.Errorf("CLAUDE.md = %q, want the team's copy over the local edit", got)
	}
	if len(out.Written) != 2 {
		t.Errorf("Written = %v", out.Written)
	}
	if again := installRoot(t, root); len(again.Written) != 0 || len(again.Removed) != 0 {
		t.Errorf("an unchanged pass wrote %v and removed %v", again.Written, again.Removed)
	}
}

func TestAnUnlistedFileInObsidianIsUntouched(t *testing.T) {
	root := rootFixture(t, ".obsidian/app.json\n", map[string]string{".obsidian/app.json": "team\n"})
	writeFile(t, filepath.Join(root, ".obsidian", "workspace.json"), "my layout\n")
	writeFile(t, filepath.Join(root, ".obsidian", "plugins", "mine", "data.json"), "mine\n")
	installRoot(t, root)
	writeFile(t, filepath.Join(root, teamDir, "_root", "MANIFEST"), "")
	installRoot(t, root)
	for name, want := range map[string]string{".obsidian/workspace.json": "my layout\n", ".obsidian/plugins/mine/data.json": "mine\n"} {
		if got, ok := readRoot(t, root, name); !ok || got != want {
			t.Errorf("%s = %q, %v; want it left alone", name, got, ok)
		}
	}
}

func TestADroppedFileIsRemovedOnlyIfTheDeskInstalledIt(t *testing.T) {
	root := rootFixture(t, "AGENTS.md\n", map[string]string{"AGENTS.md": "team\n"})
	writeFile(t, filepath.Join(root, "CLAUDE.md"), "mine\n")
	installRoot(t, root)
	writeFile(t, filepath.Join(root, teamDir, "_root", "MANIFEST"), "# nothing shared\n")
	out := installRoot(t, root)
	if _, ok := readRoot(t, root, "AGENTS.md"); ok {
		t.Error("a dropped file the desk installed is still there")
	}
	if got, ok := readRoot(t, root, "CLAUDE.md"); !ok || got != "mine\n" {
		t.Errorf("CLAUDE.md = %q, %v; the desk never installed it", got, ok)
	}
	if len(out.Removed) != 1 || out.Removed[0] != "AGENTS.md" {
		t.Errorf("Removed = %v", out.Removed)
	}
}

func TestASymlinkInTheTeamCheckoutIsNeverCopied(t *testing.T) {
	root := rootFixture(t, "AGENTS.md\n", nil)
	secret := filepath.Join(t.TempDir(), "secret")
	writeFile(t, secret, "private\n")
	if err := os.Symlink(secret, filepath.Join(root, teamDir, "_root", "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := teamvault.InstallRoot(vaultRootFiles{root: root}); err == nil {
		t.Fatal("a symlinked source was taken")
	}
	if _, ok := readRoot(t, root, "AGENTS.md"); ok {
		t.Error("a symlink's target was copied into the root")
	}
}
