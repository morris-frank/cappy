package app_test

import (
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	app "github.com/morris-frank/cappy/internal/publish/app"
)

func note() app.Note {
	return app.Note{
		Type:       app.TypeTranscript,
		Vocabulary: []string{"resource"},
		Fields:     []okf.Field{okf.Text("resource", "./call.wav")},
		Body:       "# Transcript\n\nWords.\n",
	}
}

func TestEveryNoteIsTyped(t *testing.T) {
	rendered := app.Render(note())
	if got := okf.Value(rendered, app.TypeKey); got != string(app.TypeTranscript) {
		t.Errorf("rendered note has type %q, want %q", got, app.TypeTranscript)
	}

	// A publisher with no opinion still writes a typed note, because an untyped
	// note is one the vault's index cannot place.
	untyped := note()
	untyped.Type = ""
	if got := okf.Value(app.Render(untyped), app.TypeKey); got != string(app.TypeNote) {
		t.Errorf("a note with no type rendered as %q, want the default %q", got, app.TypeNote)
	}
}

// The type line is cappy's, not the operator's. If Territory omitted it, okf
// would preserve last run's own line as foreign frontmatter and the renderer
// would write a second one beside it — a duplicated key cappy never converges
// on. This is the failure the shared vocabulary exists to prevent, and it is
// invisible until a note has been published twice.
func TestRepublishingDoesNotDuplicateThePublishKeys(t *testing.T) {
	first := app.Render(note())

	second, err := app.Update(first, note())
	if err != nil {
		t.Fatalf("Update() = %v", err)
	}

	for _, key := range []string{app.TypeKey, app.IntegrityKey} {
		if got := strings.Count(second, "\n"+key+":"); got != 1 {
			t.Errorf("republished note carries %d %q lines, want 1:\n%s", got, key, second)
		}
	}
}

// The other half: a key that is nobody's business but the operator's survives
// republication, which is what makes a mario-published note safe to write in.
func TestRepublishingKeepsTheOperatorsOwnFrontmatter(t *testing.T) {
	first := app.Render(note())
	opted := strings.Replace(first, "---\n"+app.TypeKey, "---\nreviewed: true\n"+app.TypeKey, 1)

	second, err := app.Update(opted, note())
	if err != nil {
		t.Fatalf("Update() = %v", err)
	}
	if okf.Value(second, "reviewed") != "true" {
		t.Errorf("republishing dropped the operator's own key:\n%s", second)
	}
}

// The vault already holds notes cappy published before it wrote a type at all.
// Adding a key to cappy's territory must not make those unrecognisable: a note
// cappy can no longer prove it wrote is one it will never update again, and
// there is no way back from that except by hand, per file. So the seal is
// measured over the keys the note actually carries, and a note from before the
// type existed is still cappy's — it simply gains one on its next publication.
func TestANoteSealedBeforeTheTypeKeyExistedIsStillCappys(t *testing.T) {
	before := okf.Render(okf.Document{
		Vocabulary: []string{"resource", app.IntegrityKey},
		Integrity:  app.IntegrityKey,
		Fields:     []okf.Field{okf.Text("resource", "./call.wav")},
		Body:       "# Transcript\n\nWords.\n",
	})
	if strings.Contains(before, "\n"+app.TypeKey+":") {
		t.Fatal("the fixture already carries a type; it is meant to predate the key")
	}

	if !app.Intact(before, []string{"resource"}) {
		t.Fatalf("a note cappy published before the type key existed is no longer recognised:\n%s", before)
	}

	after, err := app.Update(before, note())
	if err != nil {
		t.Fatalf("Update() = %v", err)
	}
	if okf.Value(after, app.TypeKey) != string(app.TypeTranscript) {
		t.Errorf("republishing did not give the note a type:\n%s", after)
	}
}

func TestIntactRecognisesCappysOwnOutput(t *testing.T) {
	rendered := app.Render(note())
	if !app.Intact(rendered, note().Vocabulary) {
		t.Error("Intact() rejected a note cappy had just rendered")
	}

	edited := strings.Replace(rendered, "Words.", "Different words.", 1)
	if app.Intact(edited, note().Vocabulary) {
		t.Error("Intact() accepted a note whose cappy region had been edited")
	}
}

// Every note says what kind of claim it is, under keys that are cappy's in
// every note, so republishing one replaces its block rather than keeping last
// run's as the operator's.
func TestEveryNoteCarriesItsProvenance(t *testing.T) {
	carried := note()
	carried.Provenance = provenance.Block{Claim: provenance.Derived, Inputs: []string{"sha256:audio"}}
	rendered := app.Render(carried)
	if got := okf.Value(rendered, "marioClaim"); got != "derived" {
		t.Errorf("marioClaim = %q, want derived:\n%s", got, rendered)
	}
	carried.Provenance.Inputs = []string{"sha256:other"}
	updated, err := app.Update(rendered, carried)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(updated, "marioInputs:") != 1 || strings.Contains(updated, "sha256:audio") {
		t.Errorf("republished note kept last run's provenance:\n%s", updated)
	}
	if !app.Intact(updated, carried.Vocabulary) {
		t.Errorf("republished note is not intact:\n%s", updated)
	}
}

// A note Render wrote reopens as the Note that renders it again byte for byte,
// its type, fields and provenance included, so a note sealed in one place is
// republished in another without a second renderer guessing at it.
func TestReopenIsTheNoteThatRendersItAgain(t *testing.T) {
	written := note()
	written.Provenance = provenance.Block{Claim: provenance.Derived, Inputs: []string{"sha256:abc"}}
	rendered := app.Render(written)

	reopened, ok := app.Reopen(rendered, written.Vocabulary)
	if !ok {
		t.Fatalf("Reopen() refused a note Render just wrote:\n%s", rendered)
	}
	if reopened.Type != app.TypeTranscript {
		t.Errorf("reopened type = %q, want %q", reopened.Type, app.TypeTranscript)
	}
	if again := app.Render(reopened); again != rendered {
		t.Errorf("the reopened note renders differently:\n%s\nwant:\n%s", again, rendered)
	}
	if _, ok := app.Reopen(rendered, nil); ok {
		t.Error("Reopen() accepted a note whose keys the vocabulary does not name")
	}
}

// A note rendered elsewhere merges into the vault's copy as Update would:
// the operator's frontmatter and words outside the fence kept, cappy's
// territory replaced; one whose territory somebody edited is not merged.
func TestMergeKeepsTheOperatorsOwnAroundARenderedNote(t *testing.T) {
	older, newer := note(), note()
	newer.Body = "# Transcript\n\nNewer words.\n"
	rendered := app.Render(newer)
	existing := strings.Replace(app.Render(older), "---\n", "---\nmine: kept\n", 1) + "\nMy own line.\n"

	merged, ok := app.Merge(existing, rendered)
	if !ok || !strings.Contains(merged, "Newer words.") || !strings.Contains(merged, "mine: kept") ||
		!strings.Contains(merged, "My own line.") || !app.Intact(merged, older.Vocabulary) {
		t.Fatalf("merged %v:\n%s", ok, merged)
	}
	if _, ok := app.Merge(strings.Replace(existing, "Words.", "Their words.", 1), rendered); ok {
		t.Fatal("a note edited inside its fence was merged")
	}
	if _, ok := app.Merge("just somebody's note\n", rendered); ok {
		t.Fatal("a note cappy never wrote was merged")
	}
}
