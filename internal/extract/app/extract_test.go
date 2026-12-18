package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/extract/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

type fakeConverter struct {
	calls int
	name  string
	bytes string
	md    string
	facts Facts
	err   error
}

func (f *fakeConverter) Convert(_ context.Context, name string, body io.Reader) (domain.Conversion, error) {
	f.calls++
	f.name = name
	b, _ := io.ReadAll(body)
	f.bytes = string(b)
	return domain.Conversion{Markdown: f.md, Facts: f.facts, Converter: "fake"}, f.err
}

// fakeFetcher converts from a URL when handed one, and from bytes otherwise.
type fakeFetcher struct {
	fakeConverter
	url, mediaType string
}

func (f *fakeFetcher) ConvertURL(_ context.Context, name, mediaType, url string) (domain.Conversion, error) {
	f.name, f.mediaType, f.url = name, mediaType, url
	return domain.Conversion{Markdown: f.md, Converter: "fetched"}, f.err
}

// declining is a cleaner that never runs, which is what every test not about
// cleaning wants.
type declining struct{}

func (declining) Clean(_ context.Context, _ string) (string, provenance.Block) {
	return "", provenance.Block{Claim: provenance.Derived, Declined: "no cleaner"}
}

type fakeCleaner struct{ saw, cleaned string }

func (f *fakeCleaner) Clean(_ context.Context, raw string) (string, provenance.Block) {
	f.saw = raw
	return f.cleaned, provenance.Block{Claim: provenance.Derived, Model: "anthropic/claude-haiku-4.5", PromptVersion: "sha256:prompt"}
}

// body is a projection's fenced text, failing a projection that is no note.
func body(t *testing.T, projection string) string {
	t.Helper()
	region, fenced := okf.Region(projection)
	if !fenced || !Current(projection) {
		t.Fatalf("projection %q is no sealed note", projection)
	}
	return region
}

type memProjections map[string]string

func (m memProjections) Put(_ context.Context, key, markdown string) (string, error) {
	m[key] = markdown
	return "store/" + key, nil
}

const pdfHash = "sha256:9f1f1a46a0a6c1d73a4fd5a1a8a8f4c1e8f3c2e0a1c7d1a0b1e2f3a4b5c6d7e8"

func TestAConvertedCaptureIsProjectedUnderItsContentHash(t *testing.T) {
	conv := &fakeConverter{md: "# Title\n"}
	store := memProjections{}
	src := Source{
		Name: "paper.pdf", MediaType: "application/pdf", ContentHash: pdfHash,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("%PDF-1.7")), nil },
	}

	got, err := NewExtractor(conv, declining{}, store).Extract(context.Background(), src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	key, _ := artifact.ProjectionKey(pdfHash)
	if body(t, store[key]) != "# Title\n" || got.Key != key || got.Location != "store/"+key || got.ContentHash != pdfHash {
		t.Errorf("projection = %+v, store = %v", got, store)
	}
	if conv.name != "paper.pdf" || conv.bytes != "%PDF-1.7" {
		t.Errorf("converter got %q = %q", conv.name, conv.bytes)
	}
}

func TestAnUnconvertibleCaptureSpendsNothing(t *testing.T) {
	conv := &fakeConverter{}
	src := Source{
		Name: "meeting.wav", MediaType: "audio/wav", ContentHash: pdfHash,
		Open: func() (io.ReadCloser, error) { t.Fatal("opened an unconvertible capture"); return nil, nil },
	}
	if _, err := NewExtractor(conv, declining{}, memProjections{}).Extract(context.Background(), src); !errors.Is(err, ErrNotConvertible) {
		t.Fatalf("Extract error = %v, want ErrNotConvertible", err)
	}
	if conv.calls != 0 {
		t.Errorf("converter called %d times", conv.calls)
	}
}

func TestAFailedConversionWritesNoProjection(t *testing.T) {
	conv := &fakeConverter{err: errors.New("boom")}
	store := memProjections{}
	src := Source{
		Name: "paper.pdf", MediaType: "application/pdf", ContentHash: pdfHash,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("x")), nil },
	}
	if _, err := NewExtractor(conv, declining{}, store).Extract(context.Background(), src); err == nil {
		t.Fatal("Extract succeeded with a failing converter")
	}
	if len(store) != 0 {
		t.Errorf("store = %v, want nothing written", store)
	}
}

