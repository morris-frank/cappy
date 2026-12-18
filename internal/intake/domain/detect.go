package domain

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
)

// Origin says what produced the bytes, as distinct from what they are. A
// media type answers "this is an MPEG-4 audio file"; an Origin answers "this
// is a transcript Slack wrote for a huddle", which is the thing a later
// conversion step would have to branch on.
//
// Only the values something can actually produce exist (AGENTS.md, "modelled
// state must be reachable"), and they are produced by Detect below and by
// nothing else. A connector's capture leaves Origin empty: it took custody of
// bytes a source handed it and never sniffed them, and an empty Origin says
// that honestly where OriginUnknown would claim a detection that never ran.
type Origin string

const (
	// OriginPlainMedia is audio or video with nothing on top of it: the
	// container is one Detect recognises and no producer left a mark in it.
	OriginPlainMedia Origin = "plain-media"
	// OriginSlackHuddle is a transcript Slack wrote for a huddle: its header
	// line and its `@name [m:ss]:` turns, both, and never the file's name.
	OriginSlackHuddle Origin = "slack-huddle"
	// OriginUnknown is a detection that ran and recognised nothing. It is not
	// the same as an absent Origin, which is a detection that never ran.
	OriginUnknown Origin = "unknown"
)

// A Google Recorder origin is deliberately absent. Google Recorder shares a
// recording as an ordinary MPEG-4 audio file, so telling one from any other
// .m4a means matching a marker that app writes into the container's metadata —
// and no Google Recorder file has ever been in front of this repository to
// read that marker off. A detector built from a guessed marker is worse than
// no detector: it answers plain-media for every real recording while looking
// like it covers them, and nothing reports it.
//
// What brings it back is one real export under testdata/, which is where the
// marker comes from. AGENTS.md, "the corpus defines the contract": a format
// that has never met the corpus has been tested against its own assumptions.

// The kinds a capture of local bytes can be: what Detect's signatures report,
// and "file" for bytes it recognised nothing in. The extension fallback only
// ever names an audio type, so it adds none. A new signature whose top-level
// media type is not here is a new kind, and belongs in this list.
const (
	KindAudio = "audio"
	KindVideo = "video"
	// KindTranscript is the meeting unit's own word for words somebody spoke,
	// so a detected transcript is assembled exactly as a fetched one is.
	KindTranscript = "transcript"
	KindFile       = "file"
)

// The kinds a fetched link can be, decided by the media type its server
// asserted: a page, a PDF a converter reads, or bytes that are neither.
const (
	KindPage     = "page"
	KindDocument = "document"
)

// LinkKinds is that set closed, in the order help lists it.
var LinkKinds = []string{KindPage, KindDocument, KindFile}

// DetectedKinds is that set closed, in the order help lists it. `add`'s help
// names these kinds, because a file's kind is whatever its bytes are.
var DetectedKinds = []string{KindAudio, KindVideo, KindTranscript, KindFile}

// Detection is what the bytes turned out to be. Kind and MediaType describe
// the artifact; Origin describes what made it.
type Detection struct {
	Origin    Origin
	Kind      string
	MediaType string
}

// Detect reads a prefix of r — and, for a zip, its central directory — and
// reports what the bytes are. It reads through ReadAt rather than from a
// stream, so it never disturbs a caller's read offset and can be run beside a
// hash over the same open file.
//
// A detection that recognises nothing is OriginUnknown with an empty
// MediaType. Detect never guesses from a name: the caller owns the fallback,
// and a fallback that lived here would be indistinguishable from evidence.
func Detect(r io.ReaderAt, size int64) Detection {
	head := make([]byte, min(size, headBytes))
	n, err := r.ReadAt(head, 0)
	if err != nil && n == 0 {
		return Detection{Origin: OriginUnknown}
	}
	head = head[:n]

	if mediaType := sniffMediaType(head); mediaType != "" {
		kind, _, _ := strings.Cut(mediaType, "/")
		origin := OriginUnknown
		if kind == KindAudio || kind == KindVideo {
			origin = OriginPlainMedia
		} else {
			kind = KindFile
		}
		return Detection{Origin: origin, Kind: kind, MediaType: mediaType}
	}
	if isSlackHuddle(head) {
		return Detection{Origin: OriginSlackHuddle, Kind: KindTranscript, MediaType: huddleMediaType}
	}

	return Detection{Origin: OriginUnknown}
}

// headBytes is how much of an artifact Detect will look at. Every signal below
// lives in the container's first header, so this is generous rather than
// tuned — and it is bounded on purpose: a capture reads whatever a human
// handed it, and a detector that sized a buffer from the file would let a
// large file decide how much memory to take.
const headBytes = 4096

const zipMediaType = "application/zip"

// sniffMediaType matches container magic. It is a table of signatures rather
// than http.DetectContentType because that function answers "what may a
// browser safely render", which is a different question — it reports
// application/octet-stream for FLAC and Matroska, and audio/mpeg for anything
// starting ID3 whatever follows.
func sniffMediaType(head []byte) string {
	switch {
	case len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WAVE")):
		return "audio/wav"
	case bytes.HasPrefix(head, []byte("fLaC")):
		return "audio/flac"
	case bytes.HasPrefix(head, []byte("OggS")):
		// Ogg is a container for several codecs and the codec's own header sits
		// in the first page, so the distinction is readable here rather than
		// being a guess deferred to the extension.
		if bytes.Contains(head, []byte("OpusHead")) {
			return "audio/opus"
		}
		return "audio/ogg"
	case bytes.HasPrefix(head, []byte("\x1a\x45\xdf\xa3")):
		if bytes.Contains(head, []byte("webm")) {
			return "video/webm"
		}
		return "video/x-matroska"
	case bytes.HasPrefix(head, []byte("PK\x03\x04")):
		return zipMediaType
	case bytes.HasPrefix(head, []byte("%PDF-")):
		return "application/pdf"
	case isMPEGAudio(head):
		return "audio/mpeg"
	}

	if len(head) >= 12 && bytes.Equal(head[4:8], []byte("ftyp")) {
		return isoBMFFMediaType(head)
	}
	return ""
}

// isoBMFFMediaType reads the ISO base media file's major brand and its
// compatible-brands list. Audio-only MPEG-4 and video MPEG-4 are the same
// container, and only the brand separates them — an .m4a and an .mp4 are
// byte-identical for the first four bytes of the box.
func isoBMFFMediaType(head []byte) string {
	brands := [][]byte{head[8:12]}
	for at := 16; at+4 <= len(head) && at+4 <= int(binary.BigEndian.Uint32(head[:4])); at += 4 {
		brands = append(brands, head[at:at+4])
	}
	for _, brand := range brands {
		switch string(brand) {
		case "M4A ":
			return "audio/mp4"
		case "qt  ":
			return "video/quicktime"
		}
	}
	return "video/mp4"
}

// isMPEGAudio matches an ID3v2 tag or a bare MPEG audio frame header. The
// frame sync is eleven set bits, and the four bits after it must name a real
// version and layer — without that check every byte pair 0xFF 0xF? would read
// as MP3, which is most of the way to matching arbitrary binary.
func isMPEGAudio(head []byte) bool {
	if bytes.HasPrefix(head, []byte("ID3")) {
		return true
	}
	if len(head) < 2 || head[0] != 0xff || head[1]&0xe0 != 0xe0 {
		return false
	}
	version, layer := head[1]&0x18, head[1]&0x06
	return version != 0x08 && layer != 0x00
}
