package vault_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/publish/adapter/vault"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

// The two keys a publication identifies its note by. Spelled here rather than
// borrowed from a real publisher: the store reads whichever keys it is handed,
// and a test using the meeting publisher's names would suggest otherwise.
const (
	keyThing  = "testThing"
	keyRender = "testRender"
)

// vocabulary is the fictional publisher's own frontmatter. publish.Territory
// adds the type and the seal, which is why neither appears here.
var vocabulary = []string{"title", keyThing, keyRender}

const (
	prefix   = "notes"
	plain    = prefix + "/A thing.md"
	suffixed = prefix + "/A thing 9999.md"
)

func publication(identities []string, renderHash, body string, names ...string) publish.Publication {
	return publish.Publication{
		Names:       names,
		IdentityKey: keyThing,
		Identities:  identities,
		Note: publish.Note{
			Vocabulary: vocabulary,
			Fields: []okf.Field{
				okf.Text("title", "A thing"),
				okf.Text(keyThing, identities[0]),
				okf.Text(keyRender, renderHash),
			},
			Body: body,
		},
	}
}

func TestPublishWritesTheNote(t *testing.T) {
	dir := t.TempDir()

	result, err := vault.New(localfs.New(dir)).Publish(context.Background(),
		publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}

	if result.Outcome != publish.OutcomePublished {
		t.Fatalf("Outcome = %q, want published", result.Outcome)
	}
	// The first free name, and the path is the store's own spelling of it.
	if want := filepath.Join(dir, filepath.FromSlash(plain)); result.Path != want {
		t.Errorf("Path = %q, want %q", result.Path, want)
	}
	if _, err := os.Stat(result.Path); err != nil {
		t.Errorf("stat published note: %v", err)
	}
}

// The daily refresh re-reads everything it already has. The second run must
// leave the vault untouched — a vault that churns is a vault whose sync client
// churns.
func TestPublishAnUnchangedDocumentWritesNothing(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))
	same := publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed)

	first, err := publisher.Publish(context.Background(), same)
	if err != nil {
		t.Fatalf("first Publish() error = %v, want nil", err)
	}
	before := stat(t, first.Path)

	second, err := publisher.Publish(context.Background(), same)
	if err != nil {
		t.Fatalf("second Publish() error = %v, want nil", err)
	}

	if second.Outcome != publish.OutcomeUnchanged {
		t.Errorf("Outcome = %q, want unchanged", second.Outcome)
	}
	if after := stat(t, first.Path); after != before {
		t.Errorf("the note was rewritten: %v then %v", before, after)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, prefix)); len(entries) != 1 {
		t.Errorf("directory holds %d notes, want 1", len(entries))
	}
}

// An operator writing their own thoughts under cappy's text used to cost them
// every future update of that note: the seal covered the whole file, so one line
// made it permanently stale. It is now outside cappy's region, and cappy updates
// around it.
func TestPublishUpdatesANoteTheOperatorHasWrittenUnder(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))

	first, err := publisher.Publish(context.Background(),
		publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("first Publish() error = %v, want nil", err)
	}
	annotated := readFile(t, first.Path) + "\n> My own note about this.\n"
	if err := os.WriteFile(first.Path, []byte(annotated), 0o644); err != nil {
		t.Fatalf("annotate: %v", err)
	}

	result, err := publisher.Publish(context.Background(),
		publication([]string{"id-one"}, "render-two", "# A thing\n\nOne more thing.\n", plain, suffixed))
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}

	if result.Outcome != publish.OutcomeUpdated {
		t.Errorf("Outcome = %q, want updated", result.Outcome)
	}
	note := readFile(t, first.Path)
	if !strings.Contains(note, "> My own note about this.") {
		t.Errorf("the operator's annotation was dropped:\n%s", note)
	}
	if !strings.Contains(note, "One more thing.") {
		t.Errorf("the new body was not published:\n%s", note)
	}
}

