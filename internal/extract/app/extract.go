// Package app converts a captured document to markdown and projects it, every
// projection one note shape: note.go's RenderNote.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/morris-frank/cappy/internal/extract/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

var (
	// ErrNotConvertible is a capture that is not a PDF, refused before its
	// bytes are opened.
	ErrNotConvertible = errors.New("extract: not a PDF")
	// ErrEmptyConversion is a converter that answered no words, which is not
	// a projection anybody can read and is never written as one.
	ErrEmptyConversion = errors.New("extract: the conversion produced no markdown")
)

// Converter turns a document's bytes into markdown, and reads what the
// document says of itself where it can.
type Converter interface {
	Convert(ctx context.Context, name string, body io.Reader) (domain.Conversion, error)
}

// Fetcher is a Converter that can also be handed a short-lived URL to the
// document's bytes instead of the bytes themselves, so a document too large to
// send inline is still converted. mediaType is custody's detection: the
// converter has no bytes to sniff.
type Fetcher interface {
	Converter
	ConvertURL(ctx context.Context, name, mediaType, url string) (domain.Conversion, error)
}

// Cleaner removes a converter's page furniture from its markdown. It answers
// the cleaned markdown and what made it — the model and prompt — or, with no
// cleaned markdown, a block saying why there is none; a declined cleaning is
// never a failed extraction.
type Cleaner interface {
	Clean(ctx context.Context, markdown string) (cleaned string, made provenance.Block)
}

// Projections writes a projection, replacing whatever the key held, and
// answers where it now lives.
type Projections interface {
	Put(ctx context.Context, key, markdown string) (string, error)
}

// Source is a capture already in custody. Open reads its bytes and nothing
// here writes them. URL, where custody can mint one, answers a short-lived URL
// a Fetcher reads the same bytes from; nil where it cannot. RunID is the run
// extracting it, where one is recorded.
// Facts are custody's: what the capture's sidecar says, which the projection
// states over whatever the document says of itself.
type Source struct {
	Name        string
	MediaType   string
	ContentHash string
	RunID       string
	Facts       Facts
	Open        func() (io.ReadCloser, error)
	URL         func(ctx context.Context) (string, error)
}

// Projection is the note written for one content hash: the capture's hash it
// is keyed to, and the note's own. Raw is the converter's markdown kept beside
// it, and Declined why the note's text is the same. Provenance is the note's.
type Projection struct {
	ContentHash  string
	MarkdownHash string
	Key          string
	Location     string
	Raw          Written
	Declined     string
	Provenance   provenance.Block
}

// Written is one markdown object and where it now lives.
type Written struct {
	MarkdownHash string
	Key          string
	Location     string
}

// Extractor converts a capture and projects the markdown under its content
// hash.
type Extractor struct {
	converter   Converter
	cleaner     Cleaner
	projections Projections
}

// NewExtractor returns an Extractor.
func NewExtractor(converter Converter, cleaner Cleaner, projections Projections) *Extractor {
	return &Extractor{converter: converter, cleaner: cleaner, projections: projections}
}

// Extract converts src, writes the converter's markdown under the raw key,
// and writes its cleaning — or, declined, the raw markdown again — under the
// key readers read, as a note whose provenance says which: a declined one says
// so, or it would be the raw text passing for a model's cleaning of it. The
// raw projection is no note; it is the converter's, byte for byte.
func (e *Extractor) Extract(ctx context.Context, src Source) (Projection, error) {
	if !domain.Convertible(src.MediaType) {
		return Projection{}, fmt.Errorf("%w: %s (%s)", ErrNotConvertible, src.Name, src.MediaType)
	}
	key, err := artifact.ProjectionKey(src.ContentHash)
	if err != nil {
		return Projection{}, err
	}
	rawKey, err := domain.RawProjectionKey(src.ContentHash)
	if err != nil {
		return Projection{}, err
	}
	conversion, err := convert(ctx, e.converter, src)
	if err != nil {
		return Projection{}, err
	}
	markdown := conversion.Markdown

	// The raw markdown is written first: it is the measurement, and a
	// cleaning that never returns must not take it with it.
	raw, err := e.put(ctx, src.Name, rawKey, markdown)
	if err != nil {
		return Projection{}, err
	}
	cleaned, made := e.cleaner.Clean(ctx, markdown)
	if cleaned == "" {
		cleaned = markdown
	}
	made = made.Stamped()
	made.RunID, made.Inputs = src.RunID, []string{src.ContentHash, raw.MarkdownHash}
	made.Converter = conversion.Converter
	note := RenderNote(Note{Facts: src.Facts.Or(conversion.Facts), Body: cleaned, Provenance: made})
	projection, err := e.put(ctx, src.Name, key, note)
	if err != nil {
		return Projection{}, err
	}
	return Projection{
		ContentHash:  src.ContentHash,
		MarkdownHash: projection.MarkdownHash,
		Key:          projection.Key,
		Location:     projection.Location,
		Raw:          raw,
		Declined:     made.Declined,
		Provenance:   made,
	}, nil
}

