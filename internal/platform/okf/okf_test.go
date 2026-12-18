package okf_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/okf"
)

const integrity = "marioNote"

// vocabulary is deliberately wider than any one document's fields: seriesKey is
// cappy's whether or not this note carries one, which is the distinction the
// package exists to get right.
var vocabulary = []string{"date", "title", "sources", "seriesKey", integrity}

func document() okf.Document {
	return okf.Document{
		Vocabulary: vocabulary,
		Integrity:  integrity,
		Fields: []okf.Field{
			okf.Verbatim("date", "2026-08-04"),
			okf.Text("title", "Soil trial interpretation"),
			okf.List("sources", []string{"teams"}),
		},
		Body: "# Soil trial interpretation\n\nThe lower block responded.\n",
	}
}

func TestRenderFencesCappysBodyAndSealsIt(t *testing.T) {
	note := okf.Render(document())

	if !strings.Contains(note, okf.BeginFence) || !strings.Contains(note, okf.EndFence) {
		t.Fatalf("Render() produced no fence:\n%s", note)
	}
	if !okf.Intact(note, vocabulary, integrity) {
		t.Errorf("Intact() = false for a note Render just sealed:\n%s", note)
	}
	if got := okf.Value(note, "title"); got != "Soil trial interpretation" {
		t.Errorf("Value(title) = %q, want the title", got)
	}
	if got := okf.Value(note, "absent"); got != "" {
		t.Errorf("Value(absent) = %q, want empty", got)
	}
}

func TestRegionIsTheFencedBodyAndNothingElse(t *testing.T) {
	note := okf.Render(document()) + "\nThe operator's own line.\n"
	region, fenced := okf.Region(note)
	if !fenced || region != document().Body {
		t.Errorf("Region() = %q, %v; want the body Render fenced", region, fenced)
	}
	if region, fenced := okf.Region("---\ntitle: x\n---\nno fence\n"); fenced || region != "" {
		t.Errorf("Region(unfenced) = %q, %v; want nothing", region, fenced)
	}
}

// A date written unquoted is the reason Verbatim exists: quoted, Obsidian's
// Dataview reads it as a string and every date-sorted view stops working.
func TestRenderWritesADateUnquotedAndATitleQuoted(t *testing.T) {
	note := okf.Render(document())

	if !strings.Contains(note, "date: 2026-08-04\n") {
		t.Errorf("date was not written verbatim:\n%s", note)
	}
	if !strings.Contains(note, `title: "Soil trial interpretation"`) {
		t.Errorf("title was not quoted:\n%s", note)
	}
	if !strings.Contains(note, "sources:\n  - \"teams\"\n") {
		t.Errorf("list was not written as a sequence:\n%s", note)
	}
}

func TestRenderEscapesALineBreakInAValue(t *testing.T) {
	doc := document()
	doc.Fields = []okf.Field{okf.Text("title", "Standup\ndate: 1999-01-01")}

	note := okf.Render(doc)

	if strings.Contains(note, "\ndate: 1999-01-01") {
		t.Errorf("a line break in a value escaped its own field:\n%s", note)
	}
	if !strings.Contains(note, `title: "Standup\ndate: 1999-01-01"`) {
		t.Errorf("the value was not escaped:\n%s", note)
	}
}

// The reason the fence exists. Before it, a single line of the operator's own
// made a note permanently unupdatable.
func TestWritingAfterTheFenceKeepsTheNoteUpdatable(t *testing.T) {
	note := okf.Render(document())
	annotated := note + "\n> My own note about this meeting.\n"

	if !okf.Intact(annotated, vocabulary, integrity) {
		t.Fatal("Intact() = false after writing outside cappy's region")
	}

	revised := document()
	revised.Body = "# Soil trial interpretation\n\nThe lower block responded.\n\nOne more thing.\n"
	updated, err := okf.Update(annotated, revised)
	if err != nil {
		t.Fatalf("Update() error = %v, want nil", err)
	}

	if !strings.Contains(updated, "> My own note about this meeting.") {
		t.Errorf("the operator's writing was dropped:\n%s", updated)
	}
	if !strings.Contains(updated, "One more thing.") {
		t.Errorf("mario's own revision was not written:\n%s", updated)
	}
	if !okf.Intact(updated, vocabulary, integrity) {
		t.Error("the updated note is not sealed")
	}
}

