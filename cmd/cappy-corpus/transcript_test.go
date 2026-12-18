package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/transcriptline"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

const (
	testPairKey    = "19:meeting_abc@thread.v2"
	testTranscript = `{"id":"u1","type":"utterance","who":["Mara"],"startMs":0,"endMs":1500,"resp":"assemblyai:universal-3-pro","source":"call.m4a","text":"we start"}
{"id":"u2","type":"utterance","who":["cappy-worker"],"startMs":1500,"endMs":3000,"resp":"assemblyai:universal-3-pro","source":"call.m4a","text":"agreed"}
`
)

// seedRecording puts one recording in custody, carrying the pairKey and the
// date a Teams sweep would have recorded. It is the meeting a filed transcript
// is addressed to.
func seedRecording(t *testing.T, root string) {
	t.Helper()

	store := artifactstore.New(localfs.New(root), nil)
	_, err := store.Put(context.Background(), artifactstore.Request{
		IntakeID:     "01999999-0000-7000-8000-00000000000a",
		RunID:        "01999999-0000-7000-8000-00000000000b",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindTeams, Locator: "artifact-recording-1"},
		ArtifactKind: "recording",
		MediaType:    "video/mp4",
		CapturedAt:   time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC),
		Association: intakedomain.Association{
			PairKey:             testPairKey,
			OccurredAt:          time.Date(2026, 9, 20, 8, 0, 0, 0, time.UTC),
			OccurredAtSource:    intakedomain.DateSourceProvided,
			OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
			Title:               "Soil intelligence weekly",
		},
		Body: bytes.NewReader([]byte("recording bytes")),
	})
	if err != nil {
		t.Fatalf("seed recording: %v", err)
	}
}

// readDocuments is every stored meeting document, concatenated: the words
// themselves live in the document and not in the index row projected from it.
func readDocuments(t *testing.T, root string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(root, "meetings", "store", "*"))
	if err != nil {
		t.Fatalf("glob documents: %v", err)
	}
	var all strings.Builder
	for _, match := range matches {
		data, err := os.ReadFile(match)
		if err != nil {
			t.Fatalf("read %s: %v", match, err)
		}
		all.Write(data)
	}
	return all.String()
}

func writeTranscript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "call.m4a.transcript.jsonl")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path
}

// A plain-text transcript already in custody is assembled when an override
// links it to a recording: the link reads it back rather than refusing it as
// WebVTT it never was.
func TestExecute_Override_ALinkAssemblesAPlainTextTranscript(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	recording := seedDatedRecording(t, root, "19:first-01", "first recording")
	words := "okay so this is the walk through the greenhouse\nthe controls are on the right\n"
	held, err := artifactstore.New(localfs.New(root), nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     "01999999-0000-7000-8000-00000000000c",
		RunID:        "01999999-0000-7000-8000-00000000000b",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: "Recorder/greenhouse.txt"},
		ArtifactKind: "transcript",
		MediaType:    "text/plain",
		CapturedAt:   time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC),
		Association: intakedomain.Association{
			PairKey:             "recorder-greenhouse",
			OccurredAt:          time.Date(2026, 9, 20, 8, 0, 0, 0, time.UTC),
			OccurredAtSource:    intakedomain.DateSourceProvided,
			OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
		},
		Body: strings.NewReader(words),
	})
	if err != nil {
		t.Fatalf("seed transcript: %v", err)
	}

	code, _, stderr := runOverride(t, "corpus", "override", "link",
		"--anchor", recording, "--anchor", held.Intake.Artifact.ContentHash, "--reason", "the phone recorded the same walk")
	if code != exitOK {
		t.Fatalf("override link = %d, want %d; stderr = %s", code, exitOK, stderr)
	}
	if document := readDocuments(t, root); !strings.Contains(document, "the controls are on the right") {
		t.Errorf("document = %s, want the plain-text words in the linked meeting", document)
	}
}

// The generated transcript-line type is read here, by meeting intake, and by
// cappy-worker's speak_dialogue; these pin it against its fixtures.

// TestTranscriptLine_UnmarshalRejectsMissingRequiredField proves the schema's required
// list is enforced at unmarshal time, not just documented — a line missing
// "who" must fail before a reader sees it.
func TestTranscriptLine_UnmarshalRejectsMissingRequiredField(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "transcribe", "invalid-missing-who.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	var line transcriptline.TranscriptLine
	if err := json.Unmarshal(data, &line); err == nil {
		t.Fatal("Unmarshal() error = nil, want error for a line missing required \"who\"")
	}
}

// TestTranscriptLine_UnmarshalAllFieldsFixture covers D-19: every fixture until now exercised
// the same minimal line, so a schema field the generator silently dropped would
// have looked exactly like a passing test suite. This one populates every
// optional property the schema declares.
func TestTranscriptLine_UnmarshalAllFieldsFixture(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "transcribe", "line-all-fields.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	var line transcriptline.TranscriptLine
	if err := json.Unmarshal(data, &line); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	for _, tt := range []struct {
		field string
		got   any
		want  any
	}{
		{"Id", line.Id, "u1"},
		{"Type", line.Type, "utterance"},
		{"StartMs", line.StartMs, 1000},
		{"EndMs", line.EndMs, 3400},
		{"Resp", line.Resp, "assemblyai:universal-3-pro"},
		{"Source", line.Source, "./meeting.wav"},
		{"Text", line.Text, "did everyone get the agenda?"},
	} {
		if tt.got != tt.want {
			t.Errorf("%s = %v, want %v", tt.field, tt.got, tt.want)
		}
	}

	// The optional fields are the point of this fixture: they are the ones no
	// other test would notice going missing.
	if line.Subtype == nil || *line.Subtype != "question" {
		t.Errorf("Subtype = %v, want %q", line.Subtype, "question")
	}
	if line.DurationMs == nil || *line.DurationMs != 2400 {
		t.Errorf("DurationMs = %v, want 2400", line.DurationMs)
	}
	if line.Lang == nil || *line.Lang != "en-GB" {
		t.Errorf("Lang = %v, want %q", line.Lang, "en-GB")
	}
	if line.Cert == nil || *line.Cert != 0.87 {
		t.Errorf("Cert = %v, want 0.87", line.Cert)
	}
	if len(line.Who) != 2 || line.Who[0] != "A" || line.Who[1] != "B" {
		t.Errorf("Who = %v, want [A B]", line.Who)
	}
	if len(line.ToWhom) != 1 || line.ToWhom[0] != "C" {
		t.Errorf("ToWhom = %v, want [C]", line.ToWhom)
	}
}
