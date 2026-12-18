package domain

import (
	"errors"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
)

func TestAPDFIsConvertibleAndNothingElseIs(t *testing.T) {
	for mediaType, want := range map[string]bool{
		"application/pdf": true,
		// Mistral OCR reads PDFs alone: an office document is held, not converted.
		"application/zip": false,
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document": false,
		"text/html": false,
		"audio/wav": false,
		"":          false,
	} {
		if got := Convertible(mediaType); got != want {
			t.Errorf("Convertible(%q) = %v, want %v", mediaType, got, want)
		}
	}
}

func TestAnHTMLPageIsReadableAndNothingElseIs(t *testing.T) {
	for mediaType, want := range map[string]bool{
		"text/html": true, "application/xhtml+xml": true, "application/pdf": false, "text/plain": false,
	} {
		if got := Readable(mediaType); got != want {
			t.Errorf("Readable(%q) = %v, want %v", mediaType, got, want)
		}
	}
}

func TestTheRawProjectionSitsBesideTheCleanedOneUnderTheSameHash(t *testing.T) {
	key, err := RawProjectionKey("sha256:abc123")
	if err != nil || key != "extractions/sha256-abc123.raw.md" {
		t.Errorf("RawProjectionKey = %q, %v, want extractions/sha256-abc123.raw.md", key, err)
	}
	if _, err := RawProjectionKey("md5:abc"); !errors.Is(err, artifact.ErrContentHash) {
		t.Errorf("RawProjectionKey(md5) error = %v, want ErrContentHash", err)
	}
}
