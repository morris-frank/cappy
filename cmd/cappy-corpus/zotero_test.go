package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/gen/contract/consoleresult"
	"github.com/morris-frank/cappy/internal/gen/contract/intakesidecar"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/zotero"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/runtime"
)

const zoteroGroup = "6463098"

// zoteroStandIn is what the fake storage serves for GTDB's PDF, FULBD8YN;
// any other file is it followed by the attachment's key.
const zoteroStandIn = "%PDF-1.7\nstand-in\n"

// zoteroLibrary serves testdata/zotero's real responses and refuses anything
// that is not a GET.
type zoteroLibrary struct {
	*httptest.Server
	t        *testing.T
	data     string
	fixtures string
	// edited is the library after items.since-2152.json: GTDB's child note
	// edited and a new annotation on its PDF, its files untouched.
	edited bool
	// files counts each attachment's file asked for.
	files map[string]int
	// onFile, where set, is told of each attachment's file asked for.
	onFile func(r *http.Request, key string)
}

func newZoteroLibrary(t *testing.T) *zoteroLibrary {
	t.Helper()
	fixtures, err := filepath.Abs(filepath.Join("..", "..", "testdata", "zotero"))
	if err != nil {
		t.Fatal(err)
	}
	l := &zoteroLibrary{t: t, data: t.TempDir(), fixtures: fixtures, files: map[string]int{}}
	l.Server = httptest.NewServer(http.HandlerFunc(l.serve))
	t.Cleanup(l.Close)
	t.Setenv("CAPPY_ZOTERO_API_KEY", "zotero-fixture")
	t.Setenv("CAPPY_ZOTERO_GROUP_ID", zoteroGroup)
	t.Setenv(envZoteroBaseURL, l.URL)
	t.Setenv("CAPPY_DATA_DIR", l.data)
	t.Setenv(envCloudRunJob, "mario-intake-sweep") // a named source is captured on the hosted job only
	t.Setenv(envConverter, "")
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	return l
}

func (l *zoteroLibrary) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		l.t.Errorf("%s %s: pull zotero writes to nothing", r.Method, r.URL.Path)
		http.Error(w, "no", http.StatusMethodNotAllowed)
		return
	}
	prefix := "/groups/" + zoteroGroup + "/items"
	switch {
	case r.URL.Path == "/storage/FULBD8YN":
		_, _ = w.Write([]byte(zoteroStandIn))
	case strings.HasPrefix(r.URL.Path, "/storage/"):
		_, _ = w.Write([]byte(zoteroStandIn + strings.TrimPrefix(r.URL.Path, "/storage/")))
	case r.URL.Path == prefix+"/FLUQWZEX/file":
		w.WriteHeader(http.StatusNotFound)
	case strings.HasPrefix(r.URL.Path, prefix+"/") && strings.HasSuffix(r.URL.Path, "/file"):
		l.files[strings.Split(r.URL.Path, "/")[4]]++
		if l.onFile != nil {
			l.onFile(r, strings.Split(r.URL.Path, "/")[4])
		}
		w.Header().Set("Location", l.URL+"/storage/"+strings.Split(r.URL.Path, "/")[4])
		w.WriteHeader(http.StatusFound)
	case strings.HasPrefix(r.URL.Path, prefix+"/") && strings.HasSuffix(r.URL.Path, "/children"):
		parent := strings.Split(r.URL.Path, "/")[4]
		l.answer(w, func(_ string, it zoteroFixtureItem) bool { return it.Data.ParentItem == parent })
	case r.URL.Path == "/groups/"+zoteroGroup+"/collections":
		l.fixture(w, "collections.json", "1")
	case r.URL.Path == prefix+"/top" && r.URL.Query().Get("format") == "keys":
		if r.URL.Query().Get("start") == "0" {
			raw, err := os.ReadFile(filepath.Join(l.fixtures, "items.top.keys"))
			if err != nil {
				l.t.Fatal(err)
			}
			_, _ = w.Write(raw)
		}
	case r.URL.Path != prefix:
		l.t.Errorf("unexpected GET %s", r.URL)
		http.Error(w, "no", http.StatusNotFound)
	case r.Header.Get("If-Modified-Since-Version") == "2152" && l.edited:
		w.Header().Set("Last-Modified-Version", "2172")
		w.Header().Set("Total-Results", "2")
		_, _ = w.Write(l.read("items.since-2152.json"))
	case r.Header.Get("If-Modified-Since-Version") == "2152" || r.Header.Get("If-Modified-Since-Version") == "2172":
		w.WriteHeader(http.StatusNotModified)
	case r.URL.Query().Get("itemKey") != "":
		// Zotero answers the items it holds under those keys, and nothing
		// for one the library deleted.
		keys := strings.Split(r.URL.Query().Get("itemKey"), ",")
		l.answer(w, func(key string, _ zoteroFixtureItem) bool { return slices.Contains(keys, key) })
	case r.URL.Query().Get("since") == "2140" || r.URL.Query().Get("since") == "":
		l.fixture(w, "items.since-2140.json", "6")
	case r.URL.Query().Get("since") != "":
		// Any other position before 2152 is the items modified after it.
		since, _ := strconv.Atoi(r.URL.Query().Get("since"))
		l.answerFrom(w, "items.since-2140.json", func(_ string, it zoteroFixtureItem) bool { return it.Version > since })
	default:
		l.t.Errorf("unexpected GET %s", r.URL)
		http.Error(w, "no", http.StatusBadRequest)
	}
}