func TestAnEmptyConversionIsRefusedRatherThanProjected(t *testing.T) {
	conv := &fakeConverter{md: "  \n"}
	store := memProjections{}
	src := Source{
		Name: "paper.pdf", MediaType: "application/pdf", ContentHash: pdfHash,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("x")), nil },
	}
	if _, err := NewExtractor(conv, declining{}, store).Extract(context.Background(), src); !errors.Is(err, ErrEmptyConversion) {
		t.Fatalf("Extract error = %v, want ErrEmptyConversion", err)
	}
	if len(store) != 0 {
		t.Errorf("store = %v, want nothing written", store)
	}
}

func TestTheCleanedProjectionIsKeyedToTheHashAndTheRawOneKeptBeside(t *testing.T) {
	conv := &fakeConverter{md: "Header\n# Title\nbro-\nken\n"}
	cleaner := &fakeCleaner{cleaned: "# Title\nbroken\n"}
	store := memProjections{}
	src := Source{
		Name: "paper.pdf", MediaType: "application/pdf", ContentHash: pdfHash,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("%PDF-1.7")), nil },
	}

	got, err := NewExtractor(conv, cleaner, store).Extract(context.Background(), src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	key, _ := artifact.ProjectionKey(pdfHash)
	rawKey, _ := domain.RawProjectionKey(pdfHash)
	if cleaner.saw != "Header\n# Title\nbro-\nken\n" {
		t.Errorf("the cleaner saw %q, want docling's markdown", cleaner.saw)
	}
	if body(t, store[key]) != "# Title\nbroken\n" || store[rawKey] != "Header\n# Title\nbro-\nken\n" {
		t.Errorf("store = %v, want the cleaned projection and the raw one beside it", store)
	}
	if got.Key != key || got.Raw.Key != rawKey || got.Raw.Location != "store/"+rawKey || got.Declined != "" {
		t.Errorf("projection = %+v", got)
	}
	if got.MarkdownHash == got.Raw.MarkdownHash {
		t.Errorf("the cleaned and raw projections share a hash")
	}
}

func TestADeclinedCleaningProjectsTheRawMarkdownAndSaysWhy(t *testing.T) {
	conv := &fakeConverter{md: "# Title\n"}
	store := memProjections{}
	src := Source{
		Name: "paper.pdf", MediaType: "application/pdf", ContentHash: pdfHash,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("%PDF-1.7")), nil },
	}

	got, err := NewExtractor(conv, declining{}, store).Extract(context.Background(), src)
	if err != nil {
		t.Fatalf("Extract: %v, want a declined cleaning never to fail the extraction", err)
	}
	key, _ := artifact.ProjectionKey(pdfHash)
	rawKey, _ := domain.RawProjectionKey(pdfHash)
	if body(t, store[key]) != "# Title\n" || store[rawKey] != "# Title\n" || got.Declined != "no cleaner" {
		t.Errorf("projection = %+v, store = %v", got, store)
	}
	// The raw text again under the cleaned key, and no longer passing for a
	// cleaning: it says no model wrote it, and why.
	if okf.Value(store[key], "marioDeclined") != "no cleaner" || okf.Value(store[key], "marioModel") != "" {
		t.Errorf("a declined projection reads\n%s\nwant it marked declined, by no model", store[key])
	}
}