func TestWritingBeforeTheFenceIsKept(t *testing.T) {
	note := okf.Render(document())
	prefixed := strings.Replace(note, okf.BeginFence, "> Read this first.\n\n"+okf.BeginFence, 1)

	if !okf.Intact(prefixed, vocabulary, integrity) {
		t.Fatal("Intact() = false after writing above cappy's region")
	}

	updated, err := okf.Update(prefixed, document())
	if err != nil {
		t.Fatalf("Update() error = %v, want nil", err)
	}
	if !strings.Contains(updated, "> Read this first.") {
		t.Errorf("writing above the fence was dropped:\n%s", updated)
	}
}

// The precondition the workplan names: a note cappy republishes can carry an
// opt-in key cappy did not write, because a plugin writes into notes cappy
// also writes into.
func TestAForeignFrontmatterKeyIsKeptAndDoesNotBreakTheSeal(t *testing.T) {
	note := okf.Render(document())
	opted := strings.Replace(note, "---\n", "---\nreviewed: true\ntags:\n  - \"soil\"\n", 1)

	if !okf.Intact(opted, vocabulary, integrity) {
		t.Fatalf("a key outside the vocabulary broke the seal:\n%s", opted)
	}

	updated, err := okf.Update(opted, document())
	if err != nil {
		t.Fatalf("Update() error = %v, want nil", err)
	}
	if !strings.Contains(updated, "reviewed: true") {
		t.Errorf("the opt-in key was dropped:\n%s", updated)
	}
	if !strings.Contains(updated, "tags:\n  - \"soil\"\n") {
		t.Errorf("a foreign list lost its values:\n%s", updated)
	}
	if !okf.Intact(updated, vocabulary, integrity) {
		t.Error("the updated note is not sealed")
	}
}

// The safety property the fence must not cost. Inside cappy's region, an edit
// is still something cappy refuses to destroy.
func TestAnEditInsideTheFenceBreaksTheSeal(t *testing.T) {
	note := okf.Render(document())
	edited := strings.Replace(note, "The lower block responded.", "The lower block did not respond.", 1)

	if okf.Intact(edited, vocabulary, integrity) {
		t.Errorf("Intact() = true after an edit inside cappy's own region:\n%s", edited)
	}
}

func TestAnEditToACappyFrontmatterValueBreaksTheSeal(t *testing.T) {
	note := okf.Render(document())
	edited := strings.Replace(note, "Soil trial interpretation\"", "Something else entirely\"", 1)

	if okf.Intact(edited, vocabulary, integrity) {
		t.Errorf("Intact() = true after an edit to a key cappy owns:\n%s", edited)
	}
}

// A key cappy writes only sometimes is still cappy's when it is absent. If the
// seal were measured against the fields a document happens to carry, a meeting
// that lost its seriesKey would read as edited and never be updated again.
func TestAFieldCappyStoppedWritingDoesNotBreakTheSeal(t *testing.T) {
	withSeries := document()
	withSeries.Fields = append(withSeries.Fields, okf.Text("seriesKey", "trial-review"))
	note := okf.Render(withSeries)

	if !okf.Intact(note, vocabulary, integrity) {
		t.Fatal("Intact() = false for a freshly rendered note")
	}

	updated, err := okf.Update(note, document())
	if err != nil {
		t.Fatalf("Update() error = %v, want nil", err)
	}
	if strings.Contains(updated, "seriesKey") {
		t.Errorf("a key cappy stopped writing survived as if it were foreign:\n%s", updated)
	}
}

// Republishing an unchanged meeting must produce an unchanged file — the note is
// named for the meeting and read by a human, and a file that churns every run
// is one no vault sync can leave alone.
func TestUpdateIsIdempotent(t *testing.T) {
	note := okf.Render(document())

	once, err := okf.Update(note, document())
	if err != nil {
		t.Fatalf("Update() error = %v, want nil", err)
	}
	if once != note {
		t.Errorf("Update() changed an unchanged note:\n--- got ---\n%s\n--- want ---\n%s", once, note)
	}

	twice, err := okf.Update(once, document())
	if err != nil {
		t.Fatalf("second Update() error = %v, want nil", err)
	}
	if twice != once {
		t.Errorf("Update() is not idempotent:\n--- got ---\n%s\n--- want ---\n%s", twice, once)
	}
}

