package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
)

func TestTranscriptTurnsReadsEachFormatByItsContent(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"webvtt": {"WEBVTT\n\n00:00:01.000 --> 00:00:02.000\n<v Ana>Hello.</v>\n\n00:00:02.000 --> 00:00:03.000\n<v Ben>Hi.</v>\n", "[{Ana Hello.} {Ben Hi.}]"},
		"jsonl": {`{"id":"u1","type":"utterance","who":["Ana"],"startMs":0,"endMs":1500,"resp":"assemblyai:universal-3-pro","source":"call.m4a","text":"Hello."}` + "\n" +
			`{"id":"u2","type":"utterance","who":["Ben"],"startMs":1500,"endMs":3000,"resp":"assemblyai:universal-3-pro","source":"call.m4a","text":"Hi."}` + "\n", "[{Ana Hello.} {Ben Hi.}]"},
		"plaintext":        {"Ana: Hello.\nBen: Hi.\n", "[{Ana Hello.} {Ben Hi.}]"},
		"note":             {"---\ntitle: Sync\n---\n# Sync\n\n## Summary\nPilot agreed.\n\n**Ana** · 00:00:01–00:00:02\nHello.\n\n**Ben** · 00:00:02–00:00:03\nHi.\n", "[{Ana Hello.} {Ben Hi.}]"},
		"email label":      {"# Sync\n\n## Summary\nPilot agreed.\n\n**ana@example.org** · 00:00:01–00:00:02\nHello.\n\n**Ben** · 00:00:02–00:00:03\nHi.\n", "[{ana@example.org Hello.} {Ben Hi.}]"},
		"summary as label": {"# Sync\n\n## Summary\nNext step: send the deck.\n\n**Ana** · 00:00:01–00:00:02\nHello.\n", "[{Ana Hello.}]"},
		"sections":         {"## Summary\n**Decision:** ship it.\n\n# Transcript\n\nAna: Hello.\nBen: Hi.\n", "[{Ana Hello.} {Ben Hi.}]"},
	} {
		t.Run(name, func(t *testing.T) {
			turns, err := transcriptTurns(tc.text)
			if err != nil {
				t.Fatalf("transcriptTurns() error = %v", err)
			}
			if got := fmt.Sprint(turns); got != tc.want {
				t.Errorf("turns = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestTranscriptTurnsRefusesATranscriptWithNoWords(t *testing.T) {
	if _, err := transcriptTurns("WEBVTT\n"); err == nil {
		t.Fatal("transcriptTurns() error = nil, want a refusal")
	}
}

func TestDialogueSaysTheSpeechModelsRefusalInItsWords(t *testing.T) {
	dataRoot(t, "")
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "test-key")
	withDecider(t, &fixedDecider{choice: "UNSURE", confidence: 1})
	withFakeSynthesizer(t, fakeSynthesizer{err: fmt.Errorf("openrouter: %w: blocked through content moderation", speakapp.ErrRejected)})

	_, err := (apiWorker{}).Dialogue(context.Background(), "", "Ana: Hello.\n")
	if !errors.Is(err, surfaceapi.ErrRefused) || !strings.Contains(err.Error(), "content moderation") {
		t.Fatalf("Dialogue() error = %v, want a refusal in the provider's words", err)
	}
}

// The API answers speech as MP3, a third of its WAV, since a meeting's WAV
// is some 170 MB an hour to carry and keep.
func TestDialogueAnswersMP3(t *testing.T) {
	dataRoot(t, "")
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "test-key")
	withDecider(t, &fixedDecider{choice: "UNSURE", confidence: 1})
	withFakeSynthesizer(t, fakeSynthesizer{pcm: make([]byte, 48000)})

	audio, err := (apiWorker{}).Dialogue(context.Background(), "", "Ana: Hello.\n")
	if err != nil {
		t.Fatalf("Dialogue() error = %v", err)
	}
	if audio.Format != "mp3" || len(audio.Bytes) < 2 || audio.Bytes[0] != 0xFF {
		t.Errorf("Dialogue() = %d bytes of %q, want MP3", len(audio.Bytes), audio.Format)
	}
}

type recordingCloner struct{ refs *[]string }

func (c recordingCloner) Clone(_ context.Context, _ string, reference []byte) ([]byte, error) {
	*c.refs = append(*c.refs, string(reference))
	return make([]byte, 480), nil
}

// A speaker in the library is cloned from their reference; anybody else's
// register is asked once and kept in the data store.
func TestDialogueClonesALibrarySpeakerAndKeepsTheRestsRegister(t *testing.T) {
	root := dataRoot(t, "")
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "test-key")
	for name, body := range map[string]string{
		"speakers/index.json":         `{"speakers":[{"speaker":"Hugo Stone","slug":"hugo-stone"},{"speaker":"Nobody Uploaded","slug":"nobody"}]}`,
		"speakers/hugo-stone/ref.wav": "hugo's voice",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var refs []string
	original := newCloner
	newCloner = func(string) speakapp.Cloner { return recordingCloner{&refs} }
	t.Cleanup(func() { newCloner = original })
	decider := &fixedDecider{choice: "FEMALE", confidence: 0.9}
	withDecider(t, decider)
	withFakeSynthesizer(t, fakeSynthesizer{pcm: make([]byte, 480)})

	if _, err := (apiWorker{}).Dialogue(context.Background(), "", "Hugo St: Hello.\nAna: Hi.\n"); err != nil {
		t.Fatalf("Dialogue() error = %v", err)
	}
	if fmt.Sprint(refs) != "[hugo's voice]" {
		t.Errorf("cloned with %v, want Hugo's reference", refs)
	}
	if decider.saw != "Ana" {
		t.Errorf("the register was asked about %q, want Ana alone", decider.saw)
	}
	cached, err := os.ReadFile(filepath.Join(root, "speakers", "registers.json"))
	if err != nil || string(cached) != `{"ana":"female"}` {
		t.Errorf("registers.json = %s, %v; want Ana's register kept", cached, err)
	}

	decider.saw = ""
	if _, err := (apiWorker{}).Dialogue(context.Background(), "", "Ana: Again.\n"); err != nil {
		t.Fatalf("Dialogue() error = %v", err)
	}
	if decider.saw != "" {
		t.Errorf("the register was asked about %q again, want the kept one used", decider.saw)
	}
}

// Speak, Explain and Dialogue answer through spokenAudio: a WAV as MP3, any
// other format and any error as they came.
func TestSpokenAudioAnswersMP3ForWAVAndPassesTheRestThrough(t *testing.T) {
	wav, err := speakapp.NewSpeaker(fakeSynthesizer{pcm: make([]byte, 48000)}).Speak(context.Background(), "Hello.")
	if err != nil {
		t.Fatalf("Speak() error = %v", err)
	}
	audio, err := spokenAudio(wav, "speak.wav", nil)
	if err != nil || audio.Format != "mp3" || len(audio.Bytes) < 2 || audio.Bytes[0] != 0xFF {
		t.Errorf("spokenAudio(wav) = %d bytes of %q, %v; want MP3", len(audio.Bytes), audio.Format, err)
	}

	audio, err = spokenAudio([]byte("ogg"), "voice.ogg", nil)
	if err != nil || audio.Format != "ogg" || string(audio.Bytes) != "ogg" {
		t.Errorf("spokenAudio(ogg) = %q of %q, %v; want it unchanged", audio.Bytes, audio.Format, err)
	}

	refused := fmt.Errorf("%w: blocked", surfaceapi.ErrRefused)
	audio, err = spokenAudio([]byte("not a wav"), "speak.wav", refused)
	if !errors.Is(err, refused) || audio.Format != "wav" || string(audio.Bytes) != "not a wav" {
		t.Errorf("spokenAudio(err) = %q of %q, %v; want both unchanged", audio.Bytes, audio.Format, err)
	}
}

// A transcript's front matter may pin speakers to voices; the block is never
// spoken.
func TestPinnedVoicesReadsTheFrontMatter(t *testing.T) {
	text := "---\ntype: transcript\nvoices:\n  A: bf322df2096a46f18c579d0baa36f41d\n  B: 9a9cf47702da476aa4629e2506d4a857\nmarioClaim: inferred\n---\n\nA: Hello.\nB: Hi.\n"
	if got, want := fmt.Sprint(pinnedVoices(text)), "map[A:bf322df2096a46f18c579d0baa36f41d B:9a9cf47702da476aa4629e2506d4a857]"; got != want {
		t.Errorf("pinnedVoices() = %s, want %s", got, want)
	}
	if turns, err := transcriptTurns(text); err != nil || fmt.Sprint(turns) != "[{A Hello.} {B Hi.}]" {
		t.Errorf("transcriptTurns() = %v, %v, want the two lines alone", turns, err)
	}
	if got := pinnedVoices("A: Hello.\n"); len(got) != 0 {
		t.Errorf("pinnedVoices() without front matter = %v, want none", got)
	}
}
