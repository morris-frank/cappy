package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/teams"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/iap"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// seedAdasRecording is seedRecording with Ada on its roster, assembled into
// the meeting document the page lists, whose hash it answers.
func seedAdasRecording(t *testing.T, root string) string {
	t.Helper()
	data := localfs.New(root)
	store := artifactstore.New(data, nil)
	if _, err := store.Put(t.Context(), artifactstore.Request{
		IntakeID:     seededRecordingID,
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
			Participants:        []intakedomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "attendee"}},
		},
		Body: bytes.NewReader([]byte("recording bytes")),
	}); err != nil {
		t.Fatal(err)
	}
	held, err := meetingCaptures(t.Context(), store, testPairKey)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := assemble(t.Context(), data, os.Getenv(envVaultDir), held.captureRows)
	if err != nil || len(summary.Assembled) != 1 {
		t.Fatalf("assemble = %v, %v, want one meeting", summary, err)
	}
	return summary.Assembled[0].Document
}

type failingCompleter struct{}

func (failingCompleter) Complete(context.Context, string, string) (string, error) {
	return "", errors.New("the model is out")
}

// pagePost is one form the page posts, multipart as its forms are, a file
// among the fields where file is non-empty.
func pagePost(t *testing.T, addr, target, assertion string, fields map[string]string, file string, header ...string) (int, string) {
	t.Helper()
	return pagePostNamed(t, addr, target, assertion, fields, "call.m4a.transcript.jsonl", file, header...)
}

