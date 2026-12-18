package readability

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// The fixture is https://go.dev/blog/errors-are-values as the server sent
// it on 2026-09-25.
func TestARealPageIsItsArticleAsMarkdownWithItsLinksResolved(t *testing.T) {
	page, err := os.Open("../../../../testdata/link/go-blog-errors-are-values.html")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = page.Close() }()

	conversion, err := New().Convert(context.Background(), "https://go.dev/blog/errors-are-values", page)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	md := conversion.Markdown
	// The byline is the page's, as readability found it, date and all.
	if got := conversion.Facts; got.Title != "Errors are values - The Go Programming Language" || len(got.Authors) != 1 || got.Authors[0] != "Rob Pike 12 January 2015" {
		t.Errorf("facts = %+v, want the page's title and byline", got)
	}
	if !strings.HasPrefix(md, "# Errors are values") {
		t.Errorf("markdown starts %q, want the title as a heading", md[:min(len(md), 80)])
	}
	for _, want := range []string{"*Errors are values.*", "```\nif err != nil {"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q", want)
		}
	}
	// The site's navigation is furniture, not the article.
	for _, furniture := range []string{"Why Go", "Get Started", "<script"} {
		if strings.Contains(md, furniture) {
			t.Errorf("markdown carries the page's %q", furniture)
		}
	}
	if strings.Contains(md, "](/") {
		t.Error("markdown carries a relative link; want it resolved against the page")
	}
}

func TestAPageWithNoArticleIsAnError(t *testing.T) {
	_, err := New().Convert(context.Background(), "https://example.com/", strings.NewReader(""))
	if err == nil {
		t.Fatal("Convert of an empty page = nil error")
	}
	if !errors.Is(err, ErrNoArticle) && !strings.Contains(err.Error(), "readability") {
		t.Errorf("Convert = %v", err)
	}
}
