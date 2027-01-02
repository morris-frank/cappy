package app_test

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/transform/transcribe/app"
)

type fakeBackend struct {
	transcript app.Transcript
	err        error

	gotFilename string
	gotAudio    string
	gotProgress progress.Stages
}

func (f *fakeBackend) Transcribe(_ context.Context, audio io.Reader, filename string, reporter progress.Stages) (app.Transcript, error) {
	f.gotProgress = reporter
	f.gotFilename = filename
	if data, err := io.ReadAll(audio); err == nil {
		f.gotAudio = string(data)
	}
	if f.err != nil {
		return app.Transcript{}, f.err
	}
	return f.transcript, nil
}

func TestTranscriber_Transcribe_Diarized(t *testing.T) {
	want := app.Transcript{
		Utterances: []app.Utterance{
			{Speaker: "A", Text: "hello there", Start: 0, End: 1000},
			{Speaker: "B", Text: "hi", Start: 1000, End: 1500},
		},
	}
	backend := &fakeBackend{transcript: want}
	transcriber := app.NewTranscriber(backend)

	got, err := transcriber.Transcribe(context.Background(), strings.NewReader("raw bytes"), "meeting.mp4", nil)
	if err != nil {
		t.Fatalf("Transcribe() error = %v, want nil", err)
	}
	if len(got.Utterances) != len(want.Utterances) {
		t.Fatalf("Transcribe() = %+v, want %+v", got, want)
	}
	for i := range want.Utterances {
		if !reflect.DeepEqual(got.Utterances[i], want.Utterances[i]) {
			t.Errorf("Utterances[%d] = %+v, want %+v", i, got.Utterances[i], want.Utterances[i])
		}
	}
	if backend.gotFilename != "meeting.mp4" {
		t.Errorf("backend saw filename %q, want %q", backend.gotFilename, "meeting.mp4")
	}
	if backend.gotAudio != "raw bytes" {
		t.Errorf("backend saw audio %q, want %q", backend.gotAudio, "raw bytes")
	}
}

func TestTranscriber_Transcribe_FallsBackToFullText(t *testing.T) {
	backend := &fakeBackend{transcript: app.Transcript{Text: "just the words, no speakers"}}
	transcriber := app.NewTranscriber(backend)

	got, err := transcriber.Transcribe(context.Background(), strings.NewReader("bytes"), "call.wav", nil)
	if err != nil {
		t.Fatalf("Transcribe() error = %v, want nil", err)
	}
	if len(got.Utterances) != 0 || got.Text != "just the words, no speakers" {
		t.Errorf("Transcribe() = %+v, want the full-text fallback", got)
	}
}

func TestTranscriber_Transcribe_BackendError(t *testing.T) {
	wantErr := errors.New("openrouter: 400 Bad Request: bad audio")
	backend := &fakeBackend{err: wantErr}
	transcriber := app.NewTranscriber(backend)

	_, err := transcriber.Transcribe(context.Background(), strings.NewReader("bytes"), "call.wav", nil)
	if !errors.Is(err, wantErr) {
		t.Errorf("Transcribe() error = %v, want it to wrap %v", err, wantErr)
	}
}

func TestTranscriber_SubstitutesANoOpProgress(t *testing.T) {
	// Backends are promised a non-nil Progress so no backend has to nil-check
	// on a path that already has enough going on.
	backend := &fakeBackend{transcript: app.Transcript{Text: "words"}}
	transcriber := app.NewTranscriber(backend)

	if _, err := transcriber.Transcribe(t.Context(), strings.NewReader("bytes"), "call.wav", nil); err != nil {
		t.Fatalf("Transcribe() error = %v, want nil", err)
	}
	if backend.gotProgress == nil {
		t.Fatal("backend received a nil Progress")
	}
	backend.gotProgress.Stage(progress.StageUploading) // must not panic
}

func TestTranscriber_PassesTheCallersProgressThrough(t *testing.T) {
	backend := &fakeBackend{transcript: app.Transcript{Text: "words"}}
	transcriber := app.NewTranscriber(backend)
	want := &recordingProgress{}

	if _, err := transcriber.Transcribe(t.Context(), strings.NewReader("bytes"), "call.wav", want); err != nil {
		t.Fatalf("Transcribe() error = %v, want nil", err)
	}
	if backend.gotProgress != want {
		t.Errorf("backend received %v, want the caller's own Progress", backend.gotProgress)
	}
}

type recordingProgress struct{ stages []progress.Stage }

func (p *recordingProgress) Stage(s progress.Stage) { p.stages = append(p.stages, s) }