func (l *zoteroLibrary) read(name string) []byte {
	raw, err := os.ReadFile(filepath.Join(l.fixtures, name))
	if err != nil {
		l.t.Fatal(err)
	}
	return raw
}

func (l *zoteroLibrary) fixture(w http.ResponseWriter, name, total string) {
	w.Header().Set("Last-Modified-Version", "2152")
	w.Header().Set("Total-Results", total)
	_, _ = w.Write(l.read(name))
}

// zoteroFixtureItem is the part of a fixture's item the fake library sorts by.
type zoteroFixtureItem struct {
	Key     string
	Version int
	Data    struct{ ParentItem string }
}

// answerFrom is the items of one listing fixture that match, as Zotero sent
// them.
func (l *zoteroLibrary) answerFrom(w http.ResponseWriter, name string, matches func(string, zoteroFixtureItem) bool) {
	l.t.Helper()
	var items []json.RawMessage
	if err := json.Unmarshal(l.read(name), &items); err != nil {
		l.t.Fatal(err)
	}
	var kept [][]byte
	for _, raw := range items {
		var it zoteroFixtureItem
		_ = json.Unmarshal(raw, &it)
		if matches(it.Key, it) {
			kept = append(kept, raw)
		}
	}
	l.respond(w, kept)
}

// answer is every item the library holds in its current state that matches,
// each at its highest version, as Zotero sent it.
func (l *zoteroLibrary) answer(w http.ResponseWriter, matches func(string, zoteroFixtureItem) bool) {
	names := []string{"items.since-2140.json", "items.since-2160.json", "items.itemKey-8SYZHBBC.json"}
	if l.edited {
		names = append(names, "items.since-2152.json")
	}
	var order []string
	held := map[string]json.RawMessage{}
	versions := map[string]int{}
	for _, name := range names {
		var items []json.RawMessage
		if err := json.Unmarshal(l.read(name), &items); err != nil {
			l.t.Fatal(err)
		}
		for _, raw := range items {
			var it zoteroFixtureItem
			_ = json.Unmarshal(raw, &it)
			if !matches(it.Key, it) {
				continue
			}
			if _, ok := held[it.Key]; !ok {
				order = append(order, it.Key)
			}
			if it.Version >= versions[it.Key] {
				held[it.Key], versions[it.Key] = raw, it.Version
			}
		}
	}
	raws := make([][]byte, len(order))
	for i, key := range order {
		raws[i] = held[key]
	}
	l.respond(w, raws)
}

// respond answers raws as one page holding every result, at version 2152.
func (l *zoteroLibrary) respond(w http.ResponseWriter, raws [][]byte) {
	w.Header().Set("Last-Modified-Version", "2152")
	w.Header().Set("Total-Results", strconv.Itoa(len(raws)))
	_, _ = w.Write(append(append([]byte("["), bytes.Join(raws, []byte(","))...), ']'))
}

func (l *zoteroLibrary) pull(t *testing.T, args ...string) zoteroResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := execute(append([]string{"capture", "pull", "zotero", "--json"}, args...), &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}
	var envelope consoleresult.ConsoleResult
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v; stdout = %s", err, stdout.String())
	}
	payload, _ := json.Marshal(envelope.Data)
	var result zoteroResult
	if err := json.Unmarshal(payload, &result); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	return result
}