// The safety the fence must not cost. Inside cappy's own region an edit is still
// something cappy refuses to destroy, so the note is reported and left alone.
func TestPublishReportsANoteEditedInsideCappysRegion(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))

	first, err := publisher.Publish(context.Background(),
		publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("first Publish() error = %v, want nil", err)
	}
	edited := strings.Replace(readFile(t, first.Path), "# A thing", "# Something else", 1)
	if err := os.WriteFile(first.Path, []byte(edited), 0o644); err != nil {
		t.Fatalf("edit: %v", err)
	}

	// The same document: an unchanged hash must not read an edit as unchanged.
	result, err := publisher.Publish(context.Background(),
		publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}
	if result.Outcome != publish.OutcomeStale {
		t.Errorf("Outcome = %q, want stale", result.Outcome)
	}
	if readFile(t, first.Path) != edited {
		t.Error("an edit inside cappy's own region was overwritten")
	}
}

// A renderer change says something new about a document that did not change.
// Comparing the document's hash left every note on the old template forever;
// comparing the territory cappy would write rewrites it once, then settles.
func TestPublishRerendersANoteWhoseTemplateChanged(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))

	first, err := publisher.Publish(context.Background(),
		publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("first Publish() error = %v, want nil", err)
	}

	retemplated := publication([]string{"id-one"}, "render-one", "## A thing, restyled\n", plain, suffixed)
	result, err := publisher.Publish(context.Background(), retemplated)
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}
	if result.Outcome != publish.OutcomeUpdated {
		t.Errorf("Outcome = %q, want updated", result.Outcome)
	}
	if want := publish.Render(retemplated.Note); readFile(t, first.Path) != want {
		t.Errorf("the territory was not rewritten:\n%s\nwant:\n%s", readFile(t, first.Path), want)
	}

	before := stat(t, first.Path)
	again, err := publisher.Publish(context.Background(), retemplated)
	if err != nil {
		t.Fatalf("second Publish() error = %v, want nil", err)
	}
	if again.Outcome != publish.OutcomeUnchanged {
		t.Errorf("second Outcome = %q, want unchanged", again.Outcome)
	}
	if after := stat(t, first.Path); after != before {
		t.Errorf("the note was rewritten: %v then %v", before, after)
	}
}

// Obsidian's properties panel is where an operator adds tags, so the frontmatter
// is as much theirs as the body is — but only the keys cappy does not write. A
// key outside the publisher's vocabulary is preserved through republication,
// which is what makes an opt-in key like reviewed possible on a note cappy
// keeps up to date.
func TestPublishKeepsAFrontmatterKeyCappyDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))

	first, err := publisher.Publish(context.Background(),
		publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("first Publish() error = %v, want nil", err)
	}
	tagged := strings.Replace(readFile(t, first.Path), "---\n", "---\ntags:\n  - \"soil\"\n", 1)
	if err := os.WriteFile(first.Path, []byte(tagged), 0o644); err != nil {
		t.Fatalf("tag: %v", err)
	}

	result, err := publisher.Publish(context.Background(),
		publication([]string{"id-one"}, "render-two", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}
	if result.Outcome != publish.OutcomeUpdated {
		t.Errorf("Outcome = %q, want updated", result.Outcome)
	}
	note := readFile(t, first.Path)
	if !strings.Contains(note, "tags:\n  - \"soil\"\n") {
		t.Errorf("the operator's tag was dropped:\n%s", note)
	}
}

// A cappy key edited by hand is cappy's own territory, so it is reported rather
// than quietly corrected on the next run.
func TestPublishReportsANoteWhoseCappyFrontmatterWasEdited(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))

	first, err := publisher.Publish(context.Background(),
		publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("first Publish() error = %v, want nil", err)
	}
	edited := strings.Replace(readFile(t, first.Path), `title: "A thing"`, `title: "Another thing"`, 1)
	if err := os.WriteFile(first.Path, []byte(edited), 0o644); err != nil {
		t.Fatalf("edit: %v", err)
	}

	// The same document: an unchanged hash must not read an edit as unchanged.
	result, err := publisher.Publish(context.Background(),
		publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}
	if result.Outcome != publish.OutcomeStale {
		t.Errorf("Outcome = %q, want stale", result.Outcome)
	}
	if readFile(t, first.Path) != edited {
		t.Error("an edited cappy key was overwritten")
	}
}

