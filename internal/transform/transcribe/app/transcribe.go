// Package app holds transcribe's use cases and the ports they need: one
// backend's transcription, and a consensus of several (consensus.go) whose
// alignment and voting rules live in transcribe/domain. A Transcript is a
// plain, backend-agnostic description of what came back.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

// Utterance is one speaker turn OpenRouter (or a future backend) attributed
// to a single speaker label. Start/End are milliseconds from the start of
// the recording, kept as the backend reports them rather than converted to
// time.Duration here — this package does not yet have a use for the
// distinction, and converting eagerly would just be lossy busywork.
// Words, where a backend reports them, are the utterance's words one by one.
type Utterance struct {
	Speaker string
	Text    string
	Start   int64
	End     int64
	Words   []Word
}

// Word is one word of an utterance, timed in milliseconds like it. Heard and
// Settled are a consensus's provenance, empty from a single backend: the
// engines that heard the word as written, and whether a settling model chose
// it where the engines disagreed.
type Word struct {
	Text       string
	Start, End int64
	Heard      []string
	Settled    bool
}

// Transcript is transcribe's own description of a completed transcription.
// Text is only meaningful when Utterances is empty: a backend that cannot or
// does not diarize still needs to report something. Model is the backend's
// speech model, and Audio the content hash of the bytes it was handed, which
// stay the original bytes even where Transcoded says the model heard others.
// Transcoded names what re-encoded the audio before the model heard it, empty
// where the model was sent the bytes as read.
type Transcript struct {
	Utterances []Utterance
	Text       string
	Model      string
	Audio      string
	Transcoded string
}

// Backend transcribes one audio or video file. audio is a reader over the
// file's raw bytes as found on disk — nothing is extracted or transcoded
// before this call. A backend may re-encode them for its provider, and then
// says so in Transcript.Transcoded; it reads audio to its end either way, so
// the hash Transcriber takes is the original file's. filename is a hint only
// (e.g. for provider-side diagnostics); it is not interpreted by this package.
//
// reporter is never nil. A backend reports the stages it can actually observe
// and stays silent about the rest.
//
// Implemented by internal/transform/transcribe/adapter/openrouter.
type Backend interface {
	Transcribe(ctx context.Context, audio io.Reader, filename string, reporter progress.Stages) (Transcript, error)
}

// ErrRefused is the provider refusing the recording or the request itself,
// a 4xx and not a fault: its words say why, so a caller may pass them on
// where it would otherwise say only that the operation failed.
var ErrRefused = errors.New("the transcription provider refused the recording")

// ErrUnavailable is a tool the backend needs to prepare the recording not
// being installed: cappy never got to ask the provider, so a caller says
// "check this host", never that the recording was refused.
var ErrUnavailable = errors.New("a tool transcription needs is not installed")

// Transcriber is transcribe's use case: hand a file's bytes to a backend.
type Transcriber struct {
	backend Backend
}

func NewTranscriber(backend Backend) *Transcriber {
	return &Transcriber{backend: backend}
}

// Transcribe runs audio through the backend and returns the result
// unrendered. It does not write anything to disk or pick a rendering — those
// are the caller's concern, same division of labor as intake's Capturer
// leaving storage strategy to its caller. See RenderPlain for the
// human-readable rendering, and RenderNote for it as a typed note.
// reporter may be nil, in which case updates are discarded.
func (t *Transcriber) Transcribe(ctx context.Context, audio io.Reader, filename string, reporter progress.Stages) (Transcript, error) {
	if reporter == nil {
		reporter = progress.Nop{}
	}

	// The bytes are hashed as the backend reads them, and whatever it left is
	// read here, so Audio is the whole file's hash and never a prefix's.
	hasher := contenthash.NewHasher()
	tee := io.TeeReader(audio, hasher)
	transcript, err := t.backend.Transcribe(ctx, tee, filename, reporter)
	if err != nil {
		return Transcript{}, fmt.Errorf("transcribe: %s: %w", filename, err)
	}
	if _, err := io.Copy(io.Discard, tee); err != nil {
		return Transcript{}, fmt.Errorf("transcribe: hash %s: %w", filename, err)
	}
	transcript.Audio = hasher.Sum()
	return transcript, nil
}

// RenderPlain renders a Transcript as the words alone: one "Speaker: text"
// line per utterance, or the undiarized text where a backend produced no
// utterances. No timestamps, no frontmatter, no markup.
//
// It is here rather than at the caller that wanted it — a
// chat surface, which has nowhere to put a file and no vault to write into —
// because how a transcription reads is this capability's own decision, and a
// second renderer written at a binding is how two surfaces come to disagree
// about what cappy heard.
func RenderPlain(t Transcript) string {
	if len(t.Utterances) == 0 {
		return t.Text
	}
	var b strings.Builder
	for i, u := range t.Utterances {
		if i > 0 {
			b.WriteString("\n\n")
		}
		_, _ = fmt.Fprintf(&b, "%s: %s", u.Speaker, u.Text)
	}
	return b.String()
}

// RenderNote is RenderPlain's words as a typed transcript note, through
// internal/publish: inferred, as a speech model's reading of the audio is, by
// the backend's model from the audio's hash, and naming as its converter what
// transcoded the audio, where something did. It names no resource: the API's
// caller uploaded bytes, not a path the worker can vouch for.
func RenderNote(t Transcript) string {
	var inputs []string
	if t.Audio != "" {
		inputs = []string{t.Audio}
	}
	return publish.Render(publish.Note{
		Type:       publish.TypeTranscript,
		Body:       RenderPlain(t),
		Provenance: provenance.Block{Claim: provenance.Inferred, Model: t.Model, Inputs: inputs, Converter: t.Transcoded}.Stamped(),
	})
}