func (l *zoteroLibrary) projection(t *testing.T, body []byte) string {
	t.Helper()
	hex := strings.TrimPrefix(contenthash.String(string(body)), "sha256:")
	got, err := os.ReadFile(filepath.Join(l.data, "extractions", "sha256-"+hex+".md"))
	if err != nil {
		t.Fatalf("read projection: %v", err)
	}
	return string(got)
}

// A pass from a stored watermark takes custody of each item's file with its
// CSL-JSON in the sidecar, custodies an item Zotero holds no file for as its
// CSL-JSON, projects each, and moves the watermark to the library's version.
func TestExecute_PullZotero_MirrorsTheLibraryFromItsWatermark(t *testing.T) {
	l := newZoteroLibrary(t)
	if err := os.MkdirAll(filepath.Dir(filepath.Join(l.data, zoteroWatermarkKey)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.data, zoteroWatermarkKey), []byte("2140\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := l.pull(t)
	if result.Changed != 6 || result.Found != 3 || result.Projected != 3 || result.Version != 2152 {
		t.Errorf("result = %+v, want 6 changed, 3 items found and projected, version 2152", result)
	}
	// No OpenRouter key here, so every projection is metadata only.
	if result.MetadataOnly != 3 {
		t.Errorf("MetadataOnly = %d, want 3 with no converter", result.MetadataOnly)
	}
	if got, _ := os.ReadFile(filepath.Join(l.data, zoteroWatermarkKey)); string(got) != "2152\n" {
		t.Errorf("watermark = %q, want the library's version", got)
	}

	sidecars, _ := filepath.Glob(filepath.Join(l.data, "intake", "zotero", "*.intake.json"))
	if len(sidecars) != 3 {
		t.Fatalf("sidecars = %v, want one per item", sidecars)
	}
	kinds := map[string]int{}
	for _, path := range sidecars {
		raw, _ := os.ReadFile(path)
		var sidecar intakesidecar.IntakeSidecar
		if err := json.Unmarshal(raw, &sidecar); err != nil {
			t.Fatal(err)
		}
		kinds[sidecar.Artifact.Kind]++
		if sidecar.Association == nil || sidecar.Association.Citation == nil {
			t.Errorf("%s carries no citation", path)
		}
	}
	if kinds["attachment"] != 2 || kinds["citation"] != 1 {
		t.Errorf("kinds = %v, want two files and one citation where Zotero holds no file", kinds)
	}

	gtdb := l.projection(t, []byte(zoteroStandIn))
	assertZoteroNote(t, gtdb)
	if body := projectionBody(t, []byte(gtdb)); !strings.HasPrefix(body, "> Metadata only: not extracted, because ") || !strings.Contains(body, "CAPPY_OPENROUTER_API_KEY") {
		t.Errorf("projection body = %q, want why nothing was extracted", body)
	}

	// Unchanged since: one 304, nothing captured, the watermark where it was.
	again := l.pull(t)
	if again.Found != 0 || again.Version != 0 {
		t.Errorf("second pass = %+v, want nothing found and the watermark unmoved", again)
	}
}

// A pass cut short keeps what it captured: the watermark stands at a version
// every item before the cut was captured up to, so a hosted job that times out
// mid-pass is not one that fails every sweep after it, and the next pass
// resumes from there without skipping an item. The pass takes the items in
// that order: GTDB's attachments changed at 2141, Hunt's preprint at 2145,
// and the third item, whose file the cut lands on, at 2149.
func TestExecute_PullZotero_APassCutShortKeepsItsProgress(t *testing.T) {
	l := newZoteroLibrary(t)
	if err := os.MkdirAll(filepath.Dir(filepath.Join(l.data, zoteroWatermarkKey)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.data, zoteroWatermarkKey), []byte("2140\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l.onFile = func(r *http.Request, key string) {
		if key == "DIN5UGV5" {
			// GCS takes one write of an object a second: the second item's
			// checkpoint waits, and the cut is what writes it.
			if got, _ := os.ReadFile(filepath.Join(l.data, zoteroWatermarkKey)); string(got) == "2148\n" {
				t.Error("the second item's checkpoint was written within a second of the first")
			}
			cancel()
			<-r.Context().Done()
		}
	}
	var stdout, stderr bytes.Buffer
	if code := run(ctx, []string{"capture", "pull", "zotero", "--json"}, &stdout, &stderr); code == exitOK {
		t.Fatalf("a pass cut short exited %d, want a failure", code)
	}
	if got, _ := os.ReadFile(filepath.Join(l.data, zoteroWatermarkKey)); string(got) != "2148\n" {
		t.Errorf("watermark after the cut = %q, want 2148: the two items before it are held", got)
	}

	l.onFile = nil
	result := l.pull(t)
	if result.Found != 1 || result.Version != 2152 {
		t.Errorf("resumed pass = %+v, want the one item left and the watermark at 2152", result)
	}
	for _, item := range []string{"8SYZHBBC", "R9J7ZAYD", "A27R4LX3"} {
		if sidecars, _ := filepath.Glob(filepath.Join(l.data, "intake", "zotero", item+"-*.intake.json")); len(sidecars) != 1 {
			t.Errorf("%s captures = %v, want one", item, sidecars)
		}
	}
}

// A --full pass reads every item from zero but never moves the watermark back
// past one already further on, and reports no version it did not move to.
func TestExecute_PullZotero_AFullPassNeverMovesTheWatermarkBack(t *testing.T) {
	l := newZoteroLibrary(t)
	if err := os.MkdirAll(filepath.Dir(filepath.Join(l.data, zoteroWatermarkKey)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.data, zoteroWatermarkKey), []byte("9999\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := l.pull(t, "--full")
	if result.Found != 3 || result.Projected != 3 || result.Version != 0 {
		t.Errorf("result = %+v, want all 3 items read and no version moved to", result)
	}
	if got, _ := os.ReadFile(filepath.Join(l.data, zoteroWatermarkKey)); string(got) != "9999\n" {
		t.Errorf("watermark = %q, want it where it was", got)
	}
}

// With Mistral OCR, an item's file is projected as its citation over its
// content, and the converter's markdown is kept beside it.
func TestExecute_PullZotero_ProjectsTheAttachmentThroughMistralOCR(t *testing.T) {
	l := newZoteroLibrary(t)
	ocrConverts(t, "## Results\n\nThe taxonomy grew.\n")

	result := l.pull(t, "--full")
	if result.Projected != 3 || result.MetadataOnly != 1 {
		t.Errorf("result = %+v, want 3 projected and 1 metadata only: FLUQWZEX has no file", result)
	}
	gtdb := l.projection(t, []byte(zoteroStandIn))
	assertZoteroNote(t, gtdb)
	if body := projectionBody(t, []byte(gtdb)); body != "## Results\n\nThe taxonomy grew.\n" {
		t.Errorf("projection body = %q, want the OCR's text alone", body)
	}
	if !strings.Contains(gtdb, "  - \""+contenthash.String(zoteroStandIn)+"\"\n") {
		t.Errorf("projection =\n%s\nwant its provenance naming the attachment", gtdb)
	}
	hex := strings.TrimPrefix(contenthash.String(zoteroStandIn), "sha256:")
	if raw, err := os.ReadFile(filepath.Join(l.data, "extractions", "sha256-"+hex+".raw.md")); err != nil || !strings.Contains(string(raw), "The taxonomy grew.") {
		t.Errorf("raw projection = %q, %v, want the OCR's markdown", raw, err)
	}
}

// A child note edited and an annotation added in Zotero, its PDF the same
// file, refresh the item's metadata and its projection without the PDF
// downloaded again or converted again: the later version is held beside the
// capture, whose sidecar keeps the one it was taken with, and the note states
// it over the text the OCR made the first time.
func TestExecute_PullZotero_RefreshesAnEditedItemWithoutDownloadingItsFileAgain(t *testing.T) {
	l := newZoteroLibrary(t)
	posts := ocrConverts(t, "## Results\n\nThe taxonomy grew.\n")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(l.data, zoteroWatermarkKey)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.data, zoteroWatermarkKey), []byte("2140\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l.pull(t)
	if l.files["FULBD8YN"] != 1 {
		t.Fatalf("first pass asked for FULBD8YN %d times, want once", l.files["FULBD8YN"])
	}
	first := l.projection(t, []byte(zoteroStandIn))
	if okf.Value(first, "itemType") != "journalArticle" || !strings.Contains(first, "  - \"Reading notes\"\n") || !strings.Contains(first, "    text: \"highlighted datasets\"\n") {
		t.Errorf("first projection =\n%s\nwant the item's type, its note and its annotation", first)
	}
	converted := *posts

	l.edited = true
	result := l.pull(t)
	if result.Found != 1 || result.Version != 2172 || result.Outcomes[string(artifactstore.OutcomeUnchanged)] != 1 {
		t.Errorf("result = %+v, want GTDB found, held unchanged, and the watermark at 2172", result)
	}
	if l.files["FULBD8YN"] != 1 {
		t.Errorf("FULBD8YN asked for %d times, want once: its file is the one held", l.files["FULBD8YN"])
	}
	if *posts != converted {
		t.Errorf("OpenRouter asked %d more times, want none: the text is the one held", *posts-converted)
	}

	revision := filepath.Join(l.data, "zotero", "groups", zoteroGroup, "items", "8SYZHBBC", "2172.json")
	raw, err := os.ReadFile(revision)
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	var held intakesidecar.ZoteroItem
	if err := json.Unmarshal(raw, &held); err != nil || held.Version != 2172 || len(held.Attachments) != 2 || len(held.Attachments[0].Annotations) != 2 {
		t.Errorf("revision = %s (%v), want version 2172 with both annotations", raw, err)
	}
	sidecars, _ := filepath.Glob(filepath.Join(l.data, "intake", "zotero", "8SYZHBBC-*.intake.json"))
	if len(sidecars) != 1 {
		t.Fatalf("sidecars = %v, want GTDB's one capture", sidecars)
	}
	sidecar, _ := os.ReadFile(sidecars[0])
	if !strings.Contains(string(sidecar), `"version": 2159`) || strings.Contains(string(sidecar), "Q8M2XK4T") {
		t.Errorf("sidecar =\n%s\nwant the metadata it was taken with, never rewritten", sidecar)
	}

	gtdb := l.projection(t, []byte(zoteroStandIn))
	assertZoteroNote(t, gtdb)
	for _, want := range []string{
		"  - \"# Reading notes\\n\\nR10 spans **715 230** bacterial genomes; see the [GTDB site](https://gtdb.ecogenomic.org).\"\n",
		"    text: \"species clusters\"\n    comment: \"compare with R9\"\n",
		"    text: \"highlighted datasets\"\n",
	} {
		if !strings.Contains(gtdb, want) {
			t.Errorf("projection =\n%s\nwant it to hold %q", gtdb, want)
		}
	}
	if body := projectionBody(t, []byte(gtdb)); body != "## Results\n\nThe taxonomy grew.\n" {
		t.Errorf("projection body = %q, want the OCR's text from the first pass", body)
	}
	if !strings.Contains(gtdb, "  - \""+contenthash.String(zoteroStandIn)+"\"\n") {
		t.Errorf("projection =\n%s\nwant its provenance still naming the attachment", gtdb)
	}
}

// assertZoteroNote checks gtdb is GTDB release 10's projection as extract's
// note: one frontmatter carrying the citation's fields, and nothing of the
// retired renderer's — no zotero key, no extracted flag, no heading, no second
// frontmatter inside the body.
func assertZoteroNote(t *testing.T, gtdb string) {
	t.Helper()
	for key, want := range map[string]string{
		"title":      "GTDB release 10: a complete and systematic taxonomy for 715\u00a0230 bacterial and 17\u00a0245 archaeal genomes",
		"date":       "2026-01-06",
		"sourceKind": "zotero",
		"locator":    "zotero/groups/" + zoteroGroup + "/items/8SYZHBBC",
		"sourceUrl":  "https://doi.org/10.1093/nar/gkaf1040",
		"doi":        "10.1093/nar/gkaf1040",
		"citation":   "Nucleic Acids Research 54:D743",
		"marioClaim": "derived",
	} {
		if got := okf.Value(gtdb, key); got != want {
			t.Errorf("projection %s = %q, want %q", key, got, want)
		}
	}
	if !strings.Contains(gtdb, "authors:\n  - \"Parks, Donovan H\"\n") {
		t.Errorf("projection =\n%s\nwant its authors", gtdb)
	}
	body := projectionBody(t, []byte(gtdb))
	if strings.Count(gtdb, "---\n") != 2 || strings.Contains(body, "---") || strings.Contains(body, "# GTDB") || strings.Contains(gtdb, "zotero: ") || strings.Contains(gtdb, "extracted: ") {
		t.Errorf("projection =\n%s\nwant one frontmatter and nothing of the retired renderer's", gtdb)
	}
}

// heldZotero takes custody of a citation for the Zotero item named, as a pass
// from before annotations were skipped did, and writes its projection.
func (l *zoteroLibrary) heldZotero(t *testing.T, item, id string) (string, string) {
	t.Helper()
	body := `{"id":"23493360/` + item + `","type":"document","title":"highlighted datasets"}`
	stored, err := artifactstore.New(localfs.New(l.data), nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     intakedomain.IntakeID(id),
		RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindZotero, Locator: "zotero/groups/" + zoteroGroup + "/items/" + item},
		ArtifactKind: "citation",
		MediaType:    "application/vnd.citationstyles.csl+json",
		CapturedAt:   time.Date(2026, 10, 20, 3, 24, 14, 0, time.UTC),
		Association:  intakedomain.Association{Citation: []byte(body)},
		Body:         strings.NewReader(body),
	})
	if err != nil {
		t.Fatalf("Put(%s) error = %v", item, err)
	}
	hex := strings.TrimPrefix(contenthash.String(body), "sha256:")
	projection := filepath.Join(l.data, "extractions", "sha256-"+hex+".md")
	if err := os.MkdirAll(filepath.Dir(projection), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projection, []byte("---\nzotero: \""+item+"\"\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(l.data, stored.Key), projection
}

// A held annotation, captured as an item before the capture knew better, is
// deleted with its projection; an item the library deleted stays held; and
// what is held is counted against Zotero's items/top, in words where the two
// differ.
func TestExecute_PullZotero_DeletesHeldAnnotationsAndReportsParity(t *testing.T) {
	l := newZoteroLibrary(t)
	annotation, annotated := l.heldZotero(t, "NAEYR9J3", "019fda81-83cf-72d1-bd4a-f55b6715f8a1")
	deleted, deletedProjection := l.heldZotero(t, "DELETED1", "019fda81-83cf-72d1-bd4a-f55b6715f8a2")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "zotero", "--full"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}
	for _, gone := range []string{annotation, artifactstore.SidecarKey(annotation), annotated} {
		if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s survived the pass: %v", gone, err)
		}
	}
	for _, kept := range []string{deleted, artifactstore.SidecarKey(deleted), deletedProjection} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s, of an item the library deleted, did not stay held: %v", kept, err)
		}
	}
	for _, want := range []string{
		"deleted 1 annotation captures with their projections",
		"holds 4 items where Zotero's library has 4 top-level: 1 of Zotero's not held here, and 1 held that Zotero no longer lists at its top level",
	} {
		if !strings.Contains(strings.Join(strings.Fields(stderr.String()), " "), want) {
			t.Errorf("stderr missing %q:\n%s", want, stderr.String())
		}
	}

	again := l.pull(t)
	if again.Removed != 0 || again.Held != 4 || again.TopLevel != 4 || again.Unheld != 1 || again.Gone != 1 {
		t.Errorf("second pass = %+v, want nothing removed and the same parity", again)
	}
}

func TestZoteroParityIsSaidInWords(t *testing.T) {
	if got := (zoteroResult{Held: 3, TopLevel: 3}).parity(); got != "holds all 3 of Zotero's top-level items" {
		t.Errorf("parity() = %q", got)
	}
	if got := (zoteroResult{Held: 2, TopLevel: 3, Unheld: 1}).parity(); got != "holds 2 items where Zotero's library has 3 top-level: 1 of Zotero's not held here" {
		t.Errorf("parity() = %q", got)
	}
}

// sweepsZoteroRow drives the bare sweep's zotero row alone: the other rows
// would spend tenants this fixture holds no credential for.
func sweepsZoteroRow(t *testing.T) (string, error) {
	t.Helper()
	for _, src := range sweepSources() {
		if src.verb == "zotero" {
			var stdout, stderr bytes.Buffer
			_, err := src.run(t.Context(), newRootCmd(), &stdout, &stderr)
			return stderr.String(), err
		}
	}
	t.Fatal("the sweep has no zotero source")
	return "", nil
}

func TestAHostedSweepCapturesZotero(t *testing.T) {
	l := newZoteroLibrary(t)
	if stderr, err := sweepsZoteroRow(t); err != nil {
		t.Fatalf("the sweep's zotero source failed: %v; stderr = %s", err, stderr)
	}
	if entries, _ := os.ReadDir(filepath.Join(l.data, "extractions")); len(entries) == 0 {
		t.Error("the sweep projected no item")
	}
}

// A sweep with no Zotero key, or no group, did not consult Zotero: the row says
// so, and takes custody of nothing.
func TestASweepWithNoZoteroKeySkipsIt(t *testing.T) {
	for _, name := range []string{"CAPPY_ZOTERO_API_KEY", "CAPPY_ZOTERO_GROUP_ID"} {
		t.Run(name, func(t *testing.T) {
			l := newZoteroLibrary(t)
			t.Setenv(name, "")
			if _, err := sweepsZoteroRow(t); !errors.Is(err, errNotConsulted) {
				t.Fatalf("a missing %s = %v, want the source not consulted", name, err)
			}
			if entries, _ := os.ReadDir(l.data); len(entries) != 0 {
				t.Errorf("skipped, and wrote %v", entries)
			}
		})
	}
}

// A key Zotero refuses fails that row alone.
func TestASweepWithARefusedZoteroKeyFailsThatSource(t *testing.T) {
	newZoteroLibrary(t)
	refusing := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		http.Error(rw, "Forbidden", http.StatusForbidden)
	}))
	t.Cleanup(refusing.Close)
	t.Setenv(envZoteroBaseURL, refusing.URL)
	if _, err := sweepsZoteroRow(t); err == nil || errors.Is(err, errNotConsulted) {
		t.Fatalf("a refused key = %v, want the zotero source failed", err)
	}
}