// A cleaned projection says it is derived by a model, under which prompt, by
// which build and run, from the capture's bytes and the raw projection's.
func TestTheCleanedProjectionCarriesItsProvenance(t *testing.T) {
	store := memProjections{}
	src := Source{
		Name: "paper.pdf", MediaType: "application/pdf", ContentHash: pdfHash, RunID: "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("%PDF-1.7")), nil },
	}

	got, err := NewExtractor(&fakeConverter{md: "Header\n# Title\n"}, &fakeCleaner{cleaned: "# Title\n"}, store).Extract(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	made := got.Provenance
	if made.Claim != provenance.Derived || made.Model != "anthropic/claude-haiku-4.5" || made.PromptVersion != "sha256:prompt" || made.RunID != src.RunID || made.Version == "" {
		t.Errorf("Provenance = %+v, want derived by the model in this run, by this build", made)
	}
	if want := []string{pdfHash, got.Raw.MarkdownHash}; strings.Join(made.Inputs, " ") != strings.Join(want, " ") {
		t.Errorf("Inputs = %v, want the capture's and the raw projection's hashes %v", made.Inputs, want)
	}
	if made.Converter != "fake" || okf.Value(store[got.Key], "marioConverter") != "fake" {
		t.Errorf("Converter = %q, want the converter that made the raw markdown, in the note too", made.Converter)
	}
	if okf.Value(store[got.Key], "marioModel") != "anthropic/claude-haiku-4.5" || okf.Value(store[got.Key], "marioClaim") != "derived" {
		t.Errorf("the projection reads\n%s\nwant its provenance in its frontmatter", store[got.Key])
	}
	if got.MarkdownHash != contenthash.String(store[got.Key]) {
		t.Errorf("MarkdownHash = %s, want the hash of the bytes written", got.MarkdownHash)
	}
}

func TestAnArticleIsProjectedUnderThePagesContentHashWithNoRawCopy(t *testing.T) {
	conv := &fakeConverter{md: "# Article\n"}
	store := memProjections{}
	src := Source{
		Name: "https://go.dev/blog/errors-are-values", MediaType: "text/html", ContentHash: pdfHash,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("<html>")), nil },
	}

	got, err := NewArticleExtractor(conv, store).Extract(context.Background(), src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	key, _ := artifact.ProjectionKey(pdfHash)
	if got.Key != key || body(t, store[key]) != "# Article\n" || len(store) != 1 {
		t.Errorf("Extract = %+v, store = %v", got, store)
	}
	if conv.name != src.Name || conv.bytes != "<html>" {
		t.Errorf("converter saw %q, %q; want the page URL and its bytes", conv.name, conv.bytes)
	}
}

// A page's note is derived from the page's bytes alone and unstamped, so a
// second capture of the same bytes projects the same note.
func TestAnArticlesNoteIsDerivedFromThePageAndTheSameEveryTime(t *testing.T) {
	src := Source{
		Name: "https://go.dev/blog/errors-are-values", MediaType: "text/html", ContentHash: pdfHash, RunID: "run-1",
		Facts: Facts{SourceKind: "link", Locator: "https://go.dev/blog/errors-are-values", URL: "https://go.dev/blog/errors-are-values"},
		Open:  func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("<html>")), nil },
	}
	conv := &fakeConverter{md: "# Errors are values\n", facts: Facts{Title: "Errors are values", Authors: []string{"Rob Pike"}}}
	first, second := memProjections{}, memProjections{}
	if _, err := NewArticleExtractor(conv, first).Extract(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	src.RunID = "run-2"
	if _, err := NewArticleExtractor(conv, second).Extract(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	key, _ := artifact.ProjectionKey(pdfHash)
	note := first[key]
	if note != second[key] {
		t.Errorf("two extractions of one page differ:\n%s\n%s", note, second[key])
	}
	for key, want := range map[string]string{
		"type": "note", "title": "Errors are values", "sourceKind": "link",
		"sourceUrl": "https://go.dev/blog/errors-are-values", "marioClaim": "derived", "marioTool": "", "marioRun": "",
	} {
		if got := okf.Value(note, key); got != want {
			t.Errorf("%s = %q, want %q in\n%s", key, got, want, note)
		}
	}
	if !strings.Contains(note, "authors:\n  - \"Rob Pike\"\n") || !strings.Contains(note, "marioInputs:\n  - \""+pdfHash+"\"\n") {
		t.Errorf("note lacks its authors or its input:\n%s", note)
	}
}

func TestAFullTextIsProjectedAndAnythingButXMLIsNot(t *testing.T) {
	store := memProjections{}
	src := Source{
		Name: "literature/doi/10.1/x/fulltext", MediaType: "application/xml", ContentHash: pdfHash,
		Facts: Facts{Title: "Custody's title", SourceKind: "literature"},
		Open:  func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("<article/>")), nil },
	}
	conv := &fakeConverter{md: "# The article's title\n", facts: Facts{Title: "The article's title", DOI: "10.1/x", Date: "2026-08"}}
	if _, err := NewFullTextExtractor(conv, store).Extract(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	key, _ := artifact.ProjectionKey(pdfHash)
	// Custody's title over the article's own; the article's facts where
	// custody holds none.
	if okf.Value(store[key], "title") != "Custody's title" || okf.Value(store[key], "doi") != "10.1/x" || !strings.Contains(store[key], "date: \"2026-08\"\n") {
		t.Errorf("note reads\n%s", store[key])
	}
	src.MediaType = "text/html"
	if _, err := NewFullTextExtractor(conv, memProjections{}).Extract(context.Background(), src); !errors.Is(err, ErrNotArticle) {
		t.Errorf("Extract(html) = %v, want ErrNotArticle", err)
	}
}