// pagePostNamed is pagePost with the file posted under name.
func pagePostNamed(t *testing.T, addr, target, assertion string, fields map[string]string, name, file string, header ...string) (int, string) {
	t.Helper()
	var body bytes.Buffer
	parts := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := parts.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	if file != "" {
		w, err := parts.CreateFormFile("transcript", name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, file)
	}
	_ = parts.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+target, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", parts.FormDataContentType())
	if assertion != "" {
		req.Header.Set(iap.Header, assertion)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	said, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(said)
}

var hiddenField = regexp.MustCompile(`name="(\w+)"(?: type="hidden")? value="([^"]*)"`)

// confirmForm is the fields the confirmation page drew, as a browser would
// send them back.
func confirmForm(page string) map[string]string {
	fields := map[string]string{}
	for _, m := range hiddenField.FindAllStringSubmatch(page, -1) {
		fields[m[1]] = html.UnescapeString(m[2])
	}
	return fields
}

// The page's one write: a reader reads a transcript against a meeting they
// attended, is shown what custody and a model propose, edits it, and files
// it create-only through attach's path — the proposal beside the capture and
// never in its sidecar. Nobody else may file there, a second filing is a
// conflict, and a cross-site post is refused.
func TestServeBehindIAPPageFilesATranscriptProposedThenConfirmed(t *testing.T) {
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	meeting := seedAdasRecording(t, root)
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{
		iapKeysURL: keys.url,
		completer:  proposingCompleter{`{"participants":["Mara","cappy-worker"],"date":"2026-09-20","origin":"teams"}`},
	})
	ada, eve := keys.assertion(t, "ada@acme.example"), keys.assertion(t, "eve@acme.example")
	filed := func() []string {
		held, _ := filepath.Glob(filepath.Join(root, "intake", "local-file", "*.intake.json"))
		return held
	}

	// An open meeting offers no transcript form; filing is the Meetings
	// index's, and a filing against a meeting is still read here.
	if _, _, page := pageGet(t, addr, "/show?locator="+meeting, ada); strings.Contains(page, `action="/transcript"`) {
		t.Errorf("ada's meeting page offers a transcript form:\n%s", page)
	}
	if status, _ := pagePost(t, addr, "/transcript", "", map[string]string{"meeting": meeting}, testTranscript); status != http.StatusUnauthorized {
		t.Errorf("an unverified read = %d, want 401", status)
	}
	if status, said := pagePost(t, addr, "/transcript", eve, map[string]string{"meeting": meeting}, testTranscript); status != http.StatusForbidden || !strings.Contains(said, "attended") {
		t.Errorf("eve reading against ada's meeting = %d %q, want 403 in words", status, said)
	}
	if status, said := pagePost(t, addr, "/transcript", ada, map[string]string{"meeting": meeting}, "RIFF\x24\x00\x00\x00WAVEfmt "+strings.Repeat("\x00", 32)); status != http.StatusBadRequest || !strings.Contains(said, "cappy-worker recording transcribe") {
		t.Errorf("a recording read as a transcript = %d %q, want 400 in words", status, said)
	}

	status, page := pagePost(t, addr, "/transcript", ada, map[string]string{"meeting": meeting}, testTranscript)
	if status != http.StatusOK || !strings.Contains(page, "Mara, cappy-worker") || !strings.Contains(page, html.EscapeString(testPairKey)) || !strings.Contains(page, "inferred") {
		t.Fatalf("ada's proposal = %d, want the key from custody and the model's fields, marked inferred:\n%s", status, page)
	}
	if len(filed()) != 0 {
		t.Fatal("a proposal took custody")
	}
	form := confirmForm(page)
	if _, carried := form["proposal"]; carried {
		t.Errorf("the form carries the proposal a browser could edit: %v", form)
	}
	form["participants"], form["origin"] = "Mara, Lior", "zoom"
	// A forged proposal is ignored: what is recorded as the model's is held
	// by the page, keyed by the reader and the bytes, and never read back.
	form["proposal"] = `{"key":"` + testPairKey + `","participants":["Mallory"],"origin":"forged"}`
	forged := maps.Clone(form)
	forged["body"] = base64.StdEncoding.EncodeToString([]byte(testTranscript + "\n"))
	if status, said := pagePost(t, addr, "/transcript/file", ada, forged, ""); status != http.StatusBadRequest || !strings.Contains(said, "no proposal is held") || len(filed()) != 0 {
		t.Errorf("filing bytes nobody proposed for = %d %q, want 400 in words and nothing filed", status, said)
	}

	if status, _ := pagePost(t, addr, "/transcript/file", ada, form, "", "Sec-Fetch-Site", "cross-site"); status != http.StatusForbidden || len(filed()) != 0 {
		t.Errorf("a cross-site filing = %d, want 403 and nothing filed", status)
	}
	if status, said := pagePost(t, addr, "/transcript/file", eve, form, ""); status != http.StatusForbidden || !strings.Contains(said, "attended") || len(filed()) != 0 {
		t.Errorf("eve filing under ada's key = %d %q, want 403 in words and nothing filed", status, said)
	}
	if status, _ := pagePost(t, addr, "/transcript/file", ada, form, "", "Sec-Fetch-Site", "same-site", "Origin", "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); status != http.StatusForbidden || len(filed()) != 0 {
		t.Errorf("a filing from another extension = %d, want 403 and nothing filed", status)
	}
	// Granular's post, which Chrome marks same-site, is the one exception.
	if status, said := pagePost(t, addr, "/transcript/file", ada, form, "", "Sec-Fetch-Site", "same-site", "Origin", "chrome-extension://edigbaalhkdddcnipmhemebakhoechon"); status != http.StatusCreated || !strings.Contains(said, "filed") {
		t.Fatalf("ada filing from granular = %d, want 201:\n%s", status, said)
	}
	if status, said := pagePost(t, addr, "/transcript/file", ada, form, ""); status != http.StatusConflict || !strings.Contains(said, "nothing was overwritten") {
		t.Errorf("ada filing again = %d %q, want 409 in words", status, said)
	}

	sidecars := filed()
	proposals, _ := filepath.Glob(filepath.Join(root, "intake", "local-file", "*.proposal.json"))
	if len(sidecars) != 1 || len(proposals) != 1 {
		t.Fatalf("custody holds %d sidecars and %d proposals, want one of each", len(sidecars), len(proposals))
	}
	sidecar, _ := os.ReadFile(sidecars[0])
	if strings.Contains(string(sidecar), "Lior") || strings.Contains(string(sidecar), "zoom") {
		t.Errorf("the capture's own sidecar carries the proposal: %s", sidecar)
	}
	data, _ := os.ReadFile(proposals[0])
	var record transcriptProvenance
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	if !record.Inferred || record.Proposed.Origin != "teams" || record.Confirmed.Origin != "zoom" ||
		!reflect.DeepEqual(record.Proposed.Participants, []string{"Mara", "cappy-worker"}) ||
		!reflect.DeepEqual(record.Confirmed.Participants, []string{"Mara", "Lior"}) || record.MeetingKey != testPairKey {
		t.Errorf("proposal = %+v, want the model's answer and ada's beside it", record)
	}
	if held, err := os.ReadFile(strings.TrimSuffix(sidecars[0], ".intake.json")); err != nil || string(held) != testTranscript {
		t.Errorf("custody holds %q, %v, want the uploaded bytes exactly", held, err)
	}
	if !strings.Contains(readDocuments(t, root), "agreed") {
		t.Error("the words did not reach ada's meeting")
	}
}