// Two things can want the same name. The second must not be dropped, and must
// take the same alternate name on every run.
func TestPublishGivesASecondThingItsOwnName(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))

	first, err := publisher.Publish(context.Background(),
		publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("first Publish() error = %v, want nil", err)
	}
	other := publication([]string{"id-two"}, "render-two", "# A different thing\n", plain, suffixed)

	second, err := publisher.Publish(context.Background(), other)
	if err != nil {
		t.Fatalf("second Publish() error = %v, want nil", err)
	}
	if second.Outcome != publish.OutcomePublished {
		t.Fatalf("Outcome = %q, want published", second.Outcome)
	}
	if second.Path == first.Path {
		t.Fatal("the second thing took the first's name")
	}

	// Deterministic: the alternate name depends on the publication, not on what
	// else happened to be in the directory first.
	again, err := vault.New(localfs.New(dir)).Publish(context.Background(), other)
	if err != nil {
		t.Fatalf("re-publish: %v", err)
	}
	if again.Path != second.Path || again.Outcome != publish.OutcomeUnchanged {
		t.Errorf("re-publish gave %q (%s), want %q unchanged", again.Path, again.Outcome, second.Path)
	}
}

// A file cappy did not write is never touched, whatever its name.
func TestPublishLeavesAForeignFileAlone(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, prefix), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	for _, name := range []string{plain, suffixed} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.WriteFile(path, []byte("a note somebody else wrote\n"), 0o644); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	result, err := vault.New(localfs.New(dir)).Publish(context.Background(),
		publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}

	if result.Outcome != publish.OutcomeForeign {
		t.Errorf("Outcome = %q, want foreign", result.Outcome)
	}
	for _, name := range []string{plain, suffixed} {
		if readFile(t, filepath.Join(dir, filepath.FromSlash(name))) != "a note somebody else wrote\n" {
			t.Errorf("%s was modified", name)
		}
	}
}

// racingStore lets somebody else's file land on a name between the
// inspection, which found it free, and the create.
type racingStore struct {
	objectstore.Store
	dir string
}

func (s racingStore) Create(ctx context.Context, key string, body io.Reader) error {
	if err := os.WriteFile(filepath.Join(s.dir, filepath.FromSlash(key)), []byte("a note somebody else wrote\n"), 0o644); err != nil {
		return err
	}
	return s.Store.Create(ctx, key, body)
}

// A name taken between the inspection and the write is reported as foreign,
// and whatever arrived there is left alone.
func TestPublishReportsANameClaimedBeforeTheCreate(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, prefix), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	result, err := vault.New(racingStore{Store: localfs.New(dir), dir: dir}).Publish(context.Background(),
		publication([]string{"id-one"}, "render-one", "# A thing\n", plain, suffixed))
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}

	path := filepath.Join(dir, filepath.FromSlash(plain))
	if result.Outcome != publish.OutcomeForeign || result.Path != path {
		t.Errorf("result = %s at %q, want foreign at %q", result.Outcome, result.Path, path)
	}
	if readFile(t, path) != "a note somebody else wrote\n" {
		t.Errorf("%s was modified", plain)
	}
}

// The interaction that broke the vault once, in the terms the store owns it in.
//
// A thing's identity set grows — a meeting is assembled from a recording alone
// and then, on a later run, from the recording and the transcript that arrived
// after it, and the transcript sorts first and becomes the primary token. If
// recognition read only the primary token, cappy would read its own note as
// somebody else's and the vault would end up holding two notes for one thing,
// with the natural name on the emptier of them.
func TestPublishRecognisesItsOwnNoteWhenTheIdentitySetGrows(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))

	published, err := publisher.Publish(context.Background(),
		publication([]string{"id-recording"}, "render-one", "# A thing\n\nNothing said yet.\n", plain, suffixed))
	if err != nil {
		t.Fatalf("first Publish() error = %v, want nil", err)
	}
	if published.Outcome != publish.OutcomePublished {
		t.Fatalf("Outcome = %q, want published", published.Outcome)
	}

	// The new primary token first, exactly as a transcript joining puts it.
	grown, err := publisher.Publish(context.Background(),
		publication([]string{"id-transcript", "id-recording"}, "render-two", "# A thing\n\nHeld over from last week.\n", plain, suffixed))
	if err != nil {
		t.Fatalf("second Publish() error = %v, want nil", err)
	}
	if grown.Outcome != publish.OutcomeUpdated {
		t.Errorf("Outcome = %q, want updated: the note is cappy's own and untouched", grown.Outcome)
	}
	if grown.Path != published.Path {
		t.Errorf("Path = %q, want the note it already wrote at %q", grown.Path, published.Path)
	}
	if note := readFile(t, grown.Path); !strings.Contains(note, "Held over from last week.") {
		t.Errorf("the new body did not reach the note:\n%s", note)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, prefix)); len(entries) != 1 {
		t.Errorf("the vault holds %d notes for one thing, want 1", len(entries))
	}
}

