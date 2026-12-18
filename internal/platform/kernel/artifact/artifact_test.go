package artifact_test

import (
	"errors"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
)

func TestByExtensionNamesAudioByItsExtensionInAnyCase(t *testing.T) {
	if kind, mediaType, ok := artifact.ByExtension("/tmp/Memo.WAV"); !ok || kind != "audio" || mediaType != "audio/wav" {
		t.Fatalf("ByExtension = %q, %q, %v; want audio, audio/wav, true", kind, mediaType, ok)
	}
}

func TestByExtensionDoesNotGuessAnUnknownExtension(t *testing.T) {
	if kind, mediaType, ok := artifact.ByExtension("notes.docx"); ok || kind != "" || mediaType != "" {
		t.Fatalf("ByExtension = %q, %q, %v; want nothing", kind, mediaType, ok)
	}
}

func TestTheProjectionIsKeyedToTheCapturesContentHash(t *testing.T) {
	key, err := artifact.ProjectionKey("sha256:abc123")
	if err != nil {
		t.Fatalf("ProjectionKey: %v", err)
	}
	if key != "extractions/sha256-abc123.md" {
		t.Errorf("ProjectionKey = %q, want extractions/sha256-abc123.md", key)
	}
	for _, bad := range []string{"", "abc123", "sha256:", "sha256:../x", "md5:abc"} {
		if _, err := artifact.ProjectionKey(bad); !errors.Is(err, artifact.ErrContentHash) {
			t.Errorf("ProjectionKey(%q) error = %v, want artifact.ErrContentHash", bad, err)
		}
	}
}
