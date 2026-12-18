package domain

import (
	"reflect"
	"testing"
)

// team is a team checkout mounted at team/ under the vault root, as the
// vault's shape puts it: meetings/ and private/ are its siblings there, and
// so are no paths of its.
func team() Tree {
	return NewTree("team", []string{
		"projects/Soil panel.md",
		"projects/plan.md",
		"people/Ada.md",
		"README.md",
		"notes/README.md",
		"assets/map.png",
	})
}

func TestATeamNoteLinkingATeamNotePasses(t *testing.T) {
	body := `See [[Soil panel]], [[Soil panel#Methods|the methods]], [[plan#^b1]],
[[projects/plan]], [[team/notes/README]], [[#Self]], ![[map.png]],
![chart](../assets/map.png), [plan](plan.md), [panel](<Soil%20panel.md#x>),
[site](https://acme.example) and [mail](mailto:a@b.c).`
	if got := team().Refuse("projects/index.md", []byte(body)); len(got) != 0 {
		t.Fatalf("Refuse() = %v, want nothing refused", got)
	}
}

func TestALinkResolvingOutsideTheTeamTreeIsRefusedNamingNoteAndLink(t *testing.T) {
	body := "[[meetings/2026-10-01 Standup]] and [[diary/2026-10-04]]\n" +
		"![[private/me/photo.jpg]]\n" +
		"[call](../meetings/2026-10-01%20Standup.md)\n" +
		"[[Nowhere at all]]\n"
	got := team().Refuse("projects/plan.md", []byte(body))
	want := []Refusal{
		{Note: "projects/plan.md", Link: "[[meetings/2026-10-01 Standup]]"},
		{Note: "projects/plan.md", Link: "[[diary/2026-10-04]]"},
		{Note: "projects/plan.md", Link: "![[private/me/photo.jpg]]"},
		{Note: "projects/plan.md", Link: "[call](../meetings/2026-10-01%20Standup.md)"},
		{Note: "projects/plan.md", Link: "[[Nowhere at all]]"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Refuse() =\n%v\nwant\n%v", got, want)
	}
	if s := got[0].String(); s != "projects/plan.md: [[meetings/2026-10-01 Standup]]" {
		t.Fatalf("String() = %q", s)
	}
}

// A link inside code is text, not a link, in Obsidian and here.
func TestALinkInCodeIsNotALink(t *testing.T) {
	body := "```\n[[meetings/x]]\n```\nInline `[[private/y]]` too.\n"
	if got := team().Refuse("README.md", []byte(body)); len(got) != 0 {
		t.Fatalf("Refuse() = %v, want nothing refused", got)
	}
}