// A meeting that absorbed another carries both identities, and each once had a
// note of its own. Publishing keeps the one it writes to and removes the
// other, which is a projection nobody wrote into: cappy's render and nothing
// else.
func TestPublishRemovesASupersededNoteCarryingTheSameIdentity(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))
	ctx := context.Background()

	if _, err := publisher.Publish(ctx, publication([]string{"id-one"}, "render-one", "# One\n", plain)); err != nil {
		t.Fatalf("publish the first thing: %v", err)
	}
	if _, err := publisher.Publish(ctx, publication([]string{"id-two"}, "render-two", "# Two\n", suffixed)); err != nil {
		t.Fatalf("publish the second thing: %v", err)
	}
	other := filepath.Join(dir, filepath.FromSlash(suffixed))

	result, err := publisher.Publish(ctx,
		publication([]string{"id-one", "id-two"}, "render-both", "# Both\n", plain, suffixed))
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}

	if result.Outcome != publish.OutcomeUpdated {
		t.Errorf("Outcome = %q, want updated", result.Outcome)
	}
	if want := filepath.Join(dir, filepath.FromSlash(plain)); result.Path != want {
		t.Errorf("Path = %q, want %q", result.Path, want)
	}
	if !strings.Contains(readFile(t, result.Path), "# Both") {
		t.Errorf("the kept note was not updated:\n%s", readFile(t, result.Path))
	}
	if len(result.Duplicates) != 0 {
		t.Errorf("Duplicates = %v, want none: the superseded note is removed", result.Duplicates)
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Errorf("the superseded note is still there: %v", err)
	}
}

// A superseded note somebody wrote into, anywhere in it, holds words that are
// not cappy's: it is reported and left as it is.
func TestPublishKeepsASupersededNoteSomebodyWroteInto(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))
	ctx := context.Background()

	if _, err := publisher.Publish(ctx, publication([]string{"id-one"}, "render-one", "# One\n", plain)); err != nil {
		t.Fatalf("publish the first thing: %v", err)
	}
	if _, err := publisher.Publish(ctx, publication([]string{"id-two"}, "render-two", "# Two\n", suffixed)); err != nil {
		t.Fatalf("publish the second thing: %v", err)
	}
	other := filepath.Join(dir, filepath.FromSlash(suffixed))
	written := readFile(t, other) + "\nThe operator's line.\n"
	if err := os.WriteFile(other, []byte(written), 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := publisher.Publish(ctx,
		publication([]string{"id-one", "id-two"}, "render-both", "# Both\n", plain, suffixed))
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}
	if len(result.Duplicates) != 1 ||
		result.Duplicates[0].Outcome != publish.OutcomeDuplicate || result.Duplicates[0].Path != other {
		t.Errorf("Duplicates = %v, want one duplicate at %s", result.Duplicates, other)
	}
	if after := readFile(t, other); after != written {
		t.Errorf("the duplicate was rewritten:\n%s", after)
	}
}

