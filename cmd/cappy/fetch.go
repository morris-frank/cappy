package main

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/hostedcustody"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// The listener the desk reads hosted custody from and who it reads as, beside
// the worker's: CAPPY_CORPUS_URL pins `cappy-corpus serve`, unset [fetch] url names
// it, and who reads is token_source.go's: `cappy login`'s sign-in, or
// CAPPY_CORPUS_TOKEN's pasted IAP bearer overriding it.
const (
	envCorpusURL   = "CAPPY_CORPUS_URL"
	envCorpusToken = "CAPPY_CORPUS_TOKEN"
)

// corpusPrefix is serve's route prefix, corpus/app's Prefix, which the desk
// may not import: the routes are the wire, and the wire is spelled here.
const corpusPrefix = "/v1"

// heldCapture is one row of serve's capture-list answer, decoded into the
// desk's own values: the route's types are internal/surface/corpus's, which
// no client imports. Its facts are what [fetch] narrows a vault render by.
type heldCapture struct {
	Key         string    `json:"key"`
	Source      string    `json:"source"`
	Kind        string    `json:"kind"`
	CapturedAt  time.Time `json:"capturedAt"`
	ContentHash string    `json:"contentHash"`
}

type holdings struct {
	Captures []heldCapture `json:"captures"`
}

// fetchScope is [fetch]'s narrowing of a vault render, none of it required:
// the whole is already only the reader's, and its sources intake/domain's
// CopiedSources. Unset, exclude_kinds
// is deskExcludeKinds.
type fetchScope struct {
	sources []string
	kinds   []string
	exclude []string
	since   time.Time
}

// deskExcludeKinds is what the desk leaves hosted unless [fetch] exclude_kinds
// says otherwise: the meeting videos, which no note is rendered from and which
// made a first setup a download of gigabytes. Not Zotero's attachments: an
// item with a file is held as that file alone, so excluding them drops the item.
var deskExcludeKinds = []string{"recording"}

// optInSources is what an unset [fetch] sources leaves hosted: Slack and agent
// sessions, each in the tens of thousands of files on a busy account, come
// only to a desk whose sources name them.
var optInSources = []intakedomain.SourceKind{intakedomain.SourceKindSlack, intakedomain.SourceKindSessions}

func accountScope(stated config.Fetch) (fetchScope, error) {
	on, err := intakedomain.CopiedSources(stated.Sources)
	if err != nil {
		return fetchScope{}, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("[fetch] %w", err))
	}
	scope := fetchScope{kinds: stated.Kinds, exclude: stated.ExcludeKinds}
	if scope.exclude == nil {
		scope.exclude = deskExcludeKinds
	}
	for _, kind := range on {
		if len(stated.Sources) == 0 && slices.Contains(optInSources, kind) {
			continue
		}
		scope.sources = append(scope.sources, string(kind))
	}
	if stated.Since != "" {
		if scope.since, err = time.Parse(time.DateOnly, stated.Since); err != nil {
			return fetchScope{}, cli.NewExitError(cli.ExitInvalidInvocation,
				fmt.Errorf("[fetch] since %q is not a YYYY-MM-DD date", stated.Since))
		}
	}
	return scope, nil
}

func (s fetchScope) allows(c heldCapture) bool {
	return slices.Contains(s.sources, c.Source) &&
		(len(s.kinds) == 0 || slices.Contains(s.kinds, c.Kind)) &&
		!slices.Contains(s.exclude, c.Kind) &&
		!c.CapturedAt.Before(s.since)
}

// corpusCustody is serve's corpus routes as the desk reads them: vault-changes,
// corpus-status, capture-list and capture-read.
type corpusCustody struct {
	base   string
	hosted hostedcustody.Client
}

// corpusPage is the listener's address: CAPPY_CORPUS_URL, else [fetch] url,
// else the hosted one, and "" where none is known.
func corpusPage(stated config.Fetch, getenv func(string) string) string {
	base := strings.TrimSpace(getenv(envCorpusURL))
	if base == "" {
		base = strings.TrimSpace(stated.URL)
	}
	if base == "" {
		base = hostedCorpus
	}
	return strings.TrimRight(base, "/")
}

// corpusSource is the listener at corpusPage; none, or no token, is exit 4.
func corpusSource(ctx context.Context, stated config.Fetch, getenv func(string) string) (corpusCustody, error) {
	base := corpusPage(stated, getenv)
	if base == "" {
		return corpusCustody{}, cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("no corpus: %s is unset, config.toml's [fetch] names no url, and this build was stamped with no hosted corpus", envCorpusURL))
	}
	tokens := newTokenSource(getenv, envCorpusToken, gceAccount)
	token, err := tokens.token(ctx, base)
	if err != nil {
		return corpusCustody{}, err
	}
	base = tokens.hosted(base)
	// Signed per request: a first fetch outlives one access token. Serve
	// renders the reader's whole vault before each vault-changes page's first
	// byte, close to a minute on today's corpus, so the 60s default cut every
	// page off and a reset never finished.
	client := tokens.client(httpx.New(httpx.WithTimeout(5*time.Minute), httpx.WithResponseHeaderTimeout(5*time.Minute)))
	return corpusCustody{base: base, hosted: hostedcustody.New(base, token, hostedcustody.WithHTTPClient(client))}, nil
}

func (c corpusCustody) Get(ctx context.Context, key string) (objectstore.Object, error) {
	var object struct {
		Data []byte `json:"data"`
	}
	if err := c.hosted.Read(ctx, corpusPrefix+"/object", url.Values{"key": {key}}, &object); err != nil {
		return objectstore.Object{}, err
	}
	return objectstore.Object{Data: object.Data}, nil
}

// document is a meeting document by its hash, as the reader may read it.
func (c corpusCustody) document(ctx context.Context, hash string) ([]byte, error) {
	object, err := c.Get(ctx, hash)
	return object.Data, err
}
