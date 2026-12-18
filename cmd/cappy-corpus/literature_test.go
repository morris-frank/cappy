package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	"github.com/morris-frank/cappy/internal/gen/contract/consoleresult"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// literatureConfig is four saved queries: two PubMed queries sharing one
// paper, and two bioRxiv queries sharing one preprint.
const literatureConfig = `
[[literature]]
name = "maize"
source = "pubmed"
query = "soil microbiome maize"

[[literature]]
name = "ethylene"
source = "pubmed"
query = "ethylene rhizosphere multifunctionality OR 42688251[uid]"
fulltext = true

[[literature]]
name = "phage"
source = "biorxiv"
category = "microbiology"
keywords = ["phage"]
fulltext = true

[[literature]]
name = "soil"
source = "biorxiv"
category = "microbiology"
keywords = ["soil"]
`

// literatureServices serves testdata/literature's real answers for
// E-utilities, Europe PMC and bioRxiv, refuses anything but a GET, and counts
// the full texts it handed out. fulltext, where set, is served in place of
// the fixture's article.
type literatureServices struct {
	*httptest.Server
	data      string
	fulltexts int
	fulltext  []byte
}

func newLiteratureServices(t *testing.T) *literatureServices {
	t.Helper()
	fixtures, err := filepath.Abs(filepath.Join("..", "..", "testdata", "literature"))
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		raw, err := os.ReadFile(filepath.Join(fixtures, name))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	s := &literatureServices{data: t.TempDir()}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s: pull literature writes to nothing", r.Method, r.URL.Path)
			http.Error(w, "no", http.StatusMethodNotAllowed)
			return
		}
		query := r.URL.Query()
		switch {
		case r.URL.Path == "/entrez/eutils/esearch.fcgi" && query.Get("term") == "soil microbiome maize":
			_, _ = w.Write(read("esearch-soil-microbiome-maize.json"))
		case r.URL.Path == "/entrez/eutils/esearch.fcgi":
			_, _ = w.Write(read("esearch-ethylene-rhizosphere.json"))
		case r.URL.Path == "/entrez/eutils/efetch.fcgi":
			_, _ = w.Write(read("efetch.xml"))
		case r.URL.Path == "/europepmc/webservices/rest/search":
			pmid := strings.TrimSuffix(strings.TrimPrefix(query.Get("query"), "EXT_ID:"), " AND SRC:MED")
			_, _ = w.Write(read("europepmc-" + pmid + ".json"))
		case strings.HasSuffix(r.URL.Path, "/fullTextXML"), strings.HasPrefix(r.URL.Path, "/content/early/"):
			s.fulltexts++
			if s.fulltext != nil {
				_, _ = w.Write(s.fulltext)
				return
			}
			_, _ = w.Write(read("fulltext-PMC13533974.xml"))
		case strings.HasPrefix(r.URL.Path, "/details/biorxiv/"):
			_, _ = w.Write(read("biorxiv-details-microbiology.json"))
		default:
			t.Errorf("unexpected GET %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	if err := os.WriteFile(filepath.Join(s.data, "config.toml"), []byte(literatureConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envLiteratureBaseURL, s.URL)
	t.Setenv("CAPPY_NCBI_API_KEY", "")
	t.Setenv("CAPPY_DATA_DIR", s.data)
	t.Setenv(envCloudRunJob, "mario-intake-sweep") // a named source is captured on the hosted job only
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	return s
}

func (s *literatureServices) pull(t *testing.T) literatureResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "literature", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}
	var envelope consoleresult.ConsoleResult
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v; stdout = %s", err, stdout.String())
	}
	payload, _ := json.Marshal(envelope.Data)
	var result literatureResult
	if err := json.Unmarshal(payload, &result); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	return result
}