// The sweep itself: a Zotero row skipped for want of a key neither fails the
// sweep nor stops the source before it.
func TestASweepWithNoZoteroKeySkipsItAndExitsZero(t *testing.T) {
	newZoteroLibrary(t)
	t.Setenv("CAPPY_ZOTERO_API_KEY", "")
	t.Setenv(runtime.EnvProfile, "job")
	ran := source{verb: "teams", run: func(context.Context, *cobra.Command, io.Writer, io.Writer) (*ingestCounts, error) { return nil, nil }}
	var stdout, stderr bytes.Buffer
	if err := sweep(t.Context(), newRootCmd(), []source{ran, {verb: "zotero", run: sweepZotero}}, &stdout, &stderr); err != nil {
		t.Errorf("sweep = %v, want nil; stderr = %s", err, stderr.String())
	}
}

// A capture held before Zotero's metadata was is matched to Zotero's MD5 by
// custody's own digest for it, read from a listing: the bytes are never read.
func TestZoteroHeldFileMatchesALegacyCaptureByItsListedDigest(t *testing.T) {
	data := unreadable{objectstoretest.NewMemory(), t}
	const key = "intake/zotero/8SYZHBBC-abc.pdf"
	if err := data.Create(t.Context(), key, strings.NewReader(zoteroStandIn)); err != nil {
		t.Fatal(err)
	}
	legacy := zoteroHeld{key: key, item: "8SYZHBBC", intake: intakedomain.Intake{Artifact: intakedomain.CapturedArtifact{Ref: artifact.Ref{Kind: zotero.KindAttachment}}}}
	sum := md5.Sum([]byte(zoteroStandIn))
	for md5Hex, want := range map[string]bool{hex.EncodeToString(sum[:]): true, "40f3fa2c4474797fd9fa6a1cf0b12793": false} {
		_, ok, err := zoteroHeldFile(t.Context(), data, []zoteroHeld{legacy}, zotero.Attachment{Key: "FULBD8YN", MD5: md5Hex})
		if err != nil || ok != want {
			t.Errorf("zoteroHeldFile(md5 %s) = %v, %v, want %v", md5Hex, ok, err, want)
		}
	}
}

// unreadable is a store whose objects must not be read whole.
type unreadable struct {
	*objectstoretest.Memory
	t *testing.T
}

func (u unreadable) Get(ctx context.Context, key string) (objectstore.Object, error) {
	u.t.Errorf("Get(%s): the digest listing should have answered", key)
	return u.Memory.Get(ctx, key)
}
