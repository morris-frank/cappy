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

	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/literature"
	"github.com/morris-frank/cappy/internal/intake/adapter/zotero"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// holdForExtraction takes custody of body as artifactstore would for a pass, and
// answers its content hash.
func holdForExtraction(t *testing.T, root string, id string, source intakedomain.Source, kind, mediaType string, association intakedomain.Association, body []byte) string {
	t.Helper()
	stored, err := artifactstore.New(localfs.New(root), nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     intakedomain.IntakeID(id),
		RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Source:       source,
		ArtifactKind: kind,
		MediaType:    mediaType,
		CapturedAt:   time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC),
		Association:  association,
		Body:         bytes.NewReader(body),
	})
	if err != nil {
		t.Fatal(err)
	}
	return stored.Intake.Artifact.ContentHash
}

func writeProjection(t *testing.T, root, hash, markdown string) string {
	t.Helper()
	key, err := artifact.ProjectionKey(hash)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(markdown), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

// `corpus rebuild` converts each page and full-text projection still in a
// shape from before notes again from what custody holds, leaves a note and an
// absent projection alone, and reports any other old shape without rewriting
// it — docling's and the retired Zotero renderer's, whose migration has ended.
func TestExecute_Rebuild_RewritesEveryOldShapeProjectionAsANote(t *testing.T) {
	store := hostedStore(t)
	page, err := os.ReadFile(filepath.Join("..", "..", "testdata", "link", "go-blog-errors-are-values.html"))
	if err != nil {
		t.Fatal(err)
	}
	article, err := os.ReadFile(filepath.Join("..", "..", "testdata", "jats", "fulltext-PMC13533974.xml"))
	if err != nil {
		t.Fatal(err)
	}

	pageHash := holdForExtraction(t, store, "019fda81-83cf-72d1-bd4a-f55b6715f8a1",
		intakedomain.Source{Kind: intakedomain.SourceKindLink, Locator: "https://go.dev/blog/errors-are-values"},
		intakedomain.KindPage, "text/html", intakedomain.Association{SourceURL: "https://go.dev/blog/errors-are-values"}, page)
	pagePath := writeProjection(t, store, pageHash, "# Errors are values\n\nThe old article.\n")

	textHash := holdForExtraction(t, store, "019fda81-83cf-72d1-bd4a-f55b6715f8a2",
		intakedomain.Source{Kind: intakedomain.SourceKindLiterature, Locator: "literature/doi/10.3389/fmicb.2026.1923567/fulltext"},
		literature.KindFullText, "application/xml", intakedomain.Association{SourceURL: "https://doi.org/10.3389/fmicb.2026.1923567"}, article)
	textPath := writeProjection(t, store, textHash, "---\nmarioClaim: derived\nmarioInputs:\n  - \""+textHash+"\"\n---\n\n# Old article\n")

	pdfHash := holdForExtraction(t, store, "019fda81-83cf-72d1-bd4a-f55b6715f8a3",
		intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: "/home/op/paper.pdf"},
		intakedomain.KindFile, "application/pdf", intakedomain.Association{}, []byte("%PDF-1.7 paper"))
	docling := "---\nmarioClaim: derived\nmarioTool: \"cappy-corpus\"\nmarioVersion: \"v0.90.0\"\nmarioModel: \"anthropic/claude-haiku-4.5\"\nmarioPrompt: \"sha256:prompt\"\nmarioInputs:\n  - \"" + pdfHash + "\"\n  - \"sha256:raw\"\n---\n\n# Paper\n\nThe paid cleaning.\n"
	pdfPath := writeProjection(t, store, pdfHash, docling)

	noteHash := holdForExtraction(t, store, "019fda81-83cf-72d1-bd4a-f55b6715f8a4",
		intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: "/home/op/current.pdf"},
		intakedomain.KindFile, "application/pdf", intakedomain.Association{}, []byte("%PDF-1.7 current"))
	current := extractapp.RenderNote(extractapp.Note{Body: "# Current\n", Provenance: provenance.Block{Claim: provenance.Derived}})
	notePath := writeProjection(t, store, noteHash, current)

	zoteroHash := holdForExtraction(t, store, "019fda81-83cf-72d1-bd4a-f55b6715f8a5",
		intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: "/home/op/zotero.pdf"},
		intakedomain.KindFile, "application/pdf", intakedomain.Association{}, []byte("%PDF-1.7 zotero"))
	zotero := "---\ntitle: \"A paper\"\nzotero: \"ABC\"\nextracted: true\n---\n\n# A paper\n"
	zoteroPath := writeProjection(t, store, zoteroHash, zotero)

	unprojected := holdForExtraction(t, store, "019fda81-83cf-72d1-bd4a-f55b6715f8a6",
		intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: "/home/op/none.pdf"},
		intakedomain.KindFile, "application/pdf", intakedomain.Association{}, []byte("%PDF-1.7 none"))

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"corpus", "rebuild", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}
	var result struct {
		Data struct {
			Extractions extractionsOutcome `json:"extractions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("stdout is not one result: %v\n%s", err, stdout.String())
	}
	if got := result.Data.Extractions; got.Rewritten != 2 || len(got.Left) != 2 {
		t.Errorf("extractions = %+v, want two rewritten and docling's and Zotero's left", got)
	}

	pageNote := readFile(t, pagePath)
	if !strings.HasPrefix(projectionBody(t, []byte(pageNote)), "# Errors are values") || okf.Value(pageNote, "sourceUrl") != "https://go.dev/blog/errors-are-values" || okf.Value(pageNote, "sourceKind") != "link" {
		t.Errorf("page projection =\n%s\nwant the page converted again under its facts", pageNote)
	}
	textNote := readFile(t, textPath)
	if !strings.HasPrefix(projectionBody(t, []byte(textNote)), "# Metagenomic") || okf.Value(textNote, "doi") != "10.3389/fmicb.2026.1923567" {
		t.Errorf("full-text projection =\n%s\nwant the article converted again with its DOI", textNote)
	}
	if readFile(t, notePath) != current || readFile(t, pdfPath) != docling || readFile(t, zoteroPath) != zotero {
		t.Error("a note or an old shape nothing regenerates was rewritten")
	}
	if key, _ := artifact.ProjectionKey(unprojected); fileExists(filepath.Join(store, filepath.FromSlash(key))) {
		t.Error("a capture with no projection was given one")
	}

	// A second rebuild finds nothing left to rewrite.
	stdout.Reset()
	if code := execute([]string{"corpus", "rebuild", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("second execute() = %d; stderr = %s", code, stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.Data.Extractions.Rewritten != 0 {
		t.Errorf("second rebuild = %+v, %v; want nothing rewritten", result.Data.Extractions, err)
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// `corpus rebuild` restates each Zotero note under its item's latest
// metadata — a version held beside the capture over the sidecar's own —
// keeping the note's text and provenance, and a second rebuild finds nothing
// to restate.
func TestExecute_Rebuild_RestatesAZoteroNoteUnderItsItemsLatestMetadata(t *testing.T) {
	store := hostedStore(t)
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "zotero", "items.itemKey-8SYZHBBC.json"))
	if err != nil {
		t.Fatal(err)
	}
	var items []struct {
		CSLJSON json.RawMessage `json:"csljson"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatal(err)
	}
	source := intakedomain.Source{Kind: intakedomain.SourceKindZotero, Locator: "zotero/groups/6463098/items/8SYZHBBC"}
	taken := &intakedomain.ZoteroItem{Version: 2159, ItemType: "journalArticle", Notes: []intakedomain.ZoteroNote{{Key: "K3W7QZ2D", HTML: "<p>Reading notes</p>"}}}
	hash := holdForExtraction(t, store, "019fda81-83cf-72d1-bd4a-f55b6715f8c1", source, "attachment", "application/pdf",
		intakedomain.Association{Title: "GTDB release 10", Citation: items[0].CSLJSON, Zotero: taken}, []byte("%PDF-1.7 gtdb"))
	cleaned := provenance.Block{Claim: provenance.Derived, Tool: "cappy-corpus", Model: "anthropic/claude-haiku-4.5", Inputs: []string{hash, "sha256:raw"}}
	path := writeProjection(t, store, hash, extractapp.RenderNote(extractapp.Note{
		Facts: extractapp.Facts{Title: "GTDB release 10"}, Body: "## Results\n\nThe taxonomy grew.\n", Provenance: cleaned,
	}))
	edited := *taken
	edited.Version, edited.Notes = 2172, []intakedomain.ZoteroNote{{Key: "K3W7QZ2D", HTML: "<p>Reading notes, <em>revised</em></p>"}}
	if _, err := zotero.NewRevisions(localfs.New(store)).Keep(context.Background(), intakedomain.Intake{Source: source, Association: intakedomain.Association{Zotero: taken}}, &edited); err != nil {
		t.Fatal(err)
	}

	rebuild := func() extractionsOutcome {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := execute([]string{"corpus", "rebuild", "--json"}, &stdout, &stderr); code != exitOK {
			t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
		}
		var result struct {
			Data struct {
				Extractions extractionsOutcome `json:"extractions"`
			} `json:"data"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("stdout is not one result: %v\n%s", err, stdout.String())
		}
		return result.Data.Extractions
	}
	if got := rebuild(); got.Restated != 1 || got.Rewritten != 0 {
		t.Errorf("extractions = %+v, want the one Zotero note restated", got)
	}
	note := readFile(t, path)
	if okf.Value(note, "itemType") != "journalArticle" || !strings.Contains(note, "notes:\n  - \"Reading notes, *revised*\"\n") || okf.Value(note, "doi") != "10.1093/nar/gkaf1040" {
		t.Errorf("note =\n%s\nwant the item's latest metadata over its citation", note)
	}
	if projectionBody(t, []byte(note)) != "## Results\n\nThe taxonomy grew.\n" || okf.Value(note, "marioModel") != "anthropic/claude-haiku-4.5" {
		t.Errorf("note =\n%s\nwant its text and provenance kept", note)
	}
	if got := rebuild(); got.Restated != 0 {
		t.Errorf("second rebuild = %+v, want nothing restated", got)
	}
}
