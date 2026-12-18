package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

// seededRecordingID is the intake id seedRecording files under.
const seededRecordingID = "01999999-0000-7000-8000-00000000000a"

type proposingCompleter struct{ answer string }

func (proposingCompleter) Model() string { return "anthropic/claude-haiku-4.5" }

func (c proposingCompleter) Complete(context.Context, string, string) (string, error) {
	return c.answer, nil
}

func proposingIntake(root, answer string) transcriptIntake {
	return transcriptIntake{
		data:     localfs.New(root),
		proposer: llmapp.NewTranscriptProposer(proposingCompleter{answer}),
	}
}

func TestTranscriptIntake_ProposesTheKeyFromCustodyAndTheRestFromTheModel(t *testing.T) {
	root := clitest.IsolatedStore(t)
	seedRecording(t, root)
	path := writeTranscript(t, testTranscript)

	got := proposingIntake(root, `{"participants":["Mara","cappy-worker"],"date":"2026-09-20","origin":"teams"}`).
		proposeFile(t, path, []string{seededRecordingID})
	if got.Refused != "" || got.Declined != "" {
		t.Fatalf("Propose() refused or declined: %+v", got)
	}
	if got.Key != testPairKey {
		t.Errorf("Key = %q, want the selected meeting's own pairKey %q", got.Key, testPairKey)
	}
	if !reflect.DeepEqual(got.Participants, []string{"Mara", "cappy-worker"}) || got.Date != "2026-09-20" || got.Origin != "teams" {
		t.Errorf("Propose() = %+v, want the model's three fields", got)
	}
	if got.Detected == "" {
		t.Error("Detected is empty, but Detect ran")
	}
}

// No model is no proposal and never a failure: the operator fills the fields.
func TestTranscriptIntake_WithNoKeyTheFieldsAreTheOperators(t *testing.T) {
	root := clitest.IsolatedStore(t)
	seedRecording(t, root)
	path := writeTranscript(t, testTranscript)

	got := transcriptIntake{data: localfs.New(root), noKey: errors.New("CAPPY_OPENROUTER_API_KEY is not set")}.
		proposeFile(t, path, []string{seededRecordingID})
	if got.Refused != "" || !strings.Contains(got.Declined, "CAPPY_OPENROUTER_API_KEY") {
		t.Fatalf("Propose() = %+v, want a decline naming the key", got)
	}
	if got.Key != testPairKey || got.Participants != nil || got.Date != "" || got.Origin != "" {
		t.Errorf("Propose() = %+v, want the key from custody and nothing inferred", got)
	}
}

// What Detect recognises as something other than a transcript is refused
// before anything is asked, and so is what attach cannot read.
func TestTranscriptIntake_RefusesWhatAttachCannotFile(t *testing.T) {
	root := clitest.IsolatedStore(t)
	dir := t.TempDir()
	for name, body := range map[string]string{
		"audio":       "RIFF\x24\x00\x00\x00WAVEfmt " + strings.Repeat("\x00", 32),
		"plain words": "we start\nagreed\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-"))
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			got := proposingIntake(root, `{"participants":["unasked"]}`).proposeFile(t, path, nil)
			if got.Refused == "" || got.Participants != nil {
				t.Errorf("Propose() = %+v, want a refusal and nothing asked", got)
			}
		})
	}
}

// Filing goes through attach's path under the confirmed key, and what was
// inferred lands beside the capture, labelled so, and never in its sidecar.
func TestTranscriptIntake_FilesUnderTheConfirmedKeyAndRecordsTheProposalBeside(t *testing.T) {
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	seedRecording(t, root)
	path := writeTranscript(t, testTranscript)

	proposed := meetingapp.TranscriptProposal{Key: testPairKey, Participants: []string{"Mara"}, Date: "2026-09-20", Origin: "teams", Detected: "unknown"}
	confirmed := meetingapp.TranscriptProposal{Key: testPairKey, Participants: []string{"Mara", "Lior"}, Date: "2026-09-20", Origin: "zoom"}
	said := proposingIntake(root, "").fileFile(t, path, proposed, confirmed)
	if !strings.HasPrefix(said, "filed ") {
		t.Fatalf("File() said %q, want it filed", said)
	}
	if rows := projectedRows(t, root); len(rows) != 1 || rows[0]["status"] != "ready" {
		t.Fatalf("index = %v, want one ready meeting", rows)
	}

	sidecars, _ := filepath.Glob(filepath.Join(root, "intake", "local-file", "*.intake.json"))
	proposals, _ := filepath.Glob(filepath.Join(root, "intake", "local-file", "*.proposal.json"))
	if len(sidecars) != 1 || len(proposals) != 1 {
		t.Fatalf("custody holds %d sidecars and %d proposals, want one of each", len(sidecars), len(proposals))
	}
	if strings.TrimSuffix(sidecars[0], ".intake.json") != strings.TrimSuffix(proposals[0], ".proposal.json") {
		t.Errorf("the proposal %s is not beside the capture %s", proposals[0], sidecars[0])
	}
	sidecar, _ := os.ReadFile(sidecars[0])
	if strings.Contains(string(sidecar), "Lior") || strings.Contains(string(sidecar), "zoom") {
		t.Errorf("the capture's own sidecar carries the proposal: %s", sidecar)
	}

	data, _ := os.ReadFile(proposals[0])
	var record transcriptProvenance
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatalf("proposal: %v", err)
	}
	if !record.Inferred || record.Proposed.Origin != "teams" || record.Confirmed.Origin != "zoom" ||
		!reflect.DeepEqual(record.Confirmed.Participants, []string{"Mara", "Lior"}) || record.MeetingKey != testPairKey {
		t.Errorf("proposal = %+v, want the model's answer and the operator's beside it", record)
	}
	if record.Model != "anthropic/claude-haiku-4.5" {
		t.Errorf("proposal model = %q, want the model that proposed", record.Model)
	}
}

