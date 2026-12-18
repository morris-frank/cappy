package domain_test

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

func TestDetect_ReadsTheContainerAndNotTheName(t *testing.T) {
	tests := []struct {
		name      string
		bytes     []byte
		origin    domain.Origin
		kind      string
		mediaType string
	}{
		{"wav", []byte("RIFF\x24\x08\x00\x00WAVEfmt "), domain.OriginPlainMedia, "audio", "audio/wav"},
		{"flac", []byte("fLaC\x00\x00\x00\x22"), domain.OriginPlainMedia, "audio", "audio/flac"},
		{"ogg vorbis", []byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00\x01vorbis"), domain.OriginPlainMedia, "audio", "audio/ogg"},
		{"ogg opus", []byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00OpusHead"), domain.OriginPlainMedia, "audio", "audio/opus"},
		{"webm", append([]byte("\x1a\x45\xdf\xa3\x01\x00\x00\x00"), []byte("\x42\x82\x84webm")...), domain.OriginPlainMedia, "video", "video/webm"},
		{"matroska", append([]byte("\x1a\x45\xdf\xa3\x01\x00\x00\x00"), []byte("\x42\x82\x88matroska")...), domain.OriginPlainMedia, "video", "video/x-matroska"},
		{"mp3 with an id3 tag", []byte("ID3\x04\x00\x00\x00\x00\x00\x00"), domain.OriginPlainMedia, "audio", "audio/mpeg"},
		{"bare mp3 frame", []byte("\xff\xfb\x90\x64\x00\x00\x00\x00"), domain.OriginPlainMedia, "audio", "audio/mpeg"},
		{"m4a by major brand", ftyp("M4A ", "isom", "mp42"), domain.OriginPlainMedia, "audio", "audio/mp4"},
		{"m4a by compatible brand", ftyp("isom", "M4A ", "mp42"), domain.OriginPlainMedia, "audio", "audio/mp4"},
		{"quicktime", ftyp("qt  "), domain.OriginPlainMedia, "video", "video/quicktime"},
		{"mp4 video", ftyp("isom", "iso2", "avc1", "mp41"), domain.OriginPlainMedia, "video", "video/mp4"},
		// A pdf is neither audio nor video, so it is a recognised media type
		// with no origin claim attached to it — the bytes say what it is and
		// nothing says what made it.
		{"pdf", []byte("%PDF-1.7\n%\xe2\xe3\xcf\xd3"), domain.OriginUnknown, "file", "application/pdf"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := domain.Detect(bytes.NewReader(test.bytes), int64(len(test.bytes)))
			want := domain.Detection{Origin: test.origin, Kind: test.kind, MediaType: test.mediaType}
			if got != want {
				t.Errorf("Detect() = %+v, want %+v", got, want)
			}
			// The set add's help lists is closed over what Detect reports.
			if !slices.Contains(domain.DetectedKinds, got.Kind) {
				t.Errorf("Detect() kind %q is not in DetectedKinds %v", got.Kind, domain.DetectedKinds)
			}
		})
	}
}

// Detect answers about the bytes or not at all. A caller wanting a name-based
// fallback owns it, and the adapter that has one keeps Origin unknown there
// rather than letting an extension become evidence of a producer.
func TestDetect_BytesItDoesNotRecognizeAreUnknownAndUnnamed(t *testing.T) {
	for _, test := range []struct {
		name  string
		bytes []byte
	}{
		{"empty", nil},
		{"json", []byte("{\"meeting\": true}")},
		{"adts aac, a real format with no signature here", []byte("\xff\xf1\x50\x80\x00\x1f\xfc")},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := domain.Detect(bytes.NewReader(test.bytes), int64(len(test.bytes)))
			want := domain.Detection{Origin: domain.OriginUnknown}
			if got != want {
				t.Errorf("Detect() = %+v, want %+v", got, want)
			}
		})
	}
}

// ftyp builds an ISO base media file's first box: a length, the box name, a
// major brand, a minor version and the compatible brands.
func ftyp(major string, compatible ...string) []byte {
	box := make([]byte, 4)
	binary.BigEndian.PutUint32(box, uint32(16+4*len(compatible)))
	box = append(box, "ftyp"...)
	box = append(box, major...)
	box = append(box, 0, 0, 2, 0)
	for _, brand := range compatible {
		box = append(box, brand...)
	}
	return box
}
