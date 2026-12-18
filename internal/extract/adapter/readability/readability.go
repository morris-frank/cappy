// Package readability turns an HTML page into the markdown of its article,
// in-process: go-readability finds the article and html-to-markdown writes it.
// It reads nothing but the bytes it is handed and sends nothing anywhere,
// which is the whole reason it is not a hosted reader (argued at go.mod).
package readability

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	readability "codeberg.org/readeck/go-readability/v2"
	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"

	"github.com/morris-frank/cappy/internal/extract/domain"
)

// ErrNoArticle is a page readability found no article in.
var ErrNoArticle = errors.New("readability: no article found in the page")

// Converter implements extract/app's Converter for HTML.
type Converter struct{}

// New returns a Converter.
func New() Converter { return Converter{} }

// Convert reads body as the page at pageURL, which resolves its relative
// links, and answers the article's title as a heading over its markdown, and
// what the page's own metadata says of it: its title, byline and publication
// date.
func (Converter) Convert(ctx context.Context, pageURL string, body io.Reader) (domain.Conversion, error) {
	base, err := url.Parse(pageURL)
	if err != nil {
		return domain.Conversion{}, fmt.Errorf("readability: page url %q: %w", pageURL, err)
	}
	parser := readability.NewParser()
	article, err := parser.Parse(body, base)
	if err != nil {
		return domain.Conversion{}, fmt.Errorf("readability: parse %s: %w", pageURL, err)
	}
	if article.Node == nil {
		return domain.Conversion{}, fmt.Errorf("%w: %s", ErrNoArticle, pageURL)
	}
	var page strings.Builder
	if err := article.RenderHTML(&page); err != nil {
		return domain.Conversion{}, fmt.Errorf("readability: render %s: %w", pageURL, err)
	}
	markdown, err := htmltomarkdown.ConvertString(page.String(),
		converter.WithContext(ctx), converter.WithDomain(base.Scheme+"://"+base.Host))
	if err != nil {
		return domain.Conversion{}, fmt.Errorf("readability: markdown for %s: %w", pageURL, err)
	}
	facts := domain.Facts{Title: strings.TrimSpace(article.Title())}
	if facts.Title != "" {
		markdown = "# " + facts.Title + "\n\n" + markdown
	}
	if byline := strings.Join(strings.Fields(article.Byline()), " "); byline != "" {
		facts.Authors = []string{byline}
	}
	if published, err := article.PublishedTime(); err == nil && !published.IsZero() {
		facts.Date = published.UTC().Format(time.DateOnly)
	}
	return domain.Conversion{Markdown: strings.TrimSpace(markdown) + "\n", Facts: facts}, nil
}
