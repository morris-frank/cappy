package openrouter_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/transform/transcribe/adapter/openrouter"
	"github.com/morris-frank/cappy/internal/transform/transcribe/app"
)

// fakeMP3 is what the fake transcoder writes: an ID3 tag, as ffmpeg's begins.
const fakeMP3 = "ID3 transcoded"

// transcodedFrom is a transcoder recording what it was handed.
func transcodedFrom(t *testing.T, got *[]byte) openrouter.Option {
	t.Helper()
	return openrouter.WithTranscoder(func(_ context.Context, src, dst string) error {
		in, err := os.ReadFile(src) //nolint:gosec // the adapter's own temporary file
		if err != nil {
			return err
		}
		*got = in
		return os.WriteFile(dst, []byte(fakeMP3), 0o600)
	})
}

// neverTranscoded fails the test where anything is transcoded.
func neverTranscoded(t *testing.T) openrouter.Option {
	t.Helper()
	return openrouter.WithTranscoder(func(context.Context, string, string) error {
		t.Error("transcoded a recording the endpoint takes as it is")
		return errors.New("transcoded")
	})
}

// An AAC m4a, which the endpoint answers only "Provider returned 400", is
// transcoded before it is sent, the transcript says so, and its audio hash is
// still the m4a's.
func TestAnM4AIsTranscodedBeforeItIsSent(t *testing.T) {
	m4a, err := os.ReadFile("testdata/tone.m4a")
	if err != nil {
		t.Fatal(err)
	}
	var handed []byte
	backend, got, _ := serve(t, http.StatusOK, map[string]any{"text": "a tone"}, transcodedFrom(t, &handed))

	transcript, err := app.NewTranscriber(backend).Transcribe(context.Background(), strings.NewReader(string(m4a)), "voice.m4a", progress.Nop{})
	if err != nil {
		t.Fatalf("Transcribe() error = %v, want nil", err)
	}
	if string(handed) != string(m4a) {
		t.Errorf("the transcoder was handed %d bytes, want the m4a's %d", len(handed), len(m4a))
	}
	if sent, _ := base64.StdEncoding.DecodeString(got.InputAudio.Data); string(sent) != fakeMP3 || got.InputAudio.Format != "mp3" {
		t.Errorf("sent %q as %q, want the transcoded MP3 as mp3", sent, got.InputAudio.Format)
	}
	if transcript.Transcoded != openrouter.Transcoding {
		t.Errorf("Transcoded = %q, want %q", transcript.Transcoded, openrouter.Transcoding)
	}
	if transcript.Audio != contenthash.String(string(m4a)) {
		t.Errorf("Audio = %q, want the original m4a's hash %q", transcript.Audio, contenthash.String(string(m4a)))
	}
}

func TestAnMP3OrAWAVIsSentAsRead(t *testing.T) {
	for name, audio := range map[string]string{
		"wav":              wav("pcm"),
		"mp3 with ID3":     "ID3\x04\x00 frames",
		"mp3 frame sync":   "\xff\xfb\x90\x00 frame",
		"mpeg-2 mp3 frame": "\xff\xf3\x48\x00 frame",
	} {
		t.Run(name, func(t *testing.T) {
			backend, got, _ := serve(t, http.StatusOK, map[string]any{"text": "x"}, neverTranscoded(t))
			transcript, err := backend.Transcribe(context.Background(), strings.NewReader(audio), "recording.m4a", progress.Nop{})
			if err != nil {
				t.Fatal(err)
			}
			if sent, _ := base64.StdEncoding.DecodeString(got.InputAudio.Data); string(sent) != audio {
				t.Errorf("sent %q, want the bytes as read", sent)
			}
			if transcript.Transcoded != "" {
				t.Errorf("Transcoded = %q, want none", transcript.Transcoded)
			}
		})
	}
}

// ADTS AAC shares MPEG audio's frame sync, and is still not an MP3; an MP3 or
// WAV over the size bound is transcoded as well.
func TestWhatIsTranscodedBesideAContainer(t *testing.T) {
	for name, tc := range map[string]struct {
		audio string
		opts  []openrouter.Option
	}{
		"adts aac":           {audio: "\xff\xf1\x50\x80 aac"},
		"a wav over the cap": {audio: wav("a long recording"), opts: []openrouter.Option{openrouter.WithTranscodeAbove(16)}},
	} {
		t.Run(name, func(t *testing.T) {
			var handed []byte
			backend, got, _ := serve(t, http.StatusOK, map[string]any{"text": "x"}, append(tc.opts, transcodedFrom(t, &handed))...)
			if _, err := backend.Transcribe(context.Background(), strings.NewReader(tc.audio), "recording.wav", progress.Nop{}); err != nil {
				t.Fatal(err)
			}
			if string(handed) != tc.audio || got.InputAudio.Format != "mp3" {
				t.Errorf("handed %q, sent as %q; want it transcoded to mp3", handed, got.InputAudio.Format)
			}
		})
	}
}

// No ffmpeg is a dependency unavailable, exit 4 naming it, and nothing is
// sent: never a refusal of the recording.
func TestNoFFmpegIsUnavailable(t *testing.T) {
	backend, _, calls := serve(t, http.StatusOK, map[string]any{"text": "x"}, openrouter.WithFFmpeg("mario-test-no-such-ffmpeg"))

	_, err := backend.Transcribe(context.Background(), strings.NewReader("\x00\x00\x00\x1cftypM4A "), "voice.m4a", progress.Nop{})
	if !errors.Is(err, app.ErrUnavailable) || !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("Transcribe() error = %v, want app.ErrUnavailable wrapping exec.ErrNotFound", err)
	}
	if errors.Is(err, app.ErrRefused) {
		t.Errorf("error = %v, want no refusal: nobody refused the recording", err)
	}
	if !strings.Contains(err.Error(), "mario-test-no-such-ffmpeg") {
		t.Errorf("error = %v, want it to name the missing ffmpeg", err)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("requests = %d, want none", n)
	}
}

// The real ffmpeg turns the fixture into an MP3, where a host has one.
func TestFFmpegTranscodesTheFixture(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg on PATH")
	}
	m4a, err := os.Open("testdata/tone.m4a")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m4a.Close() }()
	backend, got, _ := serve(t, http.StatusOK, map[string]any{"text": "a tone"}, openrouter.WithFFmpeg("ffmpeg"))

	if _, err := backend.Transcribe(context.Background(), m4a, "tone.m4a", progress.Nop{}); err != nil {
		t.Fatalf("Transcribe() error = %v, want nil", err)
	}
	sent, _ := base64.StdEncoding.DecodeString(got.InputAudio.Data)
	if got.InputAudio.Format != "mp3" || (!strings.HasPrefix(string(sent), "ID3") && (len(sent) <= 1 || sent[0] != 0xFF)) {
		t.Errorf("sent %d bytes as %q beginning %q, want an MP3", len(sent), got.InputAudio.Format, sent[:min(len(sent), 4)])
	}
}
