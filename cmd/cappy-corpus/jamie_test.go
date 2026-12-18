package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// jamieAccount serves testdata/jamie's responses to the two /me procedures
// and counts what was fetched.
type jamieAccount struct {
	t        *testing.T
	data     string
	vault    string
	fixtures string
	mu       sync.Mutex
	fetched  []string
	since    []any
	// altGet, when set, names the fixture for a meeting fetch — for a body
	// that differs between two fetches of one meeting.
	altGet func(id string, nth int) string
	// gone are the meetings Jamie answers 404 for and no longer lists.
	gone map[string]bool
}

func newJamieAccount(t *testing.T) *jamieAccount {
	return newJamieAccountFrom(t, filepath.Join("..", "..", "testdata", "jamie"))
}

// newJamieAccountFrom serves a different fixture directory, for a listing the
// shared fixtures cannot express.
func newJamieAccountFrom(t *testing.T, dir string) *jamieAccount {
	t.Helper()
	fixtures, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := &jamieAccount{t: t, data: t.TempDir(), vault: t.TempDir(), fixtures: fixtures}
	server := httptest.NewServer(http.HandlerFunc(a.serve))
	t.Cleanup(server.Close)
	t.Setenv("CAPPY_JAMIE_API_KEY", "personal-key")
	t.Setenv(envJamieBaseURL, server.URL)
	t.Setenv("CAPPY_DATA_DIR", a.data)
	t.Setenv(envVaultDir, a.vault)
	t.Setenv(envCloudRunJob, "mario-intake-sweep") // a named source is captured on the hosted job only
	t.Setenv(runtime.EnvProfile, "workstation")
	t.Setenv(envBucket, "")
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	return a
}

func (a *jamieAccount) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.t.Errorf("%s %s: pull jamie writes to nothing", r.Method, r.URL.Path)
		http.Error(w, "no", http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		JSON map[string]any `json:"json"`
	}
	_ = json.Unmarshal([]byte(r.URL.Query().Get("input")), &input)
	a.mu.Lock()
	defer a.mu.Unlock()
	name := ""
	switch r.URL.Path {
	case "/me/meetings.list":
		a.since = append(a.since, input.JSON["startDate"])
		name = "meetings-list-1.json"
		if input.JSON["cursor"] != nil {
			name = "meetings-list-2.json"
		}
		if a.gone["mtg_01JBQ9W1DX"] && name == "meetings-list-2.json" {
			_, _ = w.Write([]byte(`{"result":{"data":{"json":{"meetings":[],"nextCursor":null}}}}`))
			return
		}
	case "/me/meetings.get":
		id, _ := input.JSON["meetingId"].(string)
		a.fetched = append(a.fetched, id)
		if a.gone[id] {
			http.NotFound(w, r)
			return
		}
		name = "meeting-" + id + ".json"
		if a.altGet != nil {
			name = a.altGet(id, len(a.fetched))
		}
	default:
		a.t.Errorf("unexpected GET %s", r.URL.Path)
		http.NotFound(w, r)
		return
	}
	body, err := os.ReadFile(filepath.Join(a.fixtures, name))
	if err != nil {
		a.t.Error(err)
	}
	_, _ = w.Write(body)
}

// A pass holds each meeting once, renders it as a meeting note, and moves the
// watermark; the next lists from there and fetches nothing it holds.
func TestPullJamieCapturesEachMeetingOnceAndRendersIt(t *testing.T) {
	a := newJamieAccount(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("capture pull jamie = %d; stderr = %s", code, stderr.String())
	}
	if len(a.fetched) != 3 {
		t.Errorf("fetched %v, want the three listed meetings", a.fetched)
	}
	watermark, err := os.ReadFile(filepath.Join(a.data, jamieWatermarkKey))
	if err != nil || strings.TrimSpace(string(watermark)) != "2026-10-28T09:00:00Z" {
		t.Errorf("watermark = %q, %v, want the newest startTime listed", watermark, err)
	}
	var notes []string
	_ = filepath.WalkDir(a.vault, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".md") {
			body, _ := os.ReadFile(path)
			notes = append(notes, string(body))
		}
		return nil
	})
	if !strings.Contains(strings.Join(notes, "\n"), "The third had a protocol deviation.") {
		t.Errorf("no meeting note carries the transcript; notes = %q", notes)
	}

	a.fetched, a.since = nil, nil
	stderr.Reset()
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("second capture pull jamie = %d; stderr = %s", code, stderr.String())
	}
	if len(a.fetched) != 0 {
		t.Errorf("second pass fetched %v, want nothing held asked for again", a.fetched)
	}
	if len(a.since) != 1 || a.since[0] != "2026-10-28T09:00:00Z" {
		t.Errorf("second pass listed from %v, want one page from the watermark", a.since)
	}
}

