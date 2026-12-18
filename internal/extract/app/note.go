package app

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/extract/domain"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

// Facts are what is held about the document a projection was converted from,
// re-exported so another context names them through this API rather than by
// importing extract's domain, which depguard's foreign-extract-internals
// forbids.
type Facts = domain.Facts

// Annotation is domain.Annotation, for a caller that only renders notes.
type Annotation = domain.Annotation

// noteVocabulary is publish's CaptureVocabulary, every key a captured item's
// note may carry, of which a projection writes the source's facts: the vault
// republishes this note under that territory, so it is not this package's to
// narrow. publish.Territory adds the type, the provenance keys and the seal.
var noteVocabulary = publish.CaptureVocabulary

// Note is one projection under extractions/: the source's facts, the converted
// text, and how that text came to be.
type Note struct {
	Facts      Facts
	Body       string
	Provenance provenance.Block
}

// RenderNote is a projection as extractions/sha256-<hex>.md holds it, one shape
// whichever converter wrote it: a publish-typed note, the source's facts as
// frontmatter with the provenance after them, and the converted text alone
// inside okf's fence — never a bullet header, never a second frontmatter in
// the body. Exported so every writer of that key draws it here, Zotero's
// metadata-only note included, the way internal/meeting's note draws a meeting.
func RenderNote(note Note) string { return publish.Render(note.document()) }

func (n Note) document() publish.Note {
	f := n.Facts
	return publish.Note{
		Type:       publish.TypeNote,
		Vocabulary: noteVocabulary,
		Fields: []okf.Field{
			okf.Text("title", f.Title),
			dateField(f.Date),
			okf.Text("sourceKind", f.SourceKind),
			okf.Text("locator", f.Locator),
			okf.Text("sourceUrl", f.URL),
			okf.List("authors", f.Authors),
			okf.Text("doi", f.DOI),
			okf.Text("citation", f.Citation),
			okf.Text("itemType", f.ItemType),
			okf.Text("publication", f.Publication),
			okf.Text("abstract", f.Abstract),
			okf.Text("extra", f.Extra),
			okf.Verbatim("modified", f.Modified),
			okf.List("tags", f.Tags),
			okf.List("collections", f.Collections),
			okf.List("notes", f.Notes),
			annotationsField(f.Annotations),
		},
		Body:       n.Body,
		Provenance: n.Provenance,
	}
}

// annotationsField is one mapping per annotation, in the order given.
func annotationsField(annotations []Annotation) okf.Field {
	records := make([][]okf.Field, 0, len(annotations))
	for _, a := range annotations {
		records = append(records, []okf.Field{
			okf.Text("attachment", a.Attachment), okf.Text("type", a.Type), okf.Text("text", a.Text),
			okf.Text("comment", a.Comment), okf.Text("color", a.Color), okf.Text("page", a.Page),
		})
	}
	return okf.Records("annotations", records)
}

// dateField writes a whole day unquoted, so Dataview reads it as a date, and a
// bare year or month quoted, which YAML would otherwise read as a number.
func dateField(date string) okf.Field {
	if _, err := time.Parse(time.DateOnly, date); err == nil {
		return okf.Verbatim("date", date)
	}
	return okf.Text("date", date)
}

// Restate is a note RenderNote wrote, rendered again under facts: the text it
// holds and the provenance saying how that text was made, kept, because new
// facts about a document are no reason to convert or clean it again. ok is
// false for any projection that is not such a note.
func Restate(note string, facts Facts) (string, bool) {
	if !Current(note) {
		return "", false
	}
	rest, _ := strings.CutPrefix(note, "---\n")
	front, _, found := strings.Cut(rest, "\n---\n")
	if !found {
		return "", false
	}
	made, ok := readProvenance(provenanceLines(front))
	if !ok {
		return "", false
	}
	return RenderNote(Note{Facts: facts, Body: Text(note), Provenance: made}), true
}

// Current reports whether projection is a note RenderNote wrote rather than a
// shape from before it: readability's bare markdown, or docling's and JATS's
// provenance frontmatter over the text. Only a note carries the seal.
func Current(projection string) bool {
	return okf.Value(projection, publish.IntegrityKey) != ""
}

// Text is a projection's converted text, for a reader that wants the words
// and not the facts: a note's fenced body, or, in a shape from before notes,
// whatever follows its leading frontmatter.
func Text(projection string) string {
	if region, fenced := okf.Region(projection); fenced {
		return region
	}
	if rest, ok := strings.CutPrefix(projection, "---\n"); ok {
		if _, body, found := strings.Cut(rest, "\n---\n"); found {
			return strings.TrimPrefix(body, "\n")
		}
	}
	return projection
}

// provenanceLines is a note's frontmatter with only provenance's keys left,
// each with the list items under it.
func provenanceLines(front string) string {
	var kept []string
	keep := false
	for _, line := range strings.Split(front, "\n") {
		if strings.HasPrefix(line, "  - ") {
			if keep {
				kept = append(kept, line)
			}
			continue
		}
		key, _, _ := strings.Cut(line, ":")
		keep = slices.Contains(provenance.Keys, provenanceKey(key))
		if keep {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// provenanceKey is key as provenance.Keys spells it, the mario one, when it is
// one of them in either spelling (okf.SameKey).
func provenanceKey(key string) string {
	for _, k := range provenance.Keys {
		if okf.SameKey(k, key) {
			return k
		}
	}
	return key
}

// readProvenance reads back the provenance block RenderNote wrote, the lines
// okf writes from its Fields: scalars on their own line, the inputs a list
// under theirs. A key that is not provenance's means somebody else wrote it,
// and ok is false.
func readProvenance(front string) (made provenance.Block, ok bool) {
	scalars := map[string]*string{
		provenance.Keys[1]: &made.Tool,
		provenance.Keys[2]: &made.Version,
		provenance.Keys[3]: &made.RunID,
		provenance.Keys[4]: &made.Model,
		provenance.Keys[5]: &made.PromptVersion,
		provenance.Keys[7]: &made.Declined,
		provenance.Keys[8]: &made.Converter,
	}
	for _, line := range strings.Split(front, "\n") {
		if item, isItem := strings.CutPrefix(line, "  - "); isItem {
			made.Inputs = append(made.Inputs, unquote(item))
			continue
		}
		key, value, _ := strings.Cut(line, ":")
		key, value = provenanceKey(key), strings.TrimSpace(value)
		switch {
		case key == provenance.Keys[0]:
			made.Claim = provenance.Claim(value)
		case key == provenance.Keys[6]:
		case scalars[key] != nil:
			*scalars[key] = unquote(value)
		default:
			return provenance.Block{}, false
		}
	}
	return made, slices.Contains([]provenance.Claim{provenance.Measured, provenance.Derived, provenance.Inferred}, made.Claim)
}

// unquote reverses okf's quoting, whose escapes are Go's.
func unquote(value string) string {
	if s, err := strconv.Unquote(value); err == nil {
		return s
	}
	return value
}
