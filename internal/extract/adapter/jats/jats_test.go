package jats

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// The fixture is Europe PMC's fullTextXML for PMC13533974 as it answered on
// 2026-10-16: the record testdata/literature's trimmed copy was cut from.
func TestARealArticleIsItsTextAsMarkdown(t *testing.T) {
	article, err := os.Open("../../../../testdata/jats/fulltext-PMC13533974.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = article.Close() }()

	conversion, err := New().Convert(context.Background(), "fulltext-PMC13533974.xml", article)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	body := conversion.Markdown
	if strings.HasPrefix(body, "---") {
		t.Errorf("markdown opens with frontmatter; the projection's is extract/app's to write")
	}
	if !strings.HasPrefix(body, "# Metagenomic sequencing reveals structural and functional differentiation") {
		t.Errorf("body starts %q, want the article title as a heading", body[:min(len(body), 80)])
	}
	for _, want := range []string{
		"in *Atractylodes lancea* affected with root rot\n",
		"\n## Abstract\n\n### Background\n\n*Atractylodes lancea* is an economically valuable",
		"(*P* = 0.098)",
		"**Keywords:** community functional differentiation",
		"\n## 1. Introduction\n\n*Atractylodes lancea* (Thunb.) DC.",
		"\n### 2.1. ",
		"\n**Figure 1.** Rhizosphere bacterial alpha-diversity of healthy and diseased *Atractylodes lancea*",
		"\n**Table 1.** Physicochemical properties of rhizosphere soil",
		"\n## References\n",
		"\n1. Aryal M. (2024). Rhizomicrobiome dynamics",
		"\n2. Ayaz M., Ali Q.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("markdown lacks %q", want)
		}
	}
	// Images, table cells and the publisher's processing instructions are not
	// the article's text.
	for _, furniture := range []string{"<italic", "<?", "cloudpmc", ".webp", "11.43 ± 0.15a", "Three box plots"} {
		if strings.Contains(body, furniture) {
			t.Errorf("markdown carries %q", furniture)
		}
	}
	if strings.Contains(body, "\n\n\n") || strings.Contains(body, "  ") {
		t.Error("markdown carries runs of blank lines or spaces")
	}
}

// The same fixture's front matter, as the article states it.
func TestARealArticleSaysWhoWroteItWhereAndWhen(t *testing.T) {
	article, err := os.Open("../../../../testdata/jats/fulltext-PMC13533974.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = article.Close() }()

	conversion, err := New().Convert(context.Background(), "fulltext-PMC13533974.xml", article)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	got := conversion.Facts
	if !strings.HasPrefix(got.Title, "Metagenomic sequencing reveals structural and functional differentiation") {
		t.Errorf("title = %q", got.Title)
	}
	if got.DOI != "10.3389/fmicb.2026.1923567" || got.Date != "2026-08-19" || got.Citation != "Frontiers in Microbiology 17:1923567" {
		t.Errorf("facts = %+v", got)
	}
	if len(got.Authors) != 2 || got.Authors[0] != "Li, Li" || got.Authors[1] != "Liu, Ruibo" {
		t.Errorf("authors = %q", got.Authors)
	}
}

func TestAPubDateIsItsStatedPrecision(t *testing.T) {
	for input, want := range map[string]string{
		"<pub-date><year>2026</year></pub-date>":                             "2026",
		"<pub-date><month>3</month><year>2026</year></pub-date>":             "2026-03",
		"<pub-date><day>9</day><month>3</month><year>2026</year></pub-date>": "2026-03-09",
		"<pub-date><season>Spring</season><year>2026</year></pub-date>":      "2026",
		"<pub-date><year>26</year></pub-date>":                               "",
	} {
		doc := "<article><front><article-meta>" + input + "</article-meta></front><body><p>words</p></body></article>"
		conversion, err := New().Convert(context.Background(), "x.xml", strings.NewReader(doc))
		if err != nil {
			t.Fatalf("Convert(%q): %v", input, err)
		}
		if conversion.Facts.Date != want {
			t.Errorf("date of %s = %q, want %q", input, conversion.Facts.Date, want)
		}
	}
}

func TestBytesThatAreNoArticleAreAnError(t *testing.T) {
	for _, input := range []string{"", "<html><body><p>hi</p></body></html>", "<article/>"} {
		if _, err := New().Convert(context.Background(), "x.xml", strings.NewReader(input)); !errors.Is(err, ErrNoArticle) {
			t.Errorf("Convert(%q) = %v, want ErrNoArticle", input, err)
		}
	}
}
