package app

import (
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

// The golden shape: facts as frontmatter, publish's type first and its seal
// last, the provenance after the facts, and the converted text alone in the
// fence — no bullet header, no second frontmatter.
func TestANoteIsTheFactsOverTheText(t *testing.T) {
	note := RenderNote(Note{
		Facts: Facts{
			Title: "Errors are values", Date: "2015-01-12", SourceKind: "link",
			Locator: "https://go.dev/blog/errors-are-values", URL: "https://go.dev/blog/errors-are-values",
			Authors: []string{"Pike, Rob"}, DOI: "10.1/x", Citation: "The Go Blog",
		},
		Body:       "# Errors are values\n\nWords.\n",
		Provenance: provenance.Block{Claim: provenance.Derived, Inputs: []string{"sha256:aa"}},
	})
	want := `type: note
title: "Errors are values"
date: 2015-01-12
sourceKind: "link"
locator: "https://go.dev/blog/errors-are-values"
sourceUrl: "https://go.dev/blog/errors-are-values"
authors:
  - "Pike, Rob"
doi: "10.1/x"
citation: "The Go Blog"
marioClaim: derived
marioInputs:
  - "sha256:aa"`
	front, rest, ok := strings.Cut(strings.TrimPrefix(note, "---\n"), "\n---\n")
	if !ok {
		t.Fatalf("no frontmatter:\n%s", note)
	}
	lines := strings.Split(front, "\n")
	if got := strings.Join(lines[:len(lines)-1], "\n"); got != want {
		t.Errorf("frontmatter =\n%s\nwant\n%s", got, want)
	}
	if !strings.HasPrefix(lines[len(lines)-1], publish.IntegrityKey+": ") {
		t.Errorf("last frontmatter line = %q, want the seal", lines[len(lines)-1])
	}
	if rest != "\n"+okf.BeginFence+"\n# Errors are values\n\nWords.\n"+okf.EndFence+"\n" {
		t.Errorf("body = %q, want the text alone in the fence", rest)
	}
	if !Current(note) || !publish.Intact(note, noteVocabulary) {
		t.Errorf("a rendered note is not current and intact:\n%s", note)
	}
}

// A library's own facts follow the citation: its type, publication,
// abstract, Extra and modification time, its tags and collections, a
// reader's notes as markdown, and each annotation a mapping naming the
// attachment it was made on.
func TestANoteStatesALibrarysFacts(t *testing.T) {
	note := RenderNote(Note{
		Facts: Facts{
			Title: "GTDB release 10", ItemType: "journalArticle", Publication: "Nucleic Acids Research",
			Abstract: "The Genome Taxonomy Database.", Extra: "PMID: 1", Modified: "2026-10-30T09:12:44Z",
			Tags: []string{"genomics"}, Collections: []string{"Soil microbiome"},
			Notes:       []string{"# Reading notes\n\nR10 is **big**."},
			Annotations: []Annotation{{Attachment: "FULBD8YN", Type: "highlight", Text: "datasets", Color: "#ffd400", Page: "3"}},
		},
		Body:       "x\n",
		Provenance: provenance.Block{Claim: provenance.Derived},
	})
	want := `title: "GTDB release 10"
itemType: "journalArticle"
publication: "Nucleic Acids Research"
abstract: "The Genome Taxonomy Database."
extra: "PMID: 1"
modified: 2026-10-30T09:12:44Z
tags:
  - "genomics"
collections:
  - "Soil microbiome"
notes:
  - "# Reading notes\n\nR10 is **big**."
annotations:
  - attachment: "FULBD8YN"
    type: "highlight"
    text: "datasets"
    color: "#ffd400"
    page: "3"
marioClaim: derived
`
	if !strings.Contains(note, want) {
		t.Errorf("note =\n%s\nwant its frontmatter to hold\n%s", note, want)
	}
	if !publish.Intact(note, noteVocabulary) {
		t.Errorf("a note with a library's facts is not intact:\n%s", note)
	}
}

func TestAYearOrMonthIsQuotedAndAnAbsentFactLeftOut(t *testing.T) {
	note := RenderNote(Note{Facts: Facts{Date: "2026"}, Body: "x\n", Provenance: provenance.Block{Claim: provenance.Derived}})
	if !strings.Contains(note, "date: \"2026\"\n") {
		t.Errorf("a bare year is unquoted:\n%s", note)
	}
	for _, absent := range []string{"title:", "authors:", "doi:", "sourceUrl:", "itemType:", "tags:", "notes:", "annotations:", "modified:"} {
		if strings.Contains(note, absent) {
			t.Errorf("note writes %q for a fact nobody stated:\n%s", absent, note)
		}
	}
}

func TestTextIsTheWordsOfEveryShape(t *testing.T) {
	note := RenderNote(Note{Body: "# Title\n\nWords.\n", Provenance: provenance.Block{Claim: provenance.Derived}})
	for name, tc := range map[string]struct{ projection, want string }{
		"note":                {note, "# Title\n\nWords.\n"},
		"provenance-only":     {"---\nmarioClaim: derived\n---\n\n# Title\n", "# Title\n"},
		"readability's, bare": {"# Title\n\nWords.\n", "# Title\n\nWords.\n"},
	} {
		if got := Text(tc.projection); got != tc.want {
			t.Errorf("Text(%s) = %q, want %q", name, got, tc.want)
		}
		if name != "note" && Current(tc.projection) {
			t.Errorf("Current(%s) = true for a shape from before notes", name)
		}
	}
}

// A note restated under new facts keeps the text it held and the provenance
// saying how that text was made, so a library's edit costs no conversion;
// anything not a note is refused.
func TestRestateKeepsTheTextAndItsProvenance(t *testing.T) {
	made := provenance.Block{Claim: provenance.Derived, Tool: "cappy-corpus", Model: "m", Inputs: []string{"sha256:aa", "sha256:bb"}, Declined: "no key"}
	held := RenderNote(Note{
		Facts:      Facts{Title: "GTDB", Tags: []string{"old"}, Annotations: []Annotation{{Type: "highlight", Text: "x"}}},
		Body:       "## Results\n\nWords.\n",
		Provenance: made,
	})
	restated, ok := Restate(held, Facts{Title: "GTDB", Notes: []string{"new note"}})
	want := RenderNote(Note{Facts: Facts{Title: "GTDB", Notes: []string{"new note"}}, Body: "## Results\n\nWords.\n", Provenance: made})
	if !ok || restated != want {
		t.Errorf("Restate() = %t\n%s\nwant\n%s", ok, restated, want)
	}
	for _, other := range []string{"# Title\n\nWords.\n", "---\nmarioClaim: derived\nmarioTool: \"cappy-corpus\"\nmarioModel: \"m\"\nmarioInputs:\n  - \"sha256:aa\"\n  - \"sha256:bb\"\nmarioDeclined: \"no key\"\n---\n\n# Title\n"} {
		if _, ok := Restate(other, Facts{}); ok {
			t.Errorf("Restate(%q) restated a projection that is no note", other)
		}
	}
}
