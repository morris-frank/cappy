// Package artifact is the shared kernel for an artifact reference: the kind,
// location, content hash and media type every context that names bytes
// agrees on, and the one media-type table they are described by.
//
// It holds values only and opens nothing: a content hash is computed by
// internal/platform/contenthash, which reads files, and handed here. It
// replaced intake's CapturedArtifact, runlog's ArtifactRef and its recorder's
// Artifact each spelling the four fields out, and the two copies of the
// extension table the cappy-worker mirror had forced apart: cappy-worker may not link
// internal/intake, and every binary may link the kernel.
package artifact

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Ref is what any artifact reference says about its bytes. A context's own
// reference embeds it and adds what only that context knows.
type Ref struct {
	Kind        string
	Location    string
	ContentHash string
	MediaType   string
}

// FallbackKind and FallbackMediaType describe bytes nothing recognised.
const (
	FallbackKind      = "file"
	FallbackMediaType = "application/octet-stream"
)

// mediaTypeByExtension is an explicit table, not mime.TypeByExtension: that
// function consults the host's system mime database (e.g. /etc/mime.types),
// which is environment-dependent — the same ".wav" resolves to "audio/x-wav"
// on one machine and something else, or nothing, on another. A fixed table
// keeps a recorded media type identical across every machine it is written
// on.
var mediaTypeByExtension = map[string]string{
	".wav":  "audio/wav",
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".flac": "audio/flac",
	".ogg":  "audio/ogg",
	".opus": "audio/opus",
	".aac":  "audio/aac",
}

// ByExtension is the kind and media type path's extension names, and false
// where the table does not know it. A name is what somebody called the file,
// not evidence of what it is: a caller that can read the bytes asks them
// first.
func ByExtension(path string) (kind, mediaType string, ok bool) {
	mediaType, ok = mediaTypeByExtension[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return "", "", false
	}
	kind, _, _ = strings.Cut(mediaType, "/")
	return kind, mediaType, true
}

// ErrContentHash is a content hash a projection cannot be keyed to.
var ErrContentHash = errors.New("artifact: not a sha256 content hash")

// ProjectionKey is where, in a data root, the markdown cappy derived from the
// bytes hashing to contentHash lives: one object per content hash, so two
// captures of one file share one projection. extract writes it; cappy-corpus
// serves it, and the desk renders a capture taken on its machine from it,
// which is why the key is here and not in extract, which the desk may not link.
func ProjectionKey(contentHash string) (string, error) {
	hex, ok := strings.CutPrefix(contentHash, "sha256:")
	if !ok || hex == "" || strings.Trim(hex, "0123456789abcdef") != "" {
		return "", fmt.Errorf("%w: %q", ErrContentHash, contentHash)
	}
	return "extractions/sha256-" + hex + ".md", nil
}
