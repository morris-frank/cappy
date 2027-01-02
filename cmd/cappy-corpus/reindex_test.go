package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingcontract "github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// storeMeeting writes one meeting into the document store the way a refresh
// would, so the command under test reads documents cappy wrote rather than
// fixtures written to suit it.
func storeMeeting(t *testing.T, root string, captures ...meetingdomain.Capture) string {
	t.Helper()
	return storeMeetingIn(t, localfs.New(root), captures...)
}

// storeMeetingIn is storeMeeting into any store: hosted custody's bucket too.
func storeMeetingIn(t *testing.T, store objectstore.Store, captures ...meetingdomain.Capture) string {
	t.Helper()

	meetings := meetingdomain.Assemble(captures, nil, time.UTC)
	if len(meetings) != 1 {
		t.Fatalf("assembled %d meetings, want exactly one", len(meetings))
	}
	document, err := json.Marshal(meetingcontract.ToDocument(meetings[0]))
	if err != nil {
		t.Fatalf("marshal document: %v", err)
	}

	result, err := docstore.New(store).Put(context.Background(), document)
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	return result.Hash
}

func meetingCapture(hash string, opts ...func(*meetingdomain.Capture)) meetingdomain.Capture {
	capture := meetingdomain.Capture{
		IntakeID:            "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		SourceKind:          "teams",
		Kind:                meetingdomain.KindTranscript,
		ContentHash:         "sha256:" + strings.Repeat(hash, 64/len(hash)),
		MediaType:           "text/vtt",
		OccurredAt:          time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC),
		OccurredAtSource:    meetingdomain.DateSourceProvided,
		OccurredAtPrecision: meetingdomain.DatePrecisionDateTime,
		Title:               "Soil trial interpretation",
	}
	for _, opt := range opts {
		opt(&capture)
	}
	return capture
}

// hostedStore is clitest.IsolatedStore as the hosted job holds it, the one place
// `corpus rebuild` rebuilds the meeting index.
func hostedStore(t *testing.T) string {
	t.Helper()
	t.Setenv("CAPPY_PROFILE", "job")
	return clitest.IsolatedStore(t)
}

// projectedRows is every meeting the stored documents under store project
// into, one map per row: the document's fields plus label and meetingHash.
func projectedRows(t *testing.T, store string) []map[string]any {
	t.Helper()

	data := localfs.New(store)
	projection, err := meetingapp.NewProjector(documentReader{docstore.New(data)}, overridestore.New(data)).Project(t.Context())
	if err != nil {
		t.Fatalf("project meetings: %v", err)
	}
	rows := make([]map[string]any, 0, len(projection.Rows))
	for _, row := range projection.Rows {
		encoded, err := json.Marshal(meetingcontract.ToDocument(row.Meeting))
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		fields["label"], fields["meetingHash"], fields["statusReason"] = row.Label, row.MeetingHash, row.Meeting.StatusReason()
		rows = append(rows, fields)
	}
	return rows
}

