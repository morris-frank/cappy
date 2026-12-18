// Package app is publish's application API: the one projection cappy has from
// something worth writing down to a note in the operator's vault.
//
// "One" is the whole point of it. Cappy used to hold two renderers — the meeting
// publisher, and a transcript formatter that emitted the legacy tool's retired frontmatter
// vocabulary from inside cappy — and the two agreed about nothing: not the
// frontmatter keys, not the escaping, not whether a note could be republished
// without destroying what somebody else had written in it. This package is where
// they agree. What a note *is* mechanically belongs to
// internal/platform/okf — the fence, the seal, the escaping — and what a note
// *means* to the vault belongs here: its type, and the two keys every publisher
// writes whatever it is publishing.
//
// A publisher keeps its own vocabulary and its own body. It does not keep a
// second opinion about the type key, the seal key, or how either is written.
package app

import (
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// Type is a note's kind: the frontmatter `type` the operator's vault indexes by.
//
// Decision 69 settles both halves of this. The key stays — cappy does not drop
// `type`, which is what the renderer it replaced would have done by omission —
// and the vault decides the values rather than this package inventing them:
// `note` is the default, `transcript` is recognised, and any further value comes
// from the vault's own index rather than from here.
//
// Only the values cappy genuinely produces are encoded, which is why there are
// two rather than the vault's whole list. A constant for a value nothing writes
// is a claim cappy cannot keep, and it is the reachable-state rule in AGENTS.md
// read the way it is meant: do not model a concept nothing can produce. A third
// value arrives when a third kind of note does.
type Type string

const (
	// TypeNote is the default, and what a meeting note is. Default in the
	// literal sense: a note whose publisher names no type is one of these, so
	// nothing cappy writes reaches the vault untyped.
	TypeNote Type = "note"
	// TypeTranscript is the worker's `recording-transcribe` answer, built by
	// transcribe/app's RenderNote and printed by `cappy recording transcribe`. It
	// is recognised by the vault's index rather than introduced here — the
	// renderer this replaced already wrote it, and decision 69 kept it.
	TypeTranscript Type = "transcript"
)

// Types is every value cappy writes, in no significant order. It exists so a
// reader — a test, a future validator — can ask the question without a second
// copy of the list going stale beside this one.
func Types() []Type { return []Type{TypeNote, TypeTranscript} }

// Known reports whether t is a value cappy writes.
//
// It is not "valid": the vault's index recognises values cappy does not
// produce, and a note carrying one of those was written by somebody else and is
// none of cappy's business. What this answers is narrower and is the only
// question cappy can honestly ask — did cappy write this.
func (t Type) Known() bool {
	for _, known := range Types() {
		if t == known {
			return true
		}
	}
	return false
}

// OrDefault resolves the empty type to the default, so a publisher that has no
// opinion still writes a typed note.
func (t Type) OrDefault() Type {
	if t == "" {
		return TypeNote
	}
	return t
}

// The two frontmatter keys publish owns, in every note cappy writes.
//
// TypeKey is the vault's index key (decision 69). IntegrityKey seals cappy's
// territory: one spelling for both note kinds, because a seal whose key depended
// on which renderer wrote it would be two seals.
const (
	TypeKey      = "type"
	IntegrityKey = "marioNote"
)

// CaptureVocabulary is every frontmatter key a captured item's note may carry,
// whichever renderer drew it: extract/app's RenderNote over a projection and
// intake/adapter/note's CaptureNote over a conversation each write some of it,
// and a vault publisher writing either note again reads its territory by all
// of it.
// One list, because the reader's being shorter than a writer's would make a
// key that writer stopped writing somebody else's, and its note stale.
var CaptureVocabulary = []string{
	"title", "date", "occurredAt", "dateSource", "datePrecision", "capturedAt",
	"sourceKind", "locator", "sourceUrl", "participants", "channel", "seriesKey", "threadHeld",
	"authors", "doi", "citation",
	"itemType", "publication", "abstract", "extra", "modified", "tags", "collections", "notes", "annotations",
}

// Note is a document cappy means to write.
//
// Vocabulary is the publisher's own frontmatter keys — every key its renderer
// *may* write, not the ones this note fills in, for the reason okf.Document
// states. Publish adds its own keys to it; a publisher neither lists nor
// repeats them. Provenance is written after the publisher's fields, under
// provenance.Keys, which are publish's in every note for the same reason.
type Note struct {
	Type       Type
	Vocabulary []string
	Fields     []okf.Field
	Body       string
	Provenance provenance.Block
}

// Document is the note as okf sees it: the type line first, then the
// publisher's own fields, over the territory the two vocabularies make together.
//
// The type goes first because it is what the note *is* — a reader and the
// vault's index both look for it before anything else, and it is where the legacy
// tool's template put it.
func Document(note Note) okf.Document {
	fields := make([]okf.Field, 0, 1+len(note.Fields)+len(provenance.Keys))
	// Unquoted: a type is one of a closed set of words cappy chose, never
	// anything a source handed over, so okf.Verbatim's condition holds and the
	// line reads the way the vault's existing notes already spell it.
	fields = append(fields, okf.Verbatim(TypeKey, string(note.Type.OrDefault())))
	fields = append(fields, note.Fields...)
	fields = append(fields, note.Provenance.Fields()...)

	return okf.Document{
		Vocabulary: Territory(note.Vocabulary),
		Integrity:  IntegrityKey,
		Fields:     fields,
		Body:       note.Body,
	}
}

// Render composes a new note, sealed.
func Render(note Note) string { return okf.Render(Document(note)) }

// Update rewrites cappy's territory in an existing note and leaves everybody
// else's alone. See okf.Update for what it refuses.
func Update(existing string, note Note) (string, error) {
	return okf.Update(existing, Document(note))
}

// Reopen is a note Render wrote, as the Note that renders it again byte for
// byte, for a publisher whose own vocabulary is own: its type, and its fields
// and provenance as the lines they were written as. A note sealed where it was
// derived is written into the vault this way, unchanged, rather than drawn a
// second time by a renderer that would have to read its fields back. ok is
// false wherever okf.Reopen's is, or the note would not render as itself.
func Reopen(rendered string, own []string) (Note, bool) {
	doc, ok := okf.Reopen(rendered, Territory(own), IntegrityKey)
	if !ok || len(doc.Fields) == 0 || doc.Fields[0].Key() != TypeKey {
		return Note{}, false
	}
	note := Note{Type: Type(okf.Value(rendered, TypeKey)), Vocabulary: own, Fields: doc.Fields[1:], Body: doc.Body}
	if Render(note) != rendered {
		return Note{}, false
	}
	return note, true
}

// Territory is every frontmatter key cappy owns in a note published by a
// renderer whose own vocabulary is own.
//
// It is exported because recognising a note is a separate act from rendering
// one: a publisher deciding whether it may rewrite a file has a vocabulary and
// no note yet. Callers must use this rather than their own list, or okf reads
// cappy's own type line back as the operator's and the note grows a second one
// per run.
func Territory(own []string) []string {
	keys := make([]string, 0, 2+len(own)+len(provenance.Keys))
	keys = append(keys, TypeKey)
	keys = append(keys, own...)
	keys = append(keys, provenance.Keys...)
	return append(keys, IntegrityKey)
}

// Intact reports whether cappy's territory in note is exactly what cappy left
// there, for a publisher whose own vocabulary is own.
func Intact(note string, own []string) bool {
	return okf.Intact(note, Territory(own), IntegrityKey)
}

// Merge is existing with cappy's territory replaced by rendered's, a note
// Render wrote elsewhere — the desk's half of a vault rendered hosted — and
// everybody else's kept, as Update keeps it. The territory is rendered's own
// keys, so a key existing holds that rendered no longer writes reads as
// somebody's and existing as edited: ok is false wherever existing's
// territory is not intact under them, and for a note cappy never sealed.
func Merge(existing, rendered string) (string, bool) {
	keys := okf.Keys(rendered)
	if !okf.Intact(existing, keys, IntegrityKey) {
		return "", false
	}
	doc, ok := okf.Reopen(rendered, keys, IntegrityKey)
	if !ok {
		return "", false
	}
	merged, err := okf.Update(existing, doc)
	return merged, err == nil
}
