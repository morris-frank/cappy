package domain

import "testing"

func TestANewNoteWithoutAnOwnerIsStampedWithWhoeverSavedIt(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{
			"before date, after the keys that lead",
			"---\ntype: note\ntitle: Plan\ntags:\n  - roadmap\ndate: 2026-12-10\n---\n\n## Body\n",
			"---\ntype: note\ntitle: Plan\ntags:\n  - roadmap\nauthor: Ada Lovelace\ndate: 2026-12-10\n---\n\n## Body\n",
		},
		{
			"at the end when nothing follows it",
			"---\ntype: note\ntitle: Plan\n---\nbody\n",
			"---\ntype: note\ntitle: Plan\nauthor: Ada Lovelace\n---\nbody\n",
		},
		{
			"an empty author the template left is filled in place",
			"---\ntype: note\nauthor:\ndate: 2026-12-10\n---\n",
			"---\ntype: note\nauthor: Ada Lovelace\ndate: 2026-12-10\n---\n",
		},
		{
			"an empty quoted author too",
			"---\ntype: note\nauthor: \"\"\n---\n",
			"---\ntype: note\nauthor: Ada Lovelace\n---\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := StampAuthor([]byte(tc.in), "Ada Lovelace")
			if !ok || string(got) != tc.want {
				t.Fatalf("StampAuthor = %v\n%s\nwant\n%s", ok, got, tc.want)
			}
		})
	}
}

func TestANoteThatNamesItsOwnerOrIsNotOursIsLeftAlone(t *testing.T) {
	for _, in := range []string{
		"---\ntype: note\nauthor: Grace Hopper\n---\n",
		"---\ntype: note\nauthor:\n  - Grace Hopper\n---\n",
		"---\ntype: bookmark\ntitle: A clip\n---\n",
		"---\ntype: reference\n---\n",
		"---\ntype: transcript\n---\n",
		"---\ntype: email\n---\n",
		"no frontmatter at all\n",
		"# Heading\n---\ntype: note\n---\n",
		"---\ntype: note\nnever closed\n",
		"---\r\ntype: note\r\n---\r\n",
	} {
		if got, ok := StampAuthor([]byte(in), "Ada Lovelace"); ok || string(got) != in {
			t.Errorf("StampAuthor(%q) = %v, %q", in, ok, got)
		}
	}
	if _, ok := StampAuthor([]byte("---\ntype: note\n---\n"), "  "); ok {
		t.Error("an unnamed committer stamped a note")
	}
}

func TestANameYAMLWouldMisreadIsQuoted(t *testing.T) {
	got, ok := StampAuthor([]byte("---\ntype: note\n---\n"), `Ada: "the" Countess`)
	if want := "---\ntype: note\nauthor: \"Ada: \\\"the\\\" Countess\"\n---\n"; !ok || string(got) != want {
		t.Fatalf("got %q", got)
	}
}

func TestOnlyNotesOutsideTheTemplatesAreStamped(t *testing.T) {
	for path, want := range map[string]bool{
		"eng/2026-12-10 Plan.md":  true,
		"Plan.md":                 true,
		"eng/index.md":            true,
		"templates/default.md":    false,
		"eng/templates/x.md":      true,
		"README.md":               false,
		"AGENTS.md":               false,
		"CLAUDE.md":               false,
		"eng/diagram.excalidraw":  false,
		"eng/board.excalidraw.md": false,
		"eng/report.pdf":          false,
		"_root/.claude/skill.md":  false,
		".obsidian/snippets/x.md": false,
	} {
		if got := Stampable(path); got != want {
			t.Errorf("Stampable(%q) = %v, want %v", path, got, want)
		}
	}
}