// The same, over a note the operator has written in. Preserving their bytes is
// not enough if the boundary drifts: a blank line gained per run would rewrite
// their file forever and churn every vault sync watching it.
func TestUpdateIsIdempotentAroundTheOperatorsOwnWriting(t *testing.T) {
	annotated := okf.Render(document()) + "\n> My own note about this meeting.\n"

	once, err := okf.Update(annotated, document())
	if err != nil {
		t.Fatalf("Update() error = %v, want nil", err)
	}
	if once != annotated {
		t.Errorf("Update() changed a note it had nothing to say about:\n--- got ---\n%q\n--- want ---\n%q", once, annotated)
	}

	twice, err := okf.Update(once, document())
	if err != nil {
		t.Fatalf("second Update() error = %v, want nil", err)
	}
	if twice != once {
		t.Errorf("the fence boundary drifts across runs:\n--- got ---\n%q\n--- want ---\n%q", twice, once)
	}
}

func TestUpdateRefusesANoteItCannotPlaceAFenceIn(t *testing.T) {
	foreign := "---\ntitle: \"Somebody's own note\"\n---\n\nWords cappy did not write.\n"

	if okf.Intact(foreign, vocabulary, integrity) {
		t.Error("Intact() = true for a file cappy never wrote")
	}
	if _, err := okf.Update(foreign, document()); !errors.Is(err, okf.ErrNoFence) {
		t.Errorf("Update() error = %v, want ErrNoFence", err)
	}
}

func TestUpdateRefusesAFileWithNoFrontmatterAtAll(t *testing.T) {
	if _, err := okf.Update("just some prose\n", document()); !errors.Is(err, okf.ErrNoFence) {
		t.Errorf("Update() error = %v, want ErrNoFence", err)
	}
}

// A note sealed under the whole-file rule the fence replaced — no fence, and a
// seal over the whole file with its own line removed — is no longer cappy's to
// rewrite: its migration ended once every sealed vault note carried the fence.
func TestAnUnfencedNoteSealedOverTheWholeFileIsNeitherIntactNorUpdated(t *testing.T) {
	front := "---\ndate: 2026-08-04\ntitle: \"Soil trial interpretation\"\nsources:\n  - \"teams\"\n"
	body := "---\n\n# Soil trial interpretation\n\nThe lower block responded.\n"
	sum := sha256.Sum256([]byte(front + body))
	note := front + integrity + ": \"sha256:" + hex.EncodeToString(sum[:]) + "\"\n" + body

	if okf.Intact(note, vocabulary, integrity) {
		t.Error("Intact() = true for a note with no fence")
	}
	if _, err := okf.Update(note, document()); !errors.Is(err, okf.ErrNoFence) {
		t.Errorf("Update() error = %v, want ErrNoFence", err)
	}
}

// A note written before either seal existed carries no integrity key, matches
// nothing, and is reported rather than rewritten.
func TestANoteWithNoSealIsNeverIntact(t *testing.T) {
	unsealed := "---\ndate: 2026-08-04\n---\n\n" + okf.BeginFence + "\nwords\n" + okf.EndFence + "\n"

	if okf.Intact(unsealed, vocabulary, integrity) {
		t.Error("Intact() = true for a note carrying no seal")
	}
}

// A note Render wrote reopens as the Document that renders it again byte for
// byte, its lines kept as written; an edited one, one carrying somebody else's
// key, and one with words outside its fence do not reopen at all.
func TestReopenRendersTheSameNoteAgain(t *testing.T) {
	doc := document()
	doc.Fields = append(doc.Fields, okf.Text("seriesKey", `a "quoted"\ value`))
	note := okf.Render(doc)

	reopened, ok := okf.Reopen(note, vocabulary, integrity)
	if !ok {
		t.Fatalf("Reopen() refused a note Render just wrote:\n%s", note)
	}
	if again := okf.Render(reopened); again != note {
		t.Errorf("the reopened note renders differently:\n%s\nwant:\n%s", again, note)
	}
	var keys []string
	for _, field := range reopened.Fields {
		keys = append(keys, field.Key())
	}
	if got := strings.Join(keys, ","); got != "date,title,sources,seriesKey" {
		t.Errorf("reopened keys = %s, want the note's own in order", got)
	}

	for name, changed := range map[string]string{
		"edited":   strings.Replace(note, "lower block", "upper block", 1),
		"foreign":  strings.Replace(note, "---\ndate:", "---\nreviewed: true\ndate:", 1),
		"outside":  note + "My own words.\n",
		"unsealed": "---\ndate: 2026-08-04\n---\n\nWords.\n",
	} {
		if _, ok := okf.Reopen(changed, vocabulary, integrity); ok {
			t.Errorf("Reopen() accepted the %s note:\n%s", name, changed)
		}
	}
}

