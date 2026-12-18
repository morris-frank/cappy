package zotero_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/zotero"
	"github.com/morris-frank/cappy/internal/intake/domain"
)

func citation(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "zotero", name))
	if err != nil {
		t.Fatal(err)
	}
	var items []struct {
		CSLJSON json.RawMessage `json:"csljson"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatal(err)
	}
	return items[0].CSLJSON
}

// A reference carries the structured fields an extraction's note states:
// the day at the precision CSL-JSON gives it, the DOI, the URL, and where the
// item appeared as one line, the way JATS's citation reads.
func TestCiteReadsTheFieldsANoteStates(t *testing.T) {
	paper, err := zotero.Cite(citation(t, "items.itemKey-8SYZHBBC.json"))
	if err != nil {
		t.Fatal(err)
	}
	if paper.Date != "2026-01-06" || paper.DOI != "10.1093/nar/gkaf1040" || paper.URL != "https://doi.org/10.1093/nar/gkaf1040" || paper.Citation != "Nucleic Acids Research 54:D743" {
		t.Errorf("Cite() = %+v", paper)
	}
	software, err := zotero.Cite(citation(t, "items.itemKey-GGKQBGRD.json"))
	if err != nil {
		t.Fatal(err)
	}
	if software.Date != "2020" || software.Citation != "Zenodo" || len(software.Authors) != 3 {
		t.Errorf("Cite() = %+v, want a bare year and its publisher", software)
	}
}

// A note with nothing extracted says why in its body.
func TestUnextractedSaysWhy(t *testing.T) {
	body := zotero.Unextracted("the item has no stored file.")
	if body != "> Metadata only: the item has no stored file.\n" || !zotero.MetadataOnly(body) {
		t.Errorf("Unextracted() = %q", body)
	}
}

// A reference is the item's own title, its journal or else its publisher,
// its authors and its abstract, as its CSL-JSON states them.
func TestCiteReadsTheReferenceFromTheCSLJSON(t *testing.T) {
	paper, err := zotero.Cite(citation(t, "items.itemKey-8SYZHBBC.json"))
	if err != nil {
		t.Fatal(err)
	}
	if paper.Publication != "Nucleic Acids Research" || paper.Authors[0] != "Parks, Donovan H" || !strings.HasPrefix(paper.Abstract, "The Genome Taxonomy Database") || !strings.HasPrefix(paper.Title, "GTDB release 10") {
		t.Errorf("Cite() = %+v", paper)
	}
	software, err := zotero.Cite(citation(t, "items.itemKey-GGKQBGRD.json"))
	if err != nil {
		t.Fatal(err)
	}
	if software.Publication != "Zenodo" || software.Abstract != "" {
		t.Errorf("Cite() = %+v, want its publisher and no abstract", software)
	}
}

// An item's metadata adds to its reference what CSL-JSON lacks: its type,
// Extra and modification time, its tags and collections by name, its notes as
// markdown, and every annotation under the attachment it was made on; the
// CSL-JSON's own fields stay where they were.
func TestDescribeAddsTheMetadataToTheReference(t *testing.T) {
	lib, connector := newLibrary(t)
	lib.edited = true
	_, items, err := collect(connector, 2152)
	if err != nil {
		t.Fatal(err)
	}
	gtdb := items[0]
	cited, err := zotero.Cite(gtdb.Association.Citation)
	if err != nil {
		t.Fatal(err)
	}
	paper := cited.Describe(gtdb.Association.Zotero)
	if paper.Citation != cited.Citation || paper.DOI != cited.DOI || paper.Title != cited.Title {
		t.Errorf("Describe() = %+v, want the CSL-JSON's fields kept", paper)
	}
	if paper.ItemType != "journalArticle" || paper.Publication != "Nucleic Acids Research" || paper.Modified != "2026-09-23T02:18:31Z" {
		t.Errorf("Describe() = %+v", paper)
	}
	if want := "# Reading notes\n\nR10 spans **715 230** bacterial genomes; see the [GTDB site](https://gtdb.ecogenomic.org)."; len(paper.Notes) != 1 || paper.Notes[0] != want {
		t.Errorf("Notes = %q, want the note's HTML as markdown %q", paper.Notes, want)
	}
	if want := []zotero.Annotation{
		{Attachment: "FULBD8YN", Type: "highlight", Text: "highlighted datasets", Color: "#ffd400", Page: "3"},
		{Attachment: "FULBD8YN", Type: "underline", Text: "species clusters", Comment: "compare with R9", Color: "#2ea8e5", Page: "4"},
	}; !slices.Equal(paper.Annotations, want) {
		t.Errorf("Annotations = %+v, want %+v", paper.Annotations, want)
	}

	software := zotero.Reference{Title: "euptf2"}.Describe(&domain.ZoteroItem{
		ItemType: "document", Extra: "Zenodo record", Collections: []string{"L6 water holding capacity"},
		Tags: []domain.ZoteroTag{{Tag: "L6-water-holding-capacity"}, {Tag: "Software", Automatic: true}},
	})
	if !slices.Equal(software.Tags, []string{"L6-water-holding-capacity", "Software"}) || !slices.Equal(software.Collections, []string{"L6 water holding capacity"}) || software.Extra != "Zenodo record" {
		t.Errorf("Describe() = %+v, want its tags, collection and Extra", software)
	}
	if bare := (zotero.Reference{Title: "x"}).Describe(nil); bare.Title != "x" || bare.ItemType != "" {
		t.Errorf("Describe(nil) = %+v, want the reference as it was", bare)
	}
}