// A publication with nowhere to go is a caller defect, not an outcome: reporting
// it as foreign would name a file that does not exist.
func TestPublishRefusesAPublicationWithNoNames(t *testing.T) {
	nameless := publication([]string{"id-one"}, "render-one", "# A thing\n")

	if _, err := vault.New(localfs.New(t.TempDir())).Publish(context.Background(), nameless); err == nil {
		t.Error("Publish() error = nil, want an error for a publication with no candidate names")
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func stat(t *testing.T, path string) [2]int64 {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return [2]int64{info.Size(), info.ModTime().UnixNano()}
}

// A note another assembly of this thing wrote records an identity this
// publication does not have, and a render the publication claims. It is
// adopted: updated in place under its own name, with the operator's text
// around cappy's block kept and no second note written.
func TestPublishAdoptsAClaimedNoteInPlace(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))
	if _, err := publisher.Publish(context.Background(),
		publication([]string{"id-elsewhere"}, "render-elsewhere", "# A thing\n", plain)); err != nil {
		t.Fatal(err)
	}
	notePath := filepath.Join(dir, filepath.FromSlash(plain))
	written := readFile(t, notePath) + "\nThe operator's line.\n"
	if err := os.WriteFile(notePath, []byte(written), 0o600); err != nil {
		t.Fatal(err)
	}

	claiming := publication([]string{"id-here"}, "render-here", "# A thing, with words\n", plain, suffixed)
	claiming.ClaimKey, claiming.Claims = keyRender, []string{"render-elsewhere", "render-here"}
	result, err := publisher.Publish(context.Background(), claiming)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != publish.OutcomeUpdated || result.Path != notePath {
		t.Fatalf("result = %+v, want updated at %s", result, notePath)
	}
	note := readFile(t, notePath)
	if okf.Value(note, keyThing) != "id-here" || !strings.HasSuffix(note, "\nThe operator's line.\n") {
		t.Errorf("note was not adopted with the operator's text intact:\n%s", note)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(suffixed))); !os.IsNotExist(err) {
		t.Errorf("a second note was written beside the adopted one: %v", err)
	}
}

// The claim is the value, never the name: a note under a name the publication
// cannot spell is looked at because it sits beside the first candidate, and
// adopted only because its render is claimed. One beside it that is not
// claimed is neither adopted nor reported.
func TestPublishAdoptsAClaimedSiblingAndIgnoresAnUnclaimedOne(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))
	sibling := prefix + "/A thing 1234.md"
	stranger := prefix + "/A thing 5678.md"
	for _, seed := range []publish.Publication{
		publication([]string{"id-plain"}, "render-plain", "# Another thing\n", plain),
		publication([]string{"id-sibling"}, "render-sibling", "# A thing\n", sibling),
		publication([]string{"id-stranger"}, "render-stranger", "# A stranger\n", stranger),
	} {
		if _, err := publisher.Publish(context.Background(), seed); err != nil {
			t.Fatal(err)
		}
	}
	strangerBefore := readFile(t, filepath.Join(dir, filepath.FromSlash(stranger)))

	claiming := publication([]string{"id-here"}, "render-here", "# A thing\n", plain, suffixed)
	claiming.ClaimKey, claiming.Claims = keyRender, []string{"render-sibling"}
	result, err := publisher.Publish(context.Background(), claiming)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, filepath.FromSlash(sibling)); result.Outcome != publish.OutcomeUpdated || result.Path != want {
		t.Fatalf("result = %+v, want updated at %s", result, want)
	}
	if got := readFile(t, filepath.Join(dir, filepath.FromSlash(stranger))); got != strangerBefore {
		t.Errorf("an unclaimed sibling was rewritten:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(suffixed))); !os.IsNotExist(err) {
		t.Errorf("a second note was written beside the adopted one: %v", err)
	}
}

// A note carrying no value under the claim key is claimed by nobody, or every
// publication would own every note that lacks the key.
func TestPublishNeverClaimsAnEmptyValue(t *testing.T) {
	dir := t.TempDir()
	publisher := vault.New(localfs.New(dir))
	if _, err := publisher.Publish(context.Background(),
		publication([]string{"id-elsewhere"}, "", "# A thing\n", plain)); err != nil {
		t.Fatal(err)
	}

	claiming := publication([]string{"id-here"}, "render-here", "# A thing\n", plain, suffixed)
	claiming.ClaimKey, claiming.Claims = keyRender, []string{""}
	result, err := publisher.Publish(context.Background(), claiming)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, filepath.FromSlash(suffixed)); result.Outcome != publish.OutcomePublished || result.Path != want {
		t.Fatalf("result = %+v, want published at %s", result, want)
	}
}

// strippedNote is an invented note in the shape of a real one the operator
// stripped by hand in vault commit 4ba7ab0 — the trailing hard-break spaces
// after each speaker line, which the renderer has since stopped writing —
// trimmed to a few sections and turns. Its seal is stale, so it does not match.
const strippedNote = "../../../../testdata/publish/stripped-note.md"