// A model that does not answer leaves the fields for the reader.
func TestServeBehindIAPPageLeavesADeclinedProposalsFieldsToTheReader(t *testing.T) {
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	meeting := seedAdasRecording(t, root)
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url, completer: failingCompleter{}})

	status, page := pagePost(t, addr, "/transcript", keys.assertion(t, "ada@acme.example"), map[string]string{"meeting": meeting}, testTranscript)
	form := confirmForm(page)
	if status != http.StatusOK || !strings.Contains(page, "the model is out") || form["key"] != testPairKey || form["participants"] != "" || form["origin"] != "" {
		t.Errorf("a declined proposal = %d %v, want the decline said, the key and empty fields:\n%s", status, form, page)
	}
}

// Without IAP the page knows nobody, so it offers no form and takes no post.
func TestServeOnLoopbackTakesNoTranscript(t *testing.T) {
	seedPublicAndPrivate(t)
	addr := startServe(t)
	if status, _ := pagePost(t, addr, "/transcript", "", map[string]string{"meeting": "sha256:00"}, testTranscript); status != http.StatusNotFound {
		t.Errorf("POST /transcript on loopback = %d, want 404: no such route", status)
	}
}

// iapServe is serve behind IAP over root, with a model that declines.
func iapServe(t *testing.T) (string, *iapKeys) {
	t.Helper()
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	return startServeWith(t, corpusServeOptions{iapKeysURL: keys.url, completer: failingCompleter{}}), keys
}

// The page reads each format the CLI reads, and
// files it against the meeting it was read on.
func TestServeBehindIAPPageReadsAndFilesEveryTranscriptFormat(t *testing.T) {
	for _, format := range transcriptFormats(t) {
		t.Run(format.name, func(t *testing.T) {
			root := clitest.IsolatedStore(t)
			t.Setenv(envVaultDir, t.TempDir())
			meeting := seedAdasRecording(t, root)
			addr, keys := iapServe(t)
			ada := keys.assertion(t, "ada@acme.example")

			status, page := pagePostNamed(t, addr, "/transcript", ada, map[string]string{"meeting": meeting}, format.file, string(format.body))
			form := confirmForm(page)
			if status != http.StatusOK || form["key"] != testPairKey {
				t.Fatalf("reading %s = %d %v, want the meeting's key proposed:\n%s", format.file, status, form, page)
			}
			if status, said := pagePost(t, addr, "/transcript/file", ada, form, ""); status != http.StatusCreated {
				t.Fatalf("filing %s = %d:\n%s", format.file, status, said)
			}
			if rows := projectedRows(t, root); len(rows) != 1 || rows[0]["status"] != "ready" {
				t.Fatalf("index = %v, want ada's one meeting, ready", rows)
			}
			if !strings.Contains(readDocuments(t, root), format.word) {
				t.Errorf("ada's meeting does not hold %q", format.word)
			}
		})
	}
}