// held is every literature capture's locator, by artifact kind.
func (s *literatureServices) held(t *testing.T) map[string][]string {
	t.Helper()
	store := artifactstore.New(localfs.New(s.data), nil)
	keys, err := store.List(t.Context(), intakedomain.SourceKindLiterature)
	if err != nil {
		t.Fatal(err)
	}
	held := map[string][]string{}
	for _, key := range keys {
		intake, err := store.Capture(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		held[intake.Artifact.Kind] = append(held[intake.Artifact.Kind], intake.Source.Locator)
	}
	return held
}

func TestPullLiteratureHoldsAPaperTwoQueriesFindOnce(t *testing.T) {
	s := newLiteratureServices(t)
	result := s.pull(t)

	held := s.held(t)
	if got := len(held["pubmed-record"]); got != 3 {
		t.Errorf("PubMed records held = %v, want three papers, the one both queries found held once", held["pubmed-record"])
	}
	if got := held["biorxiv-record"]; len(got) != 2 {
		t.Errorf("bioRxiv records held = %v, want phage's two, the one soil also found held once", got)
	}
	// ethylene's open paper and both of phage's preprints, cc by and cc_no.
	// Ethylene's other paper is not open access, and soil asked for no full
	// text.
	if got := held["fulltext"]; len(got) != 3 {
		t.Errorf("full texts held = %v, want three", got)
	}
	if result.Captured != 5 || result.Repeated != 2 || result.FullText != 3 || result.NotOpen != 1 {
		t.Errorf("result = %+v, want 5 captured, 2 repeated, 3 full texts and 1 not open", result)
	}
}

func TestPullLiteratureCapturesNothingNewTheSecondTime(t *testing.T) {
	s := newLiteratureServices(t)
	s.pull(t)
	before := s.fulltexts

	result := s.pull(t)
	if result.Captured != 0 || result.FullText != 0 || result.Held != 5 {
		t.Errorf("second pass = %+v, want nothing captured and every paper already held", result)
	}
	if s.fulltexts != before {
		t.Errorf("the second pass fetched %d full texts again, want none", s.fulltexts-before)
	}
	for _, name := range []string{"maize", "ethylene", "phage", "soil"} {
		raw, err := os.ReadFile(filepath.Join(s.data, "watermarks", "literature", name+".watermark"))
		if err != nil {
			t.Fatalf("watermark for %s: %v", name, err)
		}
		if got, want := strings.TrimSpace(string(raw)), time.Now().UTC().Format(time.DateOnly); got != want {
			t.Errorf("%s watermark = %q, want today, %q", name, got, want)
		}
	}
}

func TestPullLiteratureLeavesWhatZoteroHolds(t *testing.T) {
	s := newLiteratureServices(t)
	store := artifactstore.New(localfs.New(s.data), nil)
	if _, err := store.Put(t.Context(), artifactstore.Request{
		IntakeID:     "01a0e1c4-2b7e-7d10-8f35-6c2a9e1b4d07",
		RunID:        "01a0e1c4-29f1-7a88-b0c4-1d5e3f7a9c26",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindZotero, Locator: "zotero/groups/6463098/items/8SYZHBBC"},
		ArtifactKind: "citation",
		MediaType:    "application/vnd.citationstyles.csl+json",
		CapturedAt:   time.Date(2026, 9, 26, 8, 14, 2, 0, time.UTC),
		Association:  intakedomain.Association{Citation: []byte(`{"DOI":"10.1021/ACS.JAFC.6C05425","type":"article-journal"}`)},
		Body:         strings.NewReader(`{"DOI":"10.1021/ACS.JAFC.6C05425"}`),
	}); err != nil {
		t.Fatal(err)
	}

	result := s.pull(t)
	for _, locator := range s.held(t)["pubmed-record"] {
		if locator == "literature/doi/10.1021/acs.jafc.6c05425" {
			t.Errorf("held %s, which the Zotero mirror already holds", locator)
		}
	}
	if result.InZotero != 2 {
		t.Errorf("InZotero = %d, want the paper each PubMed query found counted", result.InZotero)
	}
}

func TestPullLiteratureWithNoSavedQueryIsExit4(t *testing.T) {
	s := newLiteratureServices(t)
	if err := os.Remove(filepath.Join(s.data, "config.toml")); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "literature"}, &stdout, &stderr); code != 4 {
		t.Errorf("execute() = %d, want 4; stderr = %s", code, stderr.String())
	}
}