// strippedPublication is what publish renders for that note today: the same
// fields and exactly the body the operator left inside the fence.
func strippedPublication(t *testing.T, note string) publish.Publication {
	t.Helper()
	_, rest, _ := strings.Cut(note, okf.BeginFence+"\n")
	body, _, ok := strings.Cut(rest, okf.EndFence)
	if !ok {
		t.Fatal("fixture has no cappy region")
	}
	identity := "sha256:b9e6975dadea87bec43925b2d35d2bf1b22c5fe69a3714fb5f76f700449c5e52"
	return publish.Publication{
		Names:       []string{"meetings/2026-03-31 Plot Layout, Sampling Plan, and Timeline.md"},
		IdentityKey: "marioMeeting",
		Identities:  []string{identity},
		Note: publish.Note{
			Vocabulary: []string{"date", "title", "dateSource", "datePrecision", "sources", "speakers", "marioMeeting", "marioRender"},
			Fields: []okf.Field{
				okf.Verbatim("date", "2026-03-31"),
				okf.Text("title", "2026-03-31 Plot Layout, Sampling Plan, and Timeline"),
				okf.Text("dateSource", "source-provided"),
				okf.Text("datePrecision", "date"),
				okf.List("sources", []string{"teams"}),
				okf.List("speakers", []string{"Ada", "Ben"}),
				okf.Text("marioMeeting", identity),
				okf.Text("marioRender", "sha256:55028c42d5fc7ea4acd20ef63d924b066ea78a092867abe3e41203d32e9cae79"),
			},
			Body: body,
		},
	}
}

func placeStripped(t *testing.T, dir, note string) string {
	t.Helper()
	path := filepath.Join(dir, "meetings", "2026-03-31 Plot Layout, Sampling Plan, and Timeline.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(note), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// withoutSealLine drops the marioNote line, so two notes can be compared on
// every byte but the seal.
func withoutSealLine(note string) string {
	var kept []string
	for _, line := range strings.SplitAfter(note, "\n") {
		if !strings.HasPrefix(line, publish.IntegrityKey+": ") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "")
}

// A note whose territory is byte for byte what publish would render holds no
// operator text cappy could overwrite, however its seal came to disagree, so
// it is resealed in place and then settles.
func TestPublishResealsANoteWhoseTerritoryEqualsTheRender(t *testing.T) {
	note := readFile(t, strippedNote)
	if publish.Intact(note, strippedPublication(t, note).Note.Vocabulary) {
		t.Fatal("fixture's seal matches; it must be the one written before the strip")
	}
	dir := t.TempDir()
	path := placeStripped(t, dir, note)
	publisher := vault.New(localfs.New(dir))

	result, err := publisher.Publish(context.Background(), strippedPublication(t, note))
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}
	if result.Outcome != publish.OutcomeResealed {
		t.Fatalf("Outcome = %q, want resealed", result.Outcome)
	}
	resealed := readFile(t, path)
	if withoutSealLine(resealed) != withoutSealLine(note) {
		t.Errorf("resealing changed a byte other than the seal:\n%s", resealed)
	}
	if okf.Value(resealed, publish.IntegrityKey) == okf.Value(note, publish.IntegrityKey) {
		t.Error("the seal was not rewritten")
	}

	again, err := publisher.Publish(context.Background(), strippedPublication(t, note))
	if err != nil {
		t.Fatalf("second Publish() error = %v, want nil", err)
	}
	if again.Outcome != publish.OutcomeUnchanged {
		t.Errorf("second Outcome = %q, want unchanged", again.Outcome)
	}
}

// The same note with one word changed inside the fence differs from the
// render, so it is somebody's text and stays stale, untouched.
func TestPublishLeavesAnEditedNoteWhoseTerritoryDiffersFromTheRender(t *testing.T) {
	original := readFile(t, strippedNote)
	publication := strippedPublication(t, original)
	edited := strings.Replace(original, "Yeah, yeah.", "Yeah, yeah — agreed.", 1)
	dir := t.TempDir()
	path := placeStripped(t, dir, edited)

	result, err := vault.New(localfs.New(dir)).Publish(context.Background(), publication)
	if err != nil {
		t.Fatalf("Publish() error = %v, want nil", err)
	}
	if result.Outcome != publish.OutcomeStale {
		t.Errorf("Outcome = %q, want stale", result.Outcome)
	}
	if readFile(t, path) != edited {
		t.Error("a note whose territory differs from the render was rewritten")
	}
}
