// Package domain holds what an extraction is: which captures can be turned
// into markdown, and where the converter's raw markdown of one lives. Where
// the projection itself lives is internal/platform/kernel/artifact's
// ProjectionKey, since the desk reads it and may not link extract.
//
// The markdown is a projection and never custody. It is keyed to the content
// hash of the bytes it was converted from, so it can be regenerated from them
// at any time and replaced freely, and the captured bytes are never touched.
//
// Its callers are cmd/cappy-corpus's: the feed, literature and
// Zotero pulls, and `corpus rebuild`; TestBinaryLinks denies this context to
// cappy-worker.
package domain

import (
	"strings"

	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
)

// Convertible says whether a capture of this detected media type is a PDF,
// the one format Mistral OCR reads. An office document is not: it is held, and
// a projection of it says it was not converted.
func Convertible(mediaType string) bool {
	return mediaType == "application/pdf"
}

// Readable says whether a capture is an HTML page, whose article is
// converted in-process rather than by OCR.
func Readable(mediaType string) bool {
	return mediaType == "text/html" || mediaType == "application/xhtml+xml"
}

// Article says whether a capture is XML, as a JATS full text is held, whose
// article is converted in-process rather than by OCR.
func Article(mediaType string) bool {
	return mediaType == "application/xml" || mediaType == "text/xml"
}

// RawProjectionKey is where the converter's markdown lives before cleaning:
// beside the projection, artifact.ProjectionKey, under the same content hash.
// The projection readers get is derived from it, so it is kept rather than
// overwritten.
func RawProjectionKey(contentHash string) (string, error) {
	key, err := artifact.ProjectionKey(contentHash)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(key, ".md") + ".raw.md", nil
}