// A record list is one mapping per record, each field quoted and an empty one
// left out, and a whole record with nothing in it is no entry; a foreign key
// after it survives an update, so its indented lines read as its own block.
func TestRecordsWritesOneMappingPerRecord(t *testing.T) {
	got := okf.Render(okf.Document{Integrity: integrity, Fields: []okf.Field{okf.Records("annotations", [][]okf.Field{
		{okf.Text("type", "highlight"), okf.Text("text", "a \"quoted\" line"), okf.Text("comment", "")},
		{okf.Text("type", "")},
		{okf.Text("type", "note"), okf.Text("comment", "see p. 3")},
	}), okf.Records("empty", nil)}})
	want := "---\nannotations:\n  - type: \"highlight\"\n    text: \"a \\\"quoted\\\" line\"\n  - type: \"note\"\n    comment: \"see p. 3\"\n" + integrity + ": "
	if !strings.HasPrefix(got, want) {
		t.Errorf("Render() = %q, want it to open %q", got, want)
	}

	doc := document()
	doc.Vocabulary = append(doc.Vocabulary, "annotations")
	doc.Fields = append(doc.Fields, okf.Records("annotations", [][]okf.Field{{okf.Text("type", "highlight"), okf.Text("text", "x")}}))
	note := okf.Render(doc)
	edited := strings.Replace(note, "---\n", "---\nreading: true\n", 1)
	updated, err := okf.Update(edited, doc)
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if !strings.Contains(updated, "reading: true\n") || strings.Count(updated, "annotations:") != 1 || !okf.Intact(updated, doc.Vocabulary, integrity) {
		t.Errorf("Update() =\n%s\nwant the foreign key kept and one sealed annotations block", updated)
	}
}

// A record list reopens as the lines it was written in, so a note carrying
// annotations renders again byte for byte after Reopen.
func TestReopenKeepsARecordList(t *testing.T) {
	doc := document()
	doc.Vocabulary = append(doc.Vocabulary, "annotations")
	doc.Fields = append(doc.Fields, okf.Records("annotations", [][]okf.Field{
		{okf.Text("type", "highlight"), okf.Text("text", `a "quoted" line`)},
		{okf.Text("type", "note"), okf.Text("comment", "see p. 3")},
	}))
	note := okf.Render(doc)
	reopened, ok := okf.Reopen(note, doc.Vocabulary, integrity)
	if !ok {
		t.Fatalf("Reopen() refused a note carrying a record list:\n%s", note)
	}
	if again := okf.Render(reopened); again != note {
		t.Errorf("the reopened note renders differently:\n%s\nwant:\n%s", again, note)
	}
}

// A note sealed before cappy spellings were read still verifies byte for
// byte, and the same note in the cappy spelling, keys and fence, is read as
// the same territory, and updated back into the cappy one writers write.
func TestASealedNoteVerifiesInEitherSpelling(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "publish", "session-note.golden.md"))
	if err != nil {
		t.Fatal(err)
	}
	note := string(golden)
	keys := okf.Keys(note)
	if !okf.Intact(note, keys, integrity) {
		t.Fatal("the golden note's seal no longer verifies")
	}

	respelled := strings.NewReplacer("marioClaim:", "cappyClaim:", "<!-- mario:begin -->", "<!-- cappy:begin -->", "<!-- mario:end -->", "<!-- cappy:end -->").Replace(note)
	front, body, _ := strings.Cut(strings.TrimPrefix(respelled, "---\n"), "\n---\n")
	var territory strings.Builder
	for line := range strings.Lines(front + "\n") {
		if !strings.HasPrefix(line, integrity+":") {
			territory.WriteString(line)
		}
	}
	region := body[strings.Index(body, "<!-- cappy:begin -->"):]
	sum := sha256.Sum256([]byte("---\n" + territory.String() + "---\n" + region))
	sealed := strings.Replace(respelled, okf.Value(note, integrity), "sha256:"+hex.EncodeToString(sum[:]), 1)
	sealed = strings.Replace(sealed, integrity+":", "cappyNote:", 1)

	if !okf.Intact(sealed, keys, integrity) {
		t.Fatal("the cappy spelling of the note does not verify")
	}
	if got := okf.Value(sealed, "marioClaim"); got != "derived" {
		t.Errorf("marioClaim read as %q from cappyClaim, want derived", got)
	}
	doc, ok := okf.Reopen(note, keys, integrity)
	if !ok {
		t.Fatal("Reopen refused the golden note")
	}
	if updated, err := okf.Update(sealed, doc); err != nil || updated != note {
		t.Errorf("Update of the cappy spelling = %v, want the golden note as writers write it:\n%s", err, updated)
	}
}
