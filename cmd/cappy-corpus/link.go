package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"path"

	"github.com/morris-frank/cappy/internal/extract/adapter/readability"
	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	extractdomain "github.com/morris-frank/cappy/internal/extract/domain"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	"github.com/morris-frank/cappy/internal/intake/adapter/link"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

// newLinkFetcher is the one door a link leaves the process through, a
// variable so tests can reach a loopback server the real dialer refuses.
var newLinkFetcher = func() *link.Client { return link.New() }

// A CAPPY_READER_URL fallback — handing a page a readability pass could not
// read to a hosted reader such as r.jina.ai — is deliberately absent: it would
// send the URL somewhere other than its own server, which is the one thing
// this capture promises not to do. What would bring it back is a page corpus
// readability measurably fails on, and a decision that sending those URLs to a
// third party is acceptable.

// docExtensions names a fetched document whose URL's own path carries no
// extension, so the converter is handed a file name that says what it is.
var docExtensions = map[string]string{
	"application/pdf": ".pdf",
}

// captureLink fetches rawURL and stores the bytes with the fetch's own facts
// beside them: the URL as typed is the locator, the URL after redirects the
// source URL, and the response's arrival the capture time. Custody is the
// bytes exactly as received, under intake/link/ through artifactstore, the
// locator the URL as typed, association.sourceUrl the final URL and
// capturedAt the moment the response arrived. A login redirect fails the
// fetch, so the capture stores nothing.
func captureLink(ctx context.Context, store artifactstore.Store, runID runlogdomain.RunID, rawURL string) (artifactstore.Result, error) {
	fetched, err := newLinkFetcher().Fetch(ctx, rawURL)
	if err != nil {
		return artifactstore.Result{}, err
	}
	defer func() { _ = fetched.Body.Close() }()
	id, err := intakeidgen.New().NewIntakeID()
	if err != nil {
		return artifactstore.Result{}, err
	}
	stored, err := store.Put(ctx, artifactstore.Request{
		IntakeID:     id,
		RunID:        intakedomain.RunRef(runID),
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindLink, Locator: rawURL},
		ArtifactKind: linkKind(fetched.Final, fetched.MediaType),
		MediaType:    fetched.MediaType,
		CapturedAt:   fetched.FetchedAt,
		Association:  intakedomain.Association{SourceURL: fetched.Final},
		Body:         fetched.Body,
		// A page that changed since it was last captured is a new capture of
		// it, beside the first: a link has no revision anybody asserted, and
		// refusing would make the second capture of any live page fail.
		OnChanged: artifactstore.OnChangedCapture,
	})
	if err == nil {
		noteStored(ctx, stored)
	}
	return stored, err
}

func linkKind(final, mediaType string) string {
	switch {
	case extractdomain.Readable(mediaType):
		return intakedomain.KindPage
	case extractdomain.Convertible(mediaType):
		return intakedomain.KindDocument
	}
	return intakedomain.KindFile
}

// projectLink writes the markdown of what was just stored, read back from
// custody rather than from the network, so the projection is of the bytes
// held and not of a second fetch.
func projectLink(ctx context.Context, extractor *extractapp.Extractor, projections projectionStore, store artifactstore.Store, runID string, stored artifactstore.Result) ([]runlogapp.Artifact, string, error) {
	intake := stored.Intake
	src := extractapp.Source{
		Name:        intake.Association.SourceURL,
		MediaType:   intake.Artifact.MediaType,
		ContentHash: intake.Artifact.ContentHash,
		RunID:       runID,
		Facts:       captureFacts(intake),
		Open: func() (io.ReadCloser, error) {
			data, err := store.Read(ctx, stored.Key)
			if err != nil {
				return nil, err
			}
			return io.NopCloser(bytes.NewReader(data)), nil
		},
		URL: custodyURL(projections.store, stored.Key),
	}
	switch intake.Artifact.Kind {
	case intakedomain.KindPage:
		written, err := extractapp.NewArticleExtractor(readability.New(), projections).Extract(ctx, src)
		if err != nil {
			return nil, "", err
		}
		return []runlogapp.Artifact{{Ref: artifact.Ref{Kind: "markdown", Location: written.Location, ContentHash: written.MarkdownHash, MediaType: "text/markdown"}}}, "", nil
	case intakedomain.KindDocument:
		if extractor == nil {
			return nil, "", nil
		}
		src.Name = docName(intake.Association.SourceURL, intake.Artifact.MediaType)
		projection, err := extractor.Extract(ctx, src)
		if err != nil {
			return nil, "", err
		}
		return []runlogapp.Artifact{
			{Ref: artifact.Ref{Kind: "markdown", Location: projection.Location, ContentHash: projection.MarkdownHash, MediaType: "text/markdown"}},
			{Ref: artifact.Ref{Kind: "markdown", Location: projection.Raw.Location, ContentHash: projection.Raw.MarkdownHash, MediaType: "text/markdown"}},
		}, projection.Declined, nil
	}
	if extractor != nil {
		return nil, "", cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%w: %s (%s)", extractapp.ErrNotConvertible, src.Name, src.MediaType))
	}
	return nil, "", nil
}

// docName is the last segment of the final URL's path, given the extension
// its media type implies where it has none.
func docName(final, mediaType string) string {
	name := "document"
	if u, err := url.Parse(final); err == nil && path.Base(u.Path) != "/" && path.Base(u.Path) != "." {
		name = path.Base(u.Path)
	}
	if ext := docExtensions[mediaType]; ext != "" && path.Ext(name) == "" {
		name += ext
	}
	return name
}