func TestTranscriptIntake_AKeyNothingCarriesFilesNothing(t *testing.T) {
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	seedRecording(t, root)
	path := writeTranscript(t, testTranscript)

	said := proposingIntake(root, "").fileFile(t, path, meetingapp.TranscriptProposal{}, meetingapp.TranscriptProposal{Key: "19:nobody@thread.v2"})
	if !strings.HasPrefix(said, "could not file") {
		t.Errorf("File() said %q, want why it could not", said)
	}
	if _, err := os.Stat(filepath.Join(root, "intake", "local-file")); !os.IsNotExist(err) {
		t.Error("custody was taken for a key nothing carries")
	}
}

// transcriptFormat is one format readTranscript reads, as a file name and its
// bytes, and a word its meeting then holds.
type transcriptFormat struct {
	name, file, word string
	body             []byte
}

// transcriptFormats is every format serve's page reads.
func transcriptFormats(t *testing.T) []transcriptFormat {
	t.Helper()
	fixture := func(parts ...string) []byte {
		data, err := os.ReadFile(filepath.Join(append([]string{"..", "..", "testdata"}, parts...)...))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	return []transcriptFormat{
		{"cappy-worker's JSONL", "call.m4a.transcript.jsonl", "agreed", []byte(testTranscript)},
		{"WebVTT", "call.vtt", "Bavaria", fixture("vtt", "teams.vtt")},
		{"markdown", "call.md", "sown late", []byte("**Robin:** the plots on the north side\n\n**Sam:** were sown late\n")},
		{"plain text", "call.txt", "north field", []byte("Robin: the north field\nSam: is wet\n")},
		{"a Slack huddle", "huddle.md", "reviewer access", fixture("slack-huddle", "huddle.dm.md")},
	}
}

// The tab reads each format the CLI reads, through the CLI's own reading,
// says which it read, and files it against the selected meeting.
func TestTranscriptIntake_ReadsAndFilesEveryFormatTheCLIReads(t *testing.T) {
	for _, format := range transcriptFormats(t) {
		t.Run(format.name, func(t *testing.T) {
			root := clitest.IsolatedStore(t)
			t.Setenv(envVaultDir, t.TempDir())
			seedRecording(t, root)
			path := filepath.Join(t.TempDir(), format.file)
			if err := os.WriteFile(path, format.body, 0o644); err != nil {
				t.Fatal(err)
			}
			intake := transcriptIntake{data: localfs.New(root), noKey: errors.New("no key")}
			proposed := intake.proposeFile(t, path, []string{seededRecordingID})
			if proposed.Refused != "" || proposed.Key != testPairKey {
				t.Fatalf("Propose() = %+v, want it read under the meeting's key", proposed)
			}
			confirmed := proposed
			if said := intake.fileFile(t, path, proposed, confirmed); !strings.HasPrefix(said, "filed ") {
				t.Fatalf("File() said %q, want it filed", said)
			}
			if rows := projectedRows(t, root); len(rows) != 1 || rows[0]["status"] != "ready" {
				t.Fatalf("index = %v, want the one meeting, ready", rows)
			}
			if !strings.Contains(readDocuments(t, root), format.word) {
				t.Errorf("the meeting does not hold %q", format.word)
			}
		})
	}
}

// With no key the tab files a meeting custody does not hold yet, on the day
// the operator confirmed: the day an override
// naming the tab, never the sidecar. A huddle dates itself, and another day
// for it, or no day for anything else, files nothing.
func TestTranscriptIntake_FilesAMeetingNotHeldYetOnTheConfirmedDate(t *testing.T) {
	for _, format := range transcriptFormats(t) {
		t.Run(format.name, func(t *testing.T) {
			root := hostedRoot(t)
			t.Setenv(envVaultDir, t.TempDir())
			path := filepath.Join(t.TempDir(), format.file)
			if err := os.WriteFile(path, format.body, 0o644); err != nil {
				t.Fatal(err)
			}
			intake := transcriptIntake{data: localfs.New(root), noKey: errors.New("no key")}
			proposed := intake.proposeFile(t, path, nil)
			if proposed.Refused != "" || proposed.Key != "" {
				t.Fatalf("Propose() = %+v, want it read with no key", proposed)
			}
			huddle := format.name == "a Slack huddle"
			day := "2026-09-21"
			if huddle {
				day = proposed.Date
			}

			refused := meetingapp.TranscriptProposal{}
			if huddle {
				refused.Date = "2026-01-02"
			}
			if said := intake.fileFile(t, path, proposed, refused); !strings.HasPrefix(said, "could not file") {
				t.Errorf("File() with no key and %q said %q, want why it could not", refused.Date, said)
			}
			if _, err := os.Stat(filepath.Join(root, "meetings", "store")); !os.IsNotExist(err) {
				t.Fatal("a refused filing assembled a meeting")
			}

			if said := intake.fileFile(t, path, proposed, meetingapp.TranscriptProposal{Date: day}); !strings.HasPrefix(said, "filed ") {
				t.Fatalf("File() said %q, want it filed", said)
			}
			rows := projectedRows(t, root)
			if len(rows) != 1 || rows[0]["date"] != day {
				t.Fatalf("index = %v, want one meeting on %s", rows, day)
			}
			if !strings.Contains(readDocuments(t, root), format.word) {
				t.Errorf("the meeting does not hold %q", format.word)
			}
			if huddle {
				return
			}
			if rows[0]["dateSource"] != "operator-asserted" {
				t.Errorf("dateSource = %v, want the operator's assertion", rows[0]["dateSource"])
			}
			code, overrides, stderr := runOverride(t, "corpus", "overrides")
			if code != exitOK || !strings.Contains(overrides, "date "+day) || !strings.Contains(overrides, "serve's page") {
				t.Errorf("overrides = %d %q; stderr = %s, want one date override naming the page", code, overrides, stderr)
			}
			records, _ := filepath.Glob(filepath.Join(root, "intake", "local-file", "*.proposal.json"))
			if len(records) != 1 {
				t.Fatalf("proposals = %v, want one beside the capture", records)
			}
			data, _ := os.ReadFile(records[0])
			var record transcriptProvenance
			if err := json.Unmarshal(data, &record); err != nil || !strings.HasPrefix(record.MeetingKey, "add:") {
				t.Errorf("proposal = %+v, %v, want it under the meeting's own key", record, err)
			}
		})
	}
}

// listingStore fails every List: custody walked where nothing asked for it.
type listingStore struct {
	objectstore.Store
	lists int
}

func (s *listingStore) List(context.Context, string) ([]string, error) {
	s.lists++
	return nil, errors.New("listed")
}

// A transcript read against no meeting proposes no key, so it walks no
// custody: hosted, that walk is a GET per held capture, and it outran Cloud
// Run's request timeout on serve's page (2026-10-16).
func TestAProposalWithNoMeetingReadsNoCustody(t *testing.T) {
	store := &listingStore{Store: objectstoretest.NewMemory()}
	intake := transcriptIntake{data: store, noKey: errors.New("no key")}

	proposal := intake.propose(t.Context(), "call.vtt", []byte("WEBVTT\n\n00:00:00.000 --> 00:00:01.000\n<v Mara>hello\n"), nil)

	if proposal.Refused != "" {
		t.Fatalf("propose refused: %s", proposal.Refused)
	}
	if store.lists != 0 {
		t.Errorf("custody listed %d times for a transcript naming no meeting, want none", store.lists)
	}
}

// prefixStore records every prefix listed.
type prefixStore struct {
	objectstore.Store
	listed []string
}

func (s *prefixStore) List(ctx context.Context, prefix string) ([]string, error) {
	s.listed = append(s.listed, prefix)
	return s.Store.List(ctx, prefix)
}

// A meeting's captures are never a page, an item or a paper: hosted, those
// are thousands of sidecars, a GET each, and walking them left serve's
// transcript filing loading (2026-10-17).
func TestMeetingCapturesWalkNoDocumentKind(t *testing.T) {
	store := &prefixStore{Store: objectstoretest.NewMemory()}
	if _, err := storedMeetingCaptures(t.Context(), artifactstore.New(store, nil)); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []intakedomain.SourceKind{intakedomain.SourceKindZotero, intakedomain.SourceKindFeed, intakedomain.SourceKindLiterature, intakedomain.SourceKindLink} {
		for _, prefix := range store.listed {
			if strings.Contains(prefix, "/"+string(kind)+"/") {
				t.Errorf("listed %s, a document kind", prefix)
			}
		}
	}
	if len(store.listed) == 0 {
		t.Error("listed nothing: a meeting's own kinds went unread")
	}
}

// barrierStore holds every sidecar read until two are in flight at once.
type barrierStore struct {
	objectstore.Store
	mu       sync.Mutex
	inFlight int
	both     chan struct{}
}

func (s *barrierStore) Get(ctx context.Context, key string) (objectstore.Object, error) {
	if strings.HasSuffix(key, ".intake.json") {
		s.mu.Lock()
		if s.inFlight++; s.inFlight == 2 {
			close(s.both)
		}
		s.mu.Unlock()
		select {
		case <-s.both:
		case <-time.After(2 * time.Second):
			return objectstore.Object{}, errors.New("read alone: sidecars are read one at a time")
		}
	}
	return s.Store.Get(ctx, key)
}

// Hosted, a sidecar is a GET, and about a thousand of them read in turn kept
// serve's transcript filing loading for a minute and a half (2026-10-17).
func TestMeetingCapturesAreReadConcurrently(t *testing.T) {
	memory := objectstoretest.NewMemory()
	for i, id := range []intakedomain.IntakeID{"01999999-0000-7000-8000-0000000000a1", "01999999-0000-7000-8000-0000000000a2"} {
		if _, err := artifactstore.New(memory, nil).Put(t.Context(), artifactstore.Request{
			IntakeID: id, RunID: "01999999-0000-7000-8000-00000000000b",
			Source:       intakedomain.Source{Kind: intakedomain.SourceKindTeams, Locator: fmt.Sprintf("recording-%d", i)},
			ArtifactKind: "recording", MediaType: "video/mp4",
			CapturedAt: time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC),
			Body:       strings.NewReader(fmt.Sprint(i)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := storedMeetingCaptures(t.Context(), artifactstore.New(&barrierStore{Store: memory, both: make(chan struct{})}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 {
		t.Errorf("read %d captures, want 2", len(stored))
	}
}

// proposeFile is propose over the file at path, as the page proposes over
// the bytes it was posted.
func (t transcriptIntake) proposeFile(tb testing.TB, path string, parts []string) meetingapp.TranscriptProposal {
	tb.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		return meetingapp.TranscriptProposal{Refused: err.Error()}
	}
	return t.propose(tb.Context(), path, body, parts)
}

// fileFile is file over the file at path, as the page files, saying what it
// did or why it could not.
func (t transcriptIntake) fileFile(tb testing.TB, path string, proposed, confirmed meetingapp.TranscriptProposal) string {
	tb.Helper()
	body, err := os.ReadFile(path)
	var said string
	if err == nil {
		_, said, err = t.file(tb.Context(), os.Getenv(envVaultDir), path, body, proposed, confirmed, "", "cappy-corpus serve's page")
	}
	if err != nil {
		return "could not file " + filepath.Base(path) + ": " + err.Error()
	}
	return said
}

// The drive pass's QuickXorHash read walks every Teams and OneDrive sidecar;
// it reads them concurrently, as the meeting captures are.
func TestHeldQuickXorHashesAreReadConcurrently(t *testing.T) {
	memory := objectstoretest.NewMemory()
	for i, id := range []intakedomain.IntakeID{"01999999-0000-7000-8000-00000000000c", "01999999-0000-7000-8000-00000000000d"} {
		if _, err := artifactstore.New(memory, nil).Put(t.Context(), artifactstore.Request{
			IntakeID: id, RunID: "01999999-0000-7000-8000-00000000000b",
			Source:       intakedomain.Source{Kind: intakedomain.SourceKindOneDrive, Locator: fmt.Sprintf("drive-%d", i)},
			ArtifactKind: "recording", MediaType: "video/mp4",
			CapturedAt: time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC),
			Body:       strings.NewReader(fmt.Sprint(i)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := heldQuickXorHashes(t.Context(), artifactstore.New(&barrierStore{Store: memory, both: make(chan struct{})}, nil)); err != nil {
		t.Fatal(err)
	}
}