func TestPullLiteratureRefusesAnInvalidQuery(t *testing.T) {
	s := newLiteratureServices(t)
	if err := os.WriteFile(filepath.Join(s.data, "config.toml"), []byte("[[literature]]\nname = \"x\"\nsource = \"arxiv\"\nquery = \"soil\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "literature"}, &stdout, &stderr); code != 2 {
		t.Errorf("execute() = %d, want 2; stderr = %s", code, stderr.String())
	}
}

// fullTexts is every held full text's capture, read from custody.
func (s *literatureServices) fullTexts(t *testing.T) []intakedomain.Intake {
	t.Helper()
	store := artifactstore.New(localfs.New(s.data), nil)
	keys, err := store.List(t.Context(), intakedomain.SourceKindLiterature)
	if err != nil {
		t.Fatal(err)
	}
	var texts []intakedomain.Intake
	for _, key := range keys {
		intake, err := store.Capture(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		if intake.Artifact.Kind == "fulltext" {
			texts = append(texts, intake)
		}
	}
	if len(texts) == 0 {
		t.Fatal("no full text held")
	}
	return texts
}

func (s *literatureServices) projectionPath(t *testing.T, intake intakedomain.Intake) string {
	t.Helper()
	key, err := artifact.ProjectionKey(intake.Artifact.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(s.data, filepath.FromSlash(key))
}

func TestPullLiteratureProjectsAHeldFullTextUnderItsContentHash(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("..", "..", "testdata", "literature", "fulltext-PMC13533974.xml"))
	if err != nil {
		t.Fatal(err)
	}
	s := newLiteratureServices(t)
	s.pull(t)

	for _, intake := range s.fullTexts(t) {
		raw, err := os.ReadFile(intake.Artifact.Location)
		if err != nil || !bytes.Equal(raw, fixture) {
			t.Errorf("%s: the held XML is not the bytes served (%v)", intake.Source.Locator, err)
		}
		md, err := os.ReadFile(s.projectionPath(t, intake))
		if err != nil {
			t.Fatalf("%s: no projection: %v", intake.Source.Locator, err)
		}
		front, _, _ := strings.Cut(strings.TrimPrefix(string(md), "---\n"), "---\n")
		if !strings.Contains(front, "marioClaim: derived") || !strings.Contains(front, intake.Artifact.ContentHash) {
			t.Errorf("projection's provenance = %q, want derived from %s", front, intake.Artifact.ContentHash)
		}
		// One projection per content hash: papers served the same bytes share
		// it, under whichever full text's locator projected it first.
		if okf.Value(string(md), "doi") != "10.3389/fmicb.2026.1923567" || !strings.HasSuffix(okf.Value(string(md), "locator"), "/fulltext") || !strings.Contains(front, "authors:\n  - \"Li, Li\"") {
			t.Errorf("projection's facts = %q, want the article's DOI and authors under a full text's locator", front)
		}
		if body := projectionBody(t, md); !strings.HasPrefix(body, "# ") {
			t.Errorf("projection's body starts %q, want the article's title", body[:min(len(body), 40)])
		}
	}
}

func TestPullLiteratureDoesNotProjectAHashTwiceAndProjectsOneHeldWithout(t *testing.T) {
	s := newLiteratureServices(t)
	s.pull(t)
	texts := s.fullTexts(t)
	projected := s.projectionPath(t, texts[0])
	kept := extractapp.RenderNote(extractapp.Note{Body: "kept\n", Provenance: provenance.Block{Claim: provenance.Derived}})
	if err := os.WriteFile(projected, []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	s.pull(t)
	if got, _ := os.ReadFile(projected); string(got) != kept {
		t.Errorf("projection = %q after a second pass, want the note already there kept", got)
	}

	// A projection in the shape from before notes is not one already there:
	// the ordinary pass rewrites it.
	if err := os.WriteFile(projected, []byte("---\nmarioClaim: derived\n---\n\n# Old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.pull(t)
	if got, _ := os.ReadFile(projected); !strings.HasPrefix(projectionBody(t, got), "# Metagenomic") {
		t.Errorf("an old-shape projection = %q after a pass, want it rewritten as a note", got)
	}

	if err := os.Remove(projected); err != nil {
		t.Fatal(err)
	}
	s.pull(t)
	if _, err := os.Stat(projected); err != nil {
		t.Errorf("a full text held without a projection was not projected: %v", err)
	}
}

func TestPullLiteratureKeepsAFullTextThatWillNotProjectAndSaysSo(t *testing.T) {
	s := newLiteratureServices(t)
	s.fulltext = []byte("<html><body><p>not an article</p></body></html>")
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "literature", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}
	texts := s.fullTexts(t)
	if len(texts) != 3 {
		t.Errorf("full texts held = %d, want all three, projected or not", len(texts))
	}
	if _, err := os.Stat(s.projectionPath(t, texts[0])); !os.IsNotExist(err) {
		t.Errorf("a projection was written for no article: %v", err)
	}
	lines := strings.Split(stderr.String(), "\n")
	if n := len(slices.DeleteFunc(lines, func(l string) bool { return !strings.Contains(l, "not projected") })); n != 3 {
		t.Errorf("stderr carries %d not-projected lines, want one per full text:\n%s", n, stderr.String())
	}
}