// A rebuild writes no meeting index: nothing read meetings/index.jsonl, so it
// was dropped (2026-11-23). What the run reports is the extractions it rewrote.
func TestExecute_Reindex_WritesNoMeetingIndex(t *testing.T) {
	store := hostedStore(t)
	storeMeeting(t, store, meetingCapture("aa"))

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"corpus", "rebuild", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(store, "meetings", "index.jsonl")); !os.IsNotExist(err) {
		t.Errorf("a rebuild wrote the meeting index: %v", err)
	}

	var envelope struct {
		Status string `json:"status"`
		Data   struct {
			SchemaVersion int             `json:"schemaVersion"`
			Extractions   json.RawMessage `json:"extractions"`
			Index         *string         `json:"index"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("unmarshal result: %v; stdout = %s", err, stdout.String())
	}
	if envelope.Status != "ok" || envelope.Data.SchemaVersion != reindexResultVersion || envelope.Data.Extractions == nil || envelope.Data.Index != nil {
		t.Errorf("result = %s, want an ok version %d result carrying extractions and no index", stdout.String(), reindexResultVersion)
	}
}

// Progress is stderr's, whatever --json says: off a terminal the live line is
// one line per phase, in the order the phases run, and stdout is still the one
// result object and nothing else.
func TestExecute_Reindex_NamesEachPhaseOnStderrAndLeavesStdoutTheResult(t *testing.T) {
	storeMeeting(t, hostedStore(t), meetingCapture("aa"))

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"corpus", "rebuild", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	var envelope map[string]any
	if err := json.NewDecoder(&stdout).Decode(&envelope); err != nil || envelope["operation"] != "corpus-rebuild" {
		t.Fatalf("stdout is not the result object: %v, %v", err, envelope)
	}
	if rest := strings.TrimSpace(stdout.String()); rest != "" {
		t.Errorf("stdout carries %q after the result object", rest)
	}
	log := stderr.String()
	at := -1
	for _, phase := range []rebuildPhase{rebuildExtractions} {
		i := strings.Index(log, "cappy-corpus: "+phase.label)
		if i <= at {
			t.Fatalf("stderr does not name %q after the phase before it:\n%s", phase.label, log)
		}
		at = i
	}
	if strings.ContainsAny(log, "\r\x1b") {
		t.Errorf("stderr off a terminal carries a carriage return or an escape: %q", log)
	}
}

func TestRebuildLabelCountsWithinAPhase(t *testing.T) {
	for _, tc := range []struct {
		phase       rebuildPhase
		done, total int
		want        string
	}{
		{rebuildExtractions, 3, 40, "regenerating extractions: 3/40 captures"},
		{rebuildExtractions, 0, 0, "regenerating extractions"},
	} {
		if got := rebuildLabel(tc.phase, tc.done, tc.total); got != tc.want {
			t.Errorf("rebuildLabel(%q, %d, %d) = %q, want %q", tc.phase.label, tc.done, tc.total, got, tc.want)
		}
	}
}

// A markdown transcript assembled before a change to how one reads keeps the
// old reading in its stored document; --reassemble-markdown writes it again.
func TestExecute_Reindex_ReassembleMarkdownRewritesAStaleReading(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	body := "**Ana:** the trial read well.\n\n**Current state:** two sites pending.\n"
	result, err := artifactstore.New(localfs.New(root), nil).Put(t.Context(), artifactstore.Request{
		IntakeID:     "01999999-0000-7000-8000-00000000000c",
		RunID:        "01999999-0000-7000-8000-00000000000d",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: "summary.md"},
		ArtifactKind: "transcript",
		MediaType:    markdownMediaType,
		CapturedAt:   time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC),
		Association: intakedomain.Association{
			PairKey:             "summary-01",
			OccurredAt:          time.Date(2026, 9, 20, 8, 0, 0, 0, time.UTC),
			OccurredAtSource:    intakedomain.DateSourceProvided,
			OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
			Title:               "Trial review",
		},
		Body: strings.NewReader(body),
	})
	if err != nil {
		t.Fatalf("seed transcript: %v", err)
	}
	stale := fromIntake(result.Intake)
	stale.Utterances = []meetingdomain.Utterance{{Speaker: "Ana", Text: "the trial read well."}, {Speaker: "Current state", Text: "two sites pending."}}
	storeMeeting(t, root, stale)

	if code, _, stderr := runOverride(t, "corpus", "rebuild", "--reassemble-markdown"); code != exitOK {
		t.Fatalf("rebuild = %d; stderr = %s", code, stderr)
	} else if !strings.Contains(stderr, "re-assembled 1 meetings") {
		t.Errorf("stderr = %q, want the meeting it re-assembled", stderr)
	}
	rows := projectedRows(t, root)
	if len(rows) != 1 {
		t.Fatalf("rows = %v, want the one meeting", rows)
	}
	if encoded, _ := json.Marshal(rows[0]); strings.Contains(string(encoded), `"Current state"`) {
		t.Errorf("row = %s, still reads a lead-in as a speaker", encoded)
	}
}

// A Teams capture dated to the day alone, assembled before assembly timed
// one approximately, keeps no time; --reassemble-date-only writes it again.
func TestExecute_Reindex_ReassembleDateOnlyTimesAnUntimedMeeting(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	published := time.Date(2026, 9, 20, 10, 41, 0, 0, time.UTC)
	result, err := artifactstore.New(localfs.New(root), nil).Put(t.Context(), artifactstore.Request{
		IntakeID:     "01999999-0000-7000-8000-00000000000e",
		RunID:        "01999999-0000-7000-8000-00000000000f",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindTeams, Locator: "transcript-1"},
		ArtifactKind: "transcript",
		MediaType:    "text/vtt",
		CapturedAt:   time.Date(2026, 9, 20, 11, 0, 0, 0, time.UTC),
		Association: intakedomain.Association{
			PairKey:             "pair-01",
			OccurredAt:          published,
			OccurredAtSource:    intakedomain.DateSourceProvided,
			OccurredAtPrecision: intakedomain.DatePrecisionDate,
		},
		Body: strings.NewReader("WEBVTT\n\n00:00:01.000 --> 00:00:02.000\n<v Ana>The trial read well.</v>\n"),
	})
	if err != nil {
		t.Fatalf("seed transcript: %v", err)
	}
	// Assembled as a source no instant is trusted from: the document an
	// assembly before approximate times wrote.
	stale := fromIntake(result.Intake)
	stale.SourceKind = "local-file"
	storeMeeting(t, root, stale)

	if code, _, stderr := runOverride(t, "corpus", "rebuild", "--reassemble-date-only"); code != exitOK {
		t.Fatalf("rebuild = %d; stderr = %s", code, stderr)
	} else if !strings.Contains(stderr, "re-assembled 1 meetings") {
		t.Errorf("stderr = %q, want the meeting it re-assembled", stderr)
	}
	rows := projectedRows(t, root)
	if len(rows) != 1 || rows[0]["occurredAt"] != published.Format(time.RFC3339) || rows[0]["datePrecision"] != "approximate" {
		t.Fatalf("rows = %+v, want the one meeting timed approximately at %v", rows, published)
	}
}

// Two filed copies of one call's captions, each assembled as its own meeting
// before assembly joined the same words, are one meeting once
// --reassemble-transcripts writes them again.
func TestExecute_Reindex_ReassembleTranscriptsJoinsTheSameWords(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	var vtt strings.Builder
	vtt.WriteString("WEBVTT\n\n")
	for i := range 40 {
		fmt.Fprintf(&vtt, "00:%02d:%02d.000 --> 00:%02d:%02d.500\n<v Ana>cue %d of the trial: the sites read well and the samples went to the lab</v>\n\n", i/60, i%60, i/60, i%60, i)
	}
	for i, locator := range []string{"first.vtt", "second.vtt"} {
		result, err := artifactstore.New(localfs.New(root), nil).Put(t.Context(), artifactstore.Request{
			IntakeID:     intakedomain.IntakeID(fmt.Sprintf("01999999-0000-7000-8000-0000000001%d0", i)),
			RunID:        intakedomain.RunRef(fmt.Sprintf("01999999-0000-7000-8000-0000000001%d1", i)),
			Source:       intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: locator},
			ArtifactKind: "transcript",
			MediaType:    "text/vtt",
			CapturedAt:   time.Date(2026, 9, 20, 11, 0, 0, 0, time.UTC),
			Association: intakedomain.Association{
				OccurredAt:          time.Date(2026, 9, 20, 9, 10*i, 0, 0, time.UTC),
				OccurredAtSource:    intakedomain.DateSourceProvided,
				OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
			},
			Body: strings.NewReader(vtt.String() + strings.Repeat("\n", i)),
		})
		if err != nil {
			t.Fatalf("seed transcript: %v", err)
		}
		storeMeeting(t, root, fromIntake(result.Intake))
	}

	if code, _, stderr := runOverride(t, "corpus", "rebuild", "--reassemble-transcripts"); code != exitOK {
		t.Fatalf("rebuild = %d; stderr = %s", code, stderr)
	} else if !strings.Contains(stderr, "re-assembled 1 meetings") {
		t.Errorf("stderr = %q, want the one meeting it re-assembled", stderr)
	}
}

// A transcript re-assembled over the same captures and overrides as its
// stored document is unordered against it (domain.Index), so the old reading
// is removed or it would win half the time. The notes are the desk's
// `cappy capture render`'s: a rebuild from the workstation writes none into
// the vault, where the desk would take them for edits and stop updating them.
func TestExecute_Reindex_ReassembleTranscriptsReplacesTheOldReadingAndPublishesNoNote(t *testing.T) {
	root := hostedRoot(t)
	vault := t.TempDir()
	t.Setenv(envVaultDir, vault)
	result, err := artifactstore.New(localfs.New(root), nil).Put(t.Context(), artifactstore.Request{
		IntakeID:     "01999999-0000-7000-8000-000000000201",
		RunID:        "01999999-0000-7000-8000-000000000202",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: "call.vtt"},
		ArtifactKind: "transcript",
		MediaType:    "text/vtt",
		CapturedAt:   time.Date(2026, 9, 20, 11, 0, 0, 0, time.UTC),
		Association: intakedomain.Association{
			OccurredAt:          time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC),
			OccurredAtSource:    intakedomain.DateSourceProvided,
			OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
		},
		Body: strings.NewReader("WEBVTT\n\n00:00:01.000 --> 00:00:02.000\n<v Ana>The trial read well.</v>\n"),
	})
	if err != nil {
		t.Fatalf("seed transcript: %v", err)
	}
	stale := fromIntake(result.Intake)
	stale.Utterances = []meetingdomain.Utterance{{Speaker: "Speaker 0", Text: "The trial read well."}}
	staleHash := storeMeeting(t, root, stale)

	if code, _, stderr := runOverride(t, "corpus", "rebuild", "--reassemble-transcripts"); code != exitOK {
		t.Fatalf("rebuild = %d; stderr = %s", code, stderr)
	}
	stored, err := readStoredMeetings(t.Context(), localfs.New(root))
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].Hash == staleHash {
		t.Errorf("stored = %d documents, want the re-assembly alone", len(stored))
	}
	if entries, _ := os.ReadDir(vault); len(entries) != 0 {
		t.Errorf("vault holds %d entries, want none: the notes are the desk's", len(entries))
	}
}