// convert converts src, refusing a conversion with no words: it is not a
// projection anybody can read and is never written as one. A Fetcher is handed
// custody's URL where src has one; where none can be minted it is handed the
// bytes, and a refusal of those says why the URL was not offered.
func convert(ctx context.Context, converter Converter, src Source) (domain.Conversion, error) {
	var unsigned error
	if fetcher, ok := converter.(Fetcher); ok && src.URL != nil {
		address, err := src.URL(ctx)
		if err == nil {
			conversion, err := fetcher.ConvertURL(ctx, src.Name, src.MediaType, address)
			if err != nil {
				return domain.Conversion{}, fmt.Errorf("extract: convert %s: %w", src.Name, err)
			}
			return worded(conversion, src.Name)
		}
		unsigned = fmt.Errorf("no URL to it: %w", err)
	}
	conversion, err := convertBytes(ctx, converter, src)
	if err != nil && unsigned != nil {
		return domain.Conversion{}, fmt.Errorf("%w (%w)", err, unsigned)
	}
	return conversion, err
}

func convertBytes(ctx context.Context, converter Converter, src Source) (domain.Conversion, error) {
	body, err := src.Open()
	if err != nil {
		return domain.Conversion{}, fmt.Errorf("extract: open %s: %w", src.Name, err)
	}
	defer func() { _ = body.Close() }()

	conversion, err := converter.Convert(ctx, src.Name, body)
	if err != nil {
		return domain.Conversion{}, fmt.Errorf("extract: convert %s: %w", src.Name, err)
	}
	return worded(conversion, src.Name)
}

func worded(conversion domain.Conversion, name string) (domain.Conversion, error) {
	if strings.TrimSpace(conversion.Markdown) == "" {
		return domain.Conversion{}, fmt.Errorf("%w: %s", ErrEmptyConversion, name)
	}
	return conversion, nil
}

func (e *Extractor) put(ctx context.Context, name, key, markdown string) (Written, error) {
	location, err := e.projections.Put(ctx, key, markdown)
	if err != nil {
		return Written{}, fmt.Errorf("extract: project %s: %w", name, err)
	}
	return Written{MarkdownHash: contenthash.String(markdown), Key: key, Location: location}, nil
}

// ErrNotReadable is a capture that is not an HTML page, and ErrNotArticle one
// that is not a JATS article's XML, each refused before its bytes are opened.
var (
	ErrNotReadable = errors.New("extract: not an HTML page")
	ErrNotArticle  = errors.New("extract: not a JATS article")
)

// ArticleExtractor projects a document converted in-process: an HTML page's
// article, or a JATS full text. It has no cleaner and no raw copy beside it:
// readability is already the pass that drops a page's furniture, JATS has none
// to drop, and the measurement either was derived from is the captured bytes.
type ArticleExtractor struct {
	converter   Converter
	projections Projections
	accepts     func(mediaType string) bool
	refusal     error
}

// NewArticleExtractor returns an ArticleExtractor for HTML pages whose
// converter is handed the page's URL as the name, so it can resolve the page's
// relative links.
func NewArticleExtractor(converter Converter, projections Projections) *ArticleExtractor {
	return &ArticleExtractor{converter: converter, projections: projections, accepts: domain.Readable, refusal: ErrNotReadable}
}

// NewFullTextExtractor returns an ArticleExtractor for JATS full texts.
func NewFullTextExtractor(converter Converter, projections Projections) *ArticleExtractor {
	return &ArticleExtractor{converter: converter, projections: projections, accepts: domain.Article, refusal: ErrNotArticle}
}

// Extract converts src and writes the note under the key readers read. Its
// provenance is derived from the captured bytes alone and is not stamped, so
// the same bytes project to the same note under every release and every run.
func (e *ArticleExtractor) Extract(ctx context.Context, src Source) (Written, error) {
	if !e.accepts(src.MediaType) {
		return Written{}, fmt.Errorf("%w: %s (%s)", e.refusal, src.Name, src.MediaType)
	}
	key, err := artifact.ProjectionKey(src.ContentHash)
	if err != nil {
		return Written{}, err
	}
	conversion, err := convert(ctx, e.converter, src)
	if err != nil {
		return Written{}, err
	}
	note := RenderNote(Note{
		Facts:      src.Facts.Or(conversion.Facts),
		Body:       conversion.Markdown,
		Provenance: provenance.Block{Claim: provenance.Derived, Inputs: []string{src.ContentHash}},
	})
	location, err := e.projections.Put(ctx, key, note)
	if err != nil {
		return Written{}, fmt.Errorf("extract: project %s: %w", src.Name, err)
	}
	return Written{MarkdownHash: contenthash.String(note), Key: key, Location: location}, nil
}