// RenderPlain is the rendering a surface with nowhere to write a file asks
// for: the words, attributed, and nothing else.
func TestRenderPlainIsTheWordsAndTheSpeakers(t *testing.T) {
	got := app.RenderPlain(app.Transcript{Utterances: []app.Utterance{
		{Speaker: "A", Text: "the soil is warming", Start: 0, End: 1500},
		{Speaker: "B", Text: "since when", Start: 1600, End: 2400},
	}})

	want := "A: the soil is warming\n\nB: since when"
	if got != want {
		t.Errorf("RenderPlain() = %q, want %q", got, want)
	}
	if strings.Contains(got, "[00:00]") || strings.Contains(got, "---") {
		t.Error("RenderPlain() carried the note's timestamps or frontmatter")
	}
}

// A backend that did not diarize still said something, and the plain rendering
// is the one place that fact cannot be dropped: there is no speaker to name.
func TestRenderPlainFallsBackToTheUndiarizedText(t *testing.T) {
	if got := app.RenderPlain(app.Transcript{Text: "one two three"}); got != "one two three" {
		t.Errorf("RenderPlain() = %q, want the transcript's own text", got)
	}
}

// The note names the bytes it was transcribed from, whether or not the backend
// read every one of them: what is left is read too, so the hash is the file's.
func TestTranscriber_Transcribe_HashesTheAudio(t *testing.T) {
	for _, backend := range []app.Backend{&fakeBackend{}, partialBackend{}} {
		got, err := app.NewTranscriber(backend).Transcribe(context.Background(), strings.NewReader("raw bytes"), "call.wav", nil)
		if err != nil {
			t.Fatal(err)
		}
		if want := contenthash.String("raw bytes"); got.Audio != want {
			t.Errorf("%T: Audio = %q, want the whole file's hash %q", backend, got.Audio, want)
		}
	}
}

type partialBackend struct{}

func (partialBackend) Transcribe(_ context.Context, audio io.Reader, _ string, _ progress.Stages) (app.Transcript, error) {
	_, _ = audio.Read(make([]byte, 3))
	return app.Transcript{Text: "words"}, nil
}

// The note is the plain rendering typed as a transcript, and says it is a
// speech model's reading of the audio: inferred, by which model, from which
// bytes. With no audio hash it cites no input rather than an empty one.
func TestRenderNoteIsTheWordsTypedAndInferredFromTheAudio(t *testing.T) {
	transcript := app.Transcript{
		Utterances: []app.Utterance{{Speaker: "A", Text: "the soil is warming"}},
		Model:      "microsoft/mai-transcribe-2.5",
		Audio:      contenthash.String("raw bytes"),
	}
	note := app.RenderNote(transcript)

	for key, want := range map[string]string{
		"type":       "transcript",
		"marioClaim": "inferred",
		"marioModel": transcript.Model,
	} {
		if got := okf.Value(note, key); got != want {
			t.Errorf("%s = %q, want %q:\n%s", key, got, want, note)
		}
	}
	if !strings.Contains(note, transcript.Audio) {
		t.Errorf("note does not cite the audio's hash %q:\n%s", transcript.Audio, note)
	}
	if !strings.Contains(note, "\n"+app.RenderPlain(transcript)+"\n") {
		t.Errorf("note's body is not RenderPlain's words:\n%s", note)
	}

	if strings.Contains(note, "marioConverter") {
		t.Errorf("note heard as read names a converter:\n%s", note)
	}

	transcript.Audio = ""
	if note := app.RenderNote(transcript); strings.Contains(note, "marioInputs") {
		t.Errorf("note with no audio hash cites an input:\n%s", note)
	}
}

// A transcript of re-encoded audio says so, and still cites the bytes it was
// handed: the original recording is what a reader can find again.
func TestRenderNoteNamesWhatTranscodedTheAudio(t *testing.T) {
	transcript := app.Transcript{
		Text: "words", Model: "microsoft/mai-transcribe-2.5",
		Audio: contenthash.String("m4a bytes"), Transcoded: "ffmpeg: mp3, mono, 16 kHz, 48 kbps",
	}
	note := app.RenderNote(transcript)
	if got := okf.Value(note, "marioConverter"); got != transcript.Transcoded {
		t.Errorf("marioConverter = %q, want %q:\n%s", got, transcript.Transcoded, note)
	}
	if !strings.Contains(note, transcript.Audio) {
		t.Errorf("note does not cite the original audio's hash %q:\n%s", transcript.Audio, note)
	}
}
