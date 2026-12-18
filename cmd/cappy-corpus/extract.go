package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/extract/adapter/openrouterocr"
	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	llmopenrouter "github.com/morris-frank/cappy/internal/llm/adapter/openrouter"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// The OpenRouter key every model pass here spends — a document's Mistral OCR
// and its cleaning,
// the hosted per-reader summaries, the transcript proposer serve's page
// asks, and the session titles corpus rebuild predicts — named as cmd/cappy-worker names it: one account,
// the same two names.
var openrouterCredentialNames = []string{"CAPPY_OPENROUTER_API_KEY", "OPENROUTER_API_KEY"}

// newCompleter builds the port every model pass here asks through, a variable
// so tests can drive extraction and the summaries end to end without a paid call.
var newCompleter = func(apiKey string) llmapp.Completer {
	return llmopenrouter.New(apiKey)
}

// projectionCleaner adapts internal/llm's cleaning pass to the port extract
// owns. With no key it declines every cleaning, and never fails a capture: the
// raw projection is a projection anybody can read. A declined, refused or
// unkeyed pass (no CAPPY_OPENROUTER_API_KEY) projects the raw markdown, and
// ingest says why on stderr.
type projectionCleaner struct {
	cleaner *llmapp.Cleaner
	noKey   error
}

func newProjectionCleaner() projectionCleaner {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return projectionCleaner{noKey: err}
	}
	return projectionCleaner{cleaner: llmapp.NewCleaner(newCompleter(apiKey))}
}

func (p projectionCleaner) Clean(ctx context.Context, markdown string) (string, provenance.Block) {
	cleaning := llmapp.DeclinedCleaning(markdown, fmt.Sprint(p.noKey))
	if p.cleaner != nil {
		cleaning = p.cleaner.Clean(ctx, markdown)
	}
	return cleaning.Cleaned, cleaning.Provenance()
}

// envConverter names what turns a captured PDF into markdown: converterMistral,
// OpenRouter's file parser under Mistral OCR, the only one. Unset is Mistral;
// anything else is exit 2. A docling-serve converter is deliberately absent:
// the operator does not run the service, and what would bring it back is a
// format Mistral cannot read that a capture needs projected.
const (
	envConverter     = "CAPPY_EXTRACT_CONVERTER"
	converterMistral = "mistral-ocr"
)

// signedURLTTL is how long OpenRouter may fetch a document by the URL custody
// signs for it: one conversion, never the next pass.
const signedURLTTL = 15 * time.Minute

// newOCRConverter builds Mistral-via-OpenRouter, a variable so tests can point
// it at a fixture rather than a paid call.
var newOCRConverter = func(apiKey string) extractapp.Converter {
	return openrouterocr.New(apiKey)
}

// newExtractor resolves the chosen converter's configuration, and its absence
// is exit 4 before anything is captured or spent.
func newExtractor() (*extractapp.Extractor, error) {
	converter, err := newConverter()
	if err != nil {
		return nil, err
	}
	store, err := dataStore()
	if err != nil {
		return nil, err
	}
	return extractapp.NewExtractor(converter, newProjectionCleaner(), projectionStore{store}), nil
}

func newConverter() (extractapp.Converter, error) {
	switch chosen := os.Getenv(envConverter); chosen {
	case "", converterMistral:
		apiKey, err := secrets.Resolve(openrouterCredentialNames...)
		if err != nil {
			return nil, cli.NewExitError(exitDependencyUnavailable, fmt.Errorf("%s %s needs OpenRouter's key: %w", envConverter, converterMistral, err))
		}
		return newOCRConverter(apiKey), nil
	default:
		return nil, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%s is %q, want %s", envConverter, chosen, converterMistral))
	}
}

// custodyURL is a short-lived URL to key in data, for a converter that would
// rather fetch a document than be sent it: nil where data cannot sign one,
// which is every store but a hosted bucket.
func custodyURL(data objectstore.Store, key string) func(context.Context) (string, error) {
	signer, ok := data.(objectstore.URLSigner)
	if !ok {
		return nil
	}
	return func(ctx context.Context) (string, error) { return signer.SignedURL(ctx, key, signedURLTTL) }
}

// captureFacts is what a capture's sidecar holds about the document, as its
// projection's frontmatter states it. The date is the one the source stated,
// never custody's: a capture's arrival is a claim about cappy.
func captureFacts(intake intakedomain.Intake) extractapp.Facts {
	facts := extractapp.Facts{
		Title:      intake.Association.Title,
		SourceKind: string(intake.Source.Kind),
		Locator:    intake.Source.Locator,
		URL:        intake.Association.SourceURL,
	}
	if at := intake.Association.OccurredAt; !at.IsZero() {
		facts.Date = at.UTC().Format(time.DateOnly)
	}
	return facts
}

// projectionStore writes a projection over whatever its key held. A projection
// is regenerable and not custody, which is the one reason Replace is allowed
// to follow an ErrExists here.
type projectionStore struct{ store objectstore.Store }

func (p projectionStore) Put(ctx context.Context, key, markdown string) (string, error) {
	err := p.store.Create(ctx, key, strings.NewReader(markdown))
	if errors.Is(err, objectstore.ErrExists) {
		var current objectstore.Object
		if current, err = p.store.Get(ctx, key); err == nil {
			err = p.store.Replace(ctx, key, []byte(markdown), current.Generation)
		}
	}
	if err != nil {
		return "", err
	}
	return p.store.Location(key), nil
}
