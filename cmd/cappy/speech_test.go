package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// `recording transcribe` prints the worker's note as it came, and keeps none.
func TestCappyTranscribePrintsTheWorkersNoteAndWritesNoFile(t *testing.T) {
	clitest.IsolatedStore(t)
	f := newFakeWorker(t)
	note := "---\ntype: transcript\n---\nA: hello\n"
	f.dictates("recording-transcribe", "transcript", false, note)
	dir := t.TempDir()
	recording := filepath.Join(dir, "note.m4a")
	if err := os.WriteFile(recording, []byte("audio bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := runCappy(t, f, "recording", "transcribe", recording)
	if code != cli.ExitOK {
		t.Fatalf("code = %d; stderr = %s", code, stderr)
	}
	if stdout != note {
		t.Errorf("stdout = %q, want the note %q", stdout, note)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("cappy wrote beside the recording: %v", entries)
	}
}

// `recording clean` prints the cleaned words on stdout, once ended by a
// newline, and the worker's note on stderr, never among the words.
func TestCappyCleanPrintsTheWordsAndPutsTheNoteOnStderr(t *testing.T) {
	clitest.IsolatedStore(t)
	f := newFakeWorker(t)
	f.answer("recording-clean", dictated{Text: "Ship it on Friday.\n", Note: "the correction pass declined"})
	recording := filepath.Join(t.TempDir(), "note.m4a")
	if err := os.WriteFile(recording, []byte("audio bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := runCappy(t, f, "recording", "clean", recording)
	if code != cli.ExitOK {
		t.Fatalf("code = %d; stderr = %s", code, stderr)
	}
	if stdout != "Ship it on Friday.\n" {
		t.Errorf("stdout = %q, want the words alone", stdout)
	}
	if !strings.Contains(stderr, "the correction pass declined") {
		t.Errorf("stderr = %q, want the worker's note", stderr)
	}
}

// A transcript named by path is spoken into a file beside it, named for it,
// and played by nobody: a meeting is listened to later, not now.
func TestCappyDialogueWritesTheAudioBesideTheTranscript(t *testing.T) {
	clitest.IsolatedStore(t)
	f := newFakeWorker(t)
	f.answer("speech-dialogue", map[string]any{"audio": []byte("RIFF audio"), "format": "wav"})
	opened := withPlayer(t)
	transcript := filepath.Join(t.TempDir(), "standup.vtt")
	if err := os.WriteFile(transcript, []byte("WEBVTT\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := runCappy(t, f, "speech", "dialogue", transcript)
	if code != cli.ExitOK {
		t.Fatalf("code = %d; stderr = %s", code, stderr)
	}
	audio := strings.TrimSuffix(transcript, ".vtt") + ".wav"
	if got, err := os.ReadFile(audio); err != nil || string(got) != "RIFF audio" {
		t.Fatalf("beside the transcript: %q, %v", got, err)
	}
	if stdout != audio+"\n" || len(*opened) != 0 {
		t.Errorf("stdout = %q, played %v; want the file's path and nothing played", stdout, *opened)
	}
}

// Stdin's audio is a file too, never played: a skill that pipes text in finds
// the file at the path printed last, named for the time and the first words.
func TestCappySayFromStdinWritesANamedFileAndPlaysNothing(t *testing.T) {
	clitest.IsolatedStore(t)
	f := newFakeWorker(t)
	f.speaks("speech-say", "")
	opened := withPlayer(t)
	dir := t.TempDir()
	t.Chdir(dir)
	withStdin(t, "Plots were sampled, twice!\n")

	stdout, stderr, code := runCappy(t, f, "speech", "say")
	if code != cli.ExitOK {
		t.Fatalf("code = %d; stderr = %s", code, stderr)
	}
	path := strings.TrimSuffix(stdout, "\n")
	if !regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-\d{4}-plots-were-sampled-twice-cappy-[0-9a-f]{4}\.mp3$`).MatchString(path) {
		t.Errorf("path = %q, want date, time, first words and a cappy tail", path)
	}
	if got, err := os.ReadFile(filepath.Join(dir, path)); err != nil || string(got) != "mp3 bytes" {
		t.Errorf("the file: %q, %v", got, err)
	}
	if len(*opened) != 0 {
		t.Errorf("played %v; want nothing played", *opened)
	}
}

// --out names the file, over the name beside the input.
func TestCappyNarrateWritesWhereOutSays(t *testing.T) {
	clitest.IsolatedStore(t)
	f := newFakeWorker(t)
	f.speaks("speech-narrate", "The plots were sampled twice.")
	dir := t.TempDir()
	input := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(input, []byte("Plots were sampled twice.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "brief.mp3")

	stdout, stderr, code := runCappy(t, f, "speech", "narrate", "--out", out, input)
	if code != cli.ExitOK {
		t.Fatalf("code = %d; stderr = %s", code, stderr)
	}
	if stdout != "The plots were sampled twice.\n"+out+"\n" {
		t.Errorf("stdout = %q, want the script then the path", stdout)
	}
	if _, err := os.Stat(out); err != nil {
		t.Error(err)
	}
}

// withStdin feeds text to os.Stdin for one test.
func withStdin(t *testing.T, text string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdin
	os.Stdin = in
	t.Cleanup(func() { os.Stdin = original; _ = in.Close() })
}