// With no meeting the page reads a transcript custody does not hold yet and
// files it as a meeting of its own on the reader's day; a huddle
// dates itself. No day, or another day for a huddle, is a 400 filing nothing.
func TestServeBehindIAPPageFilesATranscriptOfAMeetingNotHeldYet(t *testing.T) {
	for _, format := range transcriptFormats(t) {
		t.Run(format.name, func(t *testing.T) {
			root := clitest.IsolatedStore(t)
			t.Setenv(envVaultDir, t.TempDir())
			addr, keys := iapServe(t)
			ada := keys.assertion(t, "ada@acme.example")
			if _, _, page := pageGet(t, addr, "/meetings", ada); !strings.Contains(page, `action="/transcript"`) {
				t.Fatalf("the Meetings page offers ada no transcript form:\n%s", page)
			}

			status, page := pagePostNamed(t, addr, "/transcript", ada, nil, format.file, string(format.body))
			form := confirmForm(page)
			if status != http.StatusOK || form["key"] != "" {
				t.Fatalf("reading %s = %d %v, want no key proposed:\n%s", format.file, status, form, page)
			}
			huddle := format.name == "a Slack huddle"
			day, refused := "2026-09-21", ""
			if huddle {
				day, refused = form["date"], "2026-01-02"
			}
			form["date"] = refused
			if status, said := pagePost(t, addr, "/transcript/file", ada, form, ""); status != http.StatusBadRequest {
				t.Errorf("filing with date %q = %d %q, want 400", form["date"], status, said)
			}
			if _, err := os.Stat(filepath.Join(root, "meetings", "store")); !os.IsNotExist(err) {
				t.Fatal("a refused filing assembled a meeting")
			}

			form["date"] = day
			if status, said := pagePost(t, addr, "/transcript/file", ada, form, ""); status != http.StatusCreated {
				t.Fatalf("filing %s = %d:\n%s", format.file, status, said)
			}
			if status, said := pagePost(t, addr, "/transcript/file", ada, form, ""); status != http.StatusConflict {
				t.Errorf("filing it again = %d %q, want 409", status, said)
			}
			rows := projectedRows(t, root)
			if len(rows) != 1 || rows[0]["date"] != day {
				t.Fatalf("index = %v, want one meeting on %s", rows, day)
			}
			if !strings.Contains(readDocuments(t, root), format.word) {
				t.Errorf("the meeting does not hold %q", format.word)
			}
		})
	}
}

// A live filer, Granular, posts the Teams call's thread and organiser with a
// filing that has no key; the capture stores them as the call's series key,
// exactly Teams' meetingId, and joins the Teams capture of that call on the
// day filed. One of the two alone is a 400 filing nothing.
func TestServeBehindIAPPageStampsALiveFilingWithItsTeamsSeries(t *testing.T) {
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	const oid, thread = "5f3d9a42-1b2c-4d5e-8f7a-9b0c1d2e3f4a", "19:meeting_ZGU4YjNkNDU@thread.v2"
	series := teams.SeriesKey(oid, thread)
	data := localfs.New(root)
	if _, err := artifactstore.New(data, nil).Put(t.Context(), artifactstore.Request{
		IntakeID:     seededRecordingID,
		RunID:        "01999999-0000-7000-8000-00000000000b",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindTeams, Locator: "artifact-recording-1"},
		ArtifactKind: "recording",
		MediaType:    "video/mp4",
		CapturedAt:   time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC),
		Association: intakedomain.Association{
			PairKey: testPairKey, OccurrenceKey: "call-1", SeriesKey: series,
			OccurredAt:          time.Date(2026, 10, 27, 8, 0, 0, 0, time.UTC),
			OccurredAtSource:    intakedomain.DateSourceProvided,
			OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
		},
		Body: bytes.NewReader([]byte("recording bytes")),
	}); err != nil {
		t.Fatal(err)
	}
	addr, keys := iapServe(t)
	ada := keys.assertion(t, "ada@acme.example")

	status, page := pagePostNamed(t, addr, "/transcript", ada, nil, "call.txt", "Robin: the north field\nSam: is wet\n")
	if status != http.StatusOK {
		t.Fatalf("reading = %d:\n%s", status, page)
	}
	form := confirmForm(page)
	form["date"], form["organizer_oid"] = "2026-10-27", oid
	if status, said := pagePost(t, addr, "/transcript/file", ada, form, ""); status != http.StatusBadRequest {
		t.Fatalf("filing with an organiser and no thread = %d %q, want 400", status, said)
	}
	form["meeting_thread"] = thread
	if status, said := pagePost(t, addr, "/transcript/file", ada, form, ""); status != http.StatusCreated {
		t.Fatalf("filing = %d:\n%s", status, said)
	}

	stored, err := storedMeetingCaptures(t.Context(), artifactstore.New(data, nil))
	if err != nil {
		t.Fatal(err)
	}
	var stamped bool
	for _, row := range stored {
		if row.intake.Source.Kind == intakedomain.SourceKindLocalFile {
			stamped = row.intake.Association.SeriesKey == series
		}
	}
	if !stamped {
		t.Errorf("the filed capture does not carry series key %q", series)
	}
	if rows := projectedRows(t, root); len(rows) != 1 || rows[0]["date"] != "2026-10-27" {
		t.Fatalf("index = %v, want the filing joined with the Teams call", rows)
	}
}
