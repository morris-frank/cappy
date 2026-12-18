package domain

import (
	"reflect"
	"testing"
)

func TestAManifestListsPathsUnderTheVaultRoot(t *testing.T) {
	m, err := ParseManifest([]byte("# shared settings\n.obsidian/app.json\n\n  .claude/skills/note/SKILL.md  \nAGENTS.md\nAGENTS.md\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".claude/skills/note/SKILL.md", ".obsidian/app.json", "AGENTS.md"}
	if !reflect.DeepEqual(m.Paths, want) {
		t.Fatalf("Paths = %v, want %v", m.Paths, want)
	}
}

func TestAManifestNamingWhatIsNotItsToShareIsRefused(t *testing.T) {
	for _, line := range []string{
		".obsidian/workspace.json",
		".obsidian/workspace-mobile.json",
		".obsidian/workspaces.json",
		"team/plan.md",
		"team",
		"../outside.md",
		"/etc/hosts",
		"a/../b.md",
		"./AGENTS.md",
		RecordName,
		ManifestName,
		`.obsidian\app.json`,
	} {
		if _, err := ParseManifest([]byte(line + "\n")); err == nil {
			t.Errorf("ParseManifest(%q) accepted it", line)
		}
	}
}

func TestOnlyWhatWasInstalledAndIsNoLongerListedIsDropped(t *testing.T) {
	m := Manifest{Paths: []string{"AGENTS.md", "CLAUDE.md"}}
	installed := Manifest{Paths: []string{".obsidian/app.json", "AGENTS.md"}}
	if got := m.Dropped(installed); !reflect.DeepEqual(got, []string{".obsidian/app.json"}) {
		t.Fatalf("Dropped = %v", got)
	}
}