// A meeting whose transcript Jamie recorded as garbage — a bare "@" is a real
// one — is skipped, named on stderr, while the rest of the pass holds, assembles
// and moves the watermark past it. Failing the pass instead would hold nothing
// behind the bad meeting and re-fetch everything on every retry.
func TestPullJamieSkipsAMeetingWhoseTranscriptDoesNotParse(t *testing.T) {
	a := newJamieAccountFrom(t, filepath.Join("..", "..", "testdata", "jamie-degenerate"))

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("capture pull jamie = %d; stderr = %s", code, stderr.String())
	}
	if len(a.fetched) != 2 {
		t.Errorf("fetched %v, want both listed meetings", a.fetched)
	}
	if !strings.Contains(stderr.String(), "mtg_degenerate") {
		t.Errorf("stderr does not name the skipped meeting; stderr = %s", stderr.String())
	}
	held, err := filepath.Glob(filepath.Join(a.data, "intake", "jamie", "*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 2 { // the healthy meeting's bytes and its sidecar
		t.Errorf("held %d files, want only the healthy meeting's two; %v", len(held), held)
	}
	watermark, err := os.ReadFile(filepath.Join(a.data, jamieWatermarkKey))
	if err != nil || strings.TrimSpace(string(watermark)) != "2026-07-02T09:00:00Z" {
		t.Errorf("watermark = %q, %v, want the newest startTime listed, bad meeting included", watermark, err)
	}
	var notes []string
	_ = filepath.WalkDir(a.vault, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".md") {
			body, _ := os.ReadFile(path)
			notes = append(notes, string(body))
		}
		return nil
	})
	if !strings.Contains(strings.Join(notes, "\n"), "The effect is there in two of the three sites.") {
		t.Errorf("no meeting note carries the healthy transcript; notes = %q", notes)
	}
}

// A listing that overlaps a page boundary fetches one meeting twice, and
// Jamie's meeting JSON carries fields that move between reads — the two
// fetches need not agree byte for byte. The pass still completes: the changed
// bytes capture beside the held ones, and both versions assemble.
func TestPullJamieCompletesWhenARefetchedMeetingChanged(t *testing.T) {
	a := newJamieAccountFrom(t, filepath.Join("..", "..", "testdata", "jamie-overlap"))
	a.altGet = func(id string, nth int) string {
		if nth >= 2 {
			return "meeting-mtg_overlap-2.json"
		}
		return "meeting-" + id + ".json"
	}

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("capture pull jamie = %d; stderr = %s", code, stderr.String())
	}
	held, err := filepath.Glob(filepath.Join(a.data, "intake", "jamie", "*"))
	if err != nil {
		t.Fatal(err)
	}
	// One meeting fetched twice with different bytes: two captures — four
	// files — with the changed version published beside the held one.
	if len(held) != 4 {
		t.Errorf("held %d files, want both versions' bytes and sidecars; %v", len(held), held)
	}
}

func TestASweepWithNoJamieKeySkipsIt(t *testing.T) {
	a := newJamieAccount(t)
	t.Setenv("CAPPY_JAMIE_API_KEY", "")
	for _, src := range sweepSources() {
		if src.verb != "jamie" {
			continue
		}
		var stdout, stderr bytes.Buffer
		if _, err := src.run(t.Context(), newRootCmd(), &stdout, &stderr); !errors.Is(err, errNotConsulted) {
			t.Fatalf("no key = %v, want jamie not consulted", err)
		}
		if entries, _ := os.ReadDir(a.data); len(entries) != 0 {
			t.Errorf("skipped, and wrote %v", entries)
		}
		return
	}
	t.Fatal("the sweep has no jamie source")
}