func TestAnythingButAPageIsNotReadAsAnArticle(t *testing.T) {
	conv := &fakeConverter{md: "x"}
	src := Source{
		Name: "paper.pdf", MediaType: "application/pdf", ContentHash: pdfHash,
		Open: func() (io.ReadCloser, error) { t.Fatal("opened"); return nil, nil },
	}
	if _, err := NewArticleExtractor(conv, memProjections{}).Extract(context.Background(), src); !errors.Is(err, ErrNotReadable) {
		t.Errorf("Extract = %v, want ErrNotReadable", err)
	}
}

func TestAPageWithNoArticleWordsIsNeverProjected(t *testing.T) {
	store := memProjections{}
	src := Source{
		Name: "https://x", MediaType: "text/html", ContentHash: pdfHash,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("")), nil },
	}
	if _, err := NewArticleExtractor(&fakeConverter{md: " \n"}, store).Extract(context.Background(), src); !errors.Is(err, ErrEmptyConversion) || len(store) != 0 {
		t.Errorf("Extract = %v, store %v; want ErrEmptyConversion and nothing written", err, store)
	}
}

func pdfSource(url func(context.Context) (string, error)) Source {
	return Source{
		Name: "paper.pdf", MediaType: "application/pdf", ContentHash: pdfHash,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("%PDF-1.7")), nil },
		URL:  url,
	}
}

// A converter that fetches is handed custody's URL and never the bytes.
func TestAFetcherIsHandedTheURLCustodyMints(t *testing.T) {
	conv := &fakeFetcher{fakeConverter: fakeConverter{md: "# Title\n"}}
	src := pdfSource(func(context.Context) (string, error) { return "https://signed.example/paper", nil })
	got, err := NewExtractor(conv, declining{}, memProjections{}).Extract(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if conv.url != "https://signed.example/paper" || conv.mediaType != "application/pdf" || conv.calls != 0 {
		t.Errorf("fetcher saw url %q type %q and %d byte conversions, want the URL alone", conv.url, conv.mediaType, conv.calls)
	}
	if got.Provenance.Converter != "fetched" {
		t.Errorf("Converter = %q, want the fetcher's", got.Provenance.Converter)
	}
}

// Where custody cannot mint a URL the bytes are sent, and a refusal of them
// says why no URL was offered.
func TestAFetcherWithNoURLIsHandedTheBytesAndARefusalSaysWhy(t *testing.T) {
	conv := &fakeFetcher{fakeConverter: fakeConverter{md: "# Title\n"}}
	src := pdfSource(func(context.Context) (string, error) { return "", errors.New("signBlob denied") })
	if _, err := NewExtractor(conv, declining{}, memProjections{}).Extract(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	if conv.calls != 1 || conv.bytes != "%PDF-1.7" || conv.url != "" {
		t.Errorf("fetcher saw %d byte conversions of %q and url %q, want the bytes", conv.calls, conv.bytes, conv.url)
	}

	conv.err = errors.New("too large to send inline")
	_, err := NewExtractor(conv, declining{}, memProjections{}).Extract(context.Background(), src)
	if err == nil || !strings.Contains(err.Error(), "too large") || !strings.Contains(err.Error(), "signBlob denied") {
		t.Errorf("Extract error = %v, want the refusal and why there was no URL", err)
	}
}
