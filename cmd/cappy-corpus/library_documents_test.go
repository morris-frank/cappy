package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/feed"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// The library reads what extract keeps under a content hash, and a
// hash with nothing kept, or none a projection can be keyed to, is no projection
// rather than a failure.
func TestExtractionsReadTheProjectionKeptForAHash(t *testing.T) {
	data := objectstoretest.NewMemory()
	hash := "sha256:" + strings.Repeat("ab", 32)
	if err := data.Create(context.Background(), "extractions/sha256-"+strings.Repeat("ab", 32)+".md", strings.NewReader("# Kept")); err != nil {
		t.Fatal(err)
	}
	// A note is read whole, served as extract holds it; an older shape is its text.
	note := extractapp.RenderNote(extractapp.Note{Facts: extractapp.Facts{Title: "Kept"}, Body: "# Noted\n", Provenance: provenance.Block{Claim: provenance.Derived}})
	if err := data.Create(context.Background(), "extractions/sha256-"+strings.Repeat("ef", 32)+".md", strings.NewReader(note)); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		hash: "# Kept", "sha256:" + strings.Repeat("ef", 32): note,
		"sha256:" + strings.Repeat("cd", 32): "", "legacy": "",
	} {
		got, err := extractions{data}.Projection(context.Background(), in)
		if err != nil || got != want {
			t.Errorf("Projection(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// A feed entry captured before its sidecar recorded a summary is shown the
// one its held bytes carry, read and never written back.
func TestADocumentHeldWithoutASummaryReadsItFromItsBytes(t *testing.T) {
	store := localfs.New(t.TempDir())
	raw, err := feed.Entry{GUID: "g1", Title: "Seed news", Summary: "<p>Breeders &amp; <b>rules</b>.</p>"}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := artifactstore.New(store, nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindFeed, Locator: "feeds/seed/g1"},
		ArtifactKind: feed.KindEntry,
		MediaType:    feed.MediaTypeEntry,
		CapturedAt:   time.Date(2026, 8, 4, 10, 0, 0, 0, time.UTC),
		Association:  intakedomain.Association{Title: "Seed news"},
		Body:         bytes.NewReader(raw),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := projectDocuments(context.Background(), store, artifactstore.New(store, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Rows) != 1 || got.Rows[0].Intake.Association.Summary != "Breeders & rules." {
		t.Fatalf("rows = %+v, want the entry's summary from its bytes", got.Rows)
	}
}