// The sixth format: a Jamie meeting is read by its bytes, its turns timed and
// its speakers' names without the address Jamie appends.
func TestReadTranscriptReadsAJamieMeeting(t *testing.T) {
	var envelope struct {
		Result struct {
			Data struct {
				JSON json.RawMessage `json:"json"`
			} `json:"data"`
		} `json:"result"`
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "jamie", "meeting-mtg_01JBX3QK7Z.json"))
	if err != nil || json.Unmarshal(raw, &envelope) != nil {
		t.Fatalf("fixture: %v", err)
	}
	read, err := readTranscript("meeting.json", envelope.Result.Data.JSON, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if read.mediaType != jamie.MediaType || len(read.utterances) != 3 {
		t.Fatalf("read = %s with %d utterances, want a Jamie meeting's three turns", read.mediaType, len(read.utterances))
	}
	if first := read.utterances[0]; first.Speaker != "Mara Field" || !first.Timed || first.End != 14*time.Second {
		t.Errorf("first utterance = %+v, want Mara Field, timed 00:00 - 00:14", first)
	}
}

// jamiePass's counts and edges, pinned: the first pass captures every listed
// meeting and records each capture as an input and each meeting it assembled
// as outputs; the second, listing from the watermark, holds them already and
// captures, assembles and records nothing.
func TestJamiePassCountsAndEdges(t *testing.T) {
	newJamieAccount(t)
	api := jamie.NewClient("personal-key", jamie.WithBaseURL(os.Getenv(envJamieBaseURL)))
	data := objectstoretest.NewMemory()
	vault := t.TempDir()
	at := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)

	first, edges, err := jamiePass(t.Context(), api, data, vault, "0192f0c4-0000-7000-8000-000000000001", at, nil, newMeetingsProgress(io.Discard, false, theme.PlainWords()))
	if err != nil {
		t.Fatal(err)
	}
	if first.listed != 3 || first.captured != 3 || len(first.meetings) != 3 {
		t.Errorf("first pass = %d listed, %d captured, %d assembled, want 3, 3, 3", first.listed, first.captured, len(first.meetings))
	}
	if want := time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC); !first.watermark.Equal(want) {
		t.Errorf("first watermark = %v, want %v", first.watermark, want)
	}
	kinds := map[string]int{}
	for _, in := range edges.Inputs {
		kinds["in "+in.Kind]++
	}
	for _, out := range edges.Outputs {
		kinds["out "+out.Kind]++
	}
	if want := map[string]int{"in transcript": 3, "out meeting-document": 3, "out meeting-note": 3}; fmt.Sprint(kinds) != fmt.Sprint(want) {
		t.Errorf("first pass edges = %v, want %v", kinds, want)
	}

	second, edges, err := jamiePass(t.Context(), api, data, vault, "0192f0c4-0000-7000-8000-000000000002", at.Add(time.Hour), nil, newMeetingsProgress(io.Discard, false, theme.PlainWords()))
	if err != nil {
		t.Fatal(err)
	}
	if second.listed != 2 || second.captured != 0 || len(second.meetings) != 0 || !second.watermark.IsZero() {
		t.Errorf("second pass = %+v, want the watermark's page listed and nothing captured, assembled or moved", second)
	}
	if len(edges.Inputs) != 0 || len(edges.Outputs) != 0 {
		t.Errorf("second pass edges = %+v, want none", edges)
	}
}

// A pull says itself while it runs, as the teams and drive pulls do: listing,
// each meeting held of how many, then assembling, all before the summary,
// which is unchanged.
func TestPullJamieReportsItsProgressBeforeItsSummary(t *testing.T) {
	newJamieAccount(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie", "-v"}, &stdout, &stderr); code != 0 {
		t.Fatalf("capture pull jamie -v = %d; stderr = %s", code, stderr.String())
	}
	out := stderr.String()
	last := -1
	for _, want := range []string{
		"listing Jamie meetings",
		"holding 1/3 meetings",
		"holding 3/3 meetings",
		"assembling 3 meetings",
		"3 meetings listed, 3 newly captured",
	} {
		at := strings.Index(out, want)
		if at < 0 {
			t.Fatalf("stderr = %q, want it to contain %q", out, want)
		}
		if at < last {
			t.Errorf("stderr = %q, want %q after what came before it", out, want)
		}
		last = at
	}
}

// The held meeting's source is theme's mark, a word only under --no-glyphs.
func TestHoldingAJamieMeetingDrawsItsSourceInTheme(t *testing.T) {
	var glyphed, plain bytes.Buffer
	newMeetingsProgress(&glyphed, true, theme.NerdFont()).holding(2, 3, intakedomain.SourceKindJamie, "mtg_01JBX3QK7Z")
	newMeetingsProgress(&plain, true, theme.PlainWords()).holding(2, 3, intakedomain.SourceKindJamie, "mtg_01JBX3QK7Z")
	for _, want := range []string{"holding 2/3 meetings", "mtg_01JBX3QK7Z"} {
		if !strings.Contains(plain.String(), want) || !strings.Contains(glyphed.String(), want) {
			t.Errorf("output = %q / %q, want both to contain %q", plain.String(), glyphed.String(), want)
		}
	}
	if !strings.Contains(plain.String(), "jamie") {
		t.Errorf("plain output = %q, want it to name jamie", plain.String())
	}
	if mark := theme.NerdFont().Source(string(intakedomain.SourceKindJamie)); !strings.Contains(glyphed.String(), mark) {
		t.Errorf("glyphed output = %q, want it to contain %q", glyphed.String(), mark)
	}
}

// A meeting held before Jamie wrote its transcript is read again only when
// named, and its note then carries the words the empty capture lacked.
func TestPullJamieRefetchesANamedHeldMeeting(t *testing.T) {
	src := filepath.Join("..", "..", "testdata", "jamie")
	dir := t.TempDir()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		body, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if e.Name() == "meeting-mtg_01JBVA2M4C.json" {
			empty := strings.Replace(string(body), `"Mara Field\n###### 00:00 - 00:05\nJust me today.\n"`, `""`, 1)
			if err := os.WriteFile(filepath.Join(dir, "meeting-empty.json"), []byte(empty), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := newJamieAccountFrom(t, dir)
	refetching := false
	a.altGet = func(id string, _ int) string {
		if id == "mtg_01JBVA2M4C" && !refetching {
			return "meeting-empty.json"
		}
		return "meeting-" + id + ".json"
	}
	notes := func() string {
		var all []string
		_ = filepath.WalkDir(a.vault, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(path, ".md") {
				body, _ := os.ReadFile(path)
				all = append(all, string(body))
			}
			return nil
		})
		return strings.Join(all, "\n")
	}
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("capture pull jamie = %d; stderr = %s", code, stderr.String())
	}
	if strings.Contains(notes(), "Just me today.") {
		t.Fatal("the first pass held words Jamie had not written yet")
	}

	refetching, a.fetched = true, nil
	if code := execute([]string{"capture", "pull", "jamie", "--refetch", "mtg_01JBVA2M4C"}, &stdout, &stderr); code != 0 {
		t.Fatalf("capture pull jamie --refetch = %d; stderr = %s", code, stderr.String())
	}
	if len(a.fetched) != 1 || a.fetched[0] != "mtg_01JBVA2M4C" {
		t.Errorf("fetched %v, want the named meeting alone", a.fetched)
	}
	if !strings.Contains(notes(), "Just me today.") {
		t.Errorf("no note carries the refetched transcript; notes = %q", notes())
	}
}

// A held meeting Jamie deleted leaves the index behind an exclude, its bytes
// still held, and a second check hides nothing more.
func TestHideWithdrawnJamieExcludesADeletedMeeting(t *testing.T) {
	a := newJamieAccount(t)
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("capture pull jamie = %d; stderr = %s", code, stderr.String())
	}
	if rows := projectedRows(t, a.data); len(rows) != 3 {
		t.Fatalf("index holds %d meetings, want the three pulled", len(rows))
	}

	a.gone = map[string]bool{"mtg_01JBQ9W1DX": true}
	for pass, want := range []int{1, 0} {
		hidden, err := hideWithdrawnJamie(t.Context())
		if err != nil || hidden != want {
			t.Fatalf("pass %d: hid %d, %v; want %d", pass, hidden, err, want)
		}
	}
	if rows := projectedRows(t, a.data); len(rows) != 2 {
		t.Errorf("index holds %d meetings, want the deleted one gone", len(rows))
	}
	held, _ := filepath.Glob(filepath.Join(a.data, "intake", "jamie", "mtg_01JBQ9W1DX-*"))
	if len(held) == 0 {
		t.Error("the deleted meeting's bytes left custody, want them held")
	}

	// serve --excluded projects it back, tagged deleted.
	docs, err := projectCorpus(t.Context(), io.Discard, true)
	if err != nil {
		t.Fatal(err)
	}
	var tags []string
	for _, doc := range docs {
		if doc.meeting && doc.Metadata.Excluded != nil {
			tags = append(tags, doc.Metadata.Excluded.Tag)
		}
	}
	if !slices.Equal(tags, []string{"deleted"}) {
		t.Errorf("--excluded tags %v, want the one meeting deleted", tags)
	}
}
