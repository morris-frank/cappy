// Package okf renders the notes cappy publishes into the operator's vault, and
// re-renders them without destroying what somebody else wrote.
//
// The workplan calls the format OKF and does not expand the acronym; what makes
// it a format rather than a template is the fence. Every note has a region that
// is cappy's to rewrite and a region that is nobody's business but the
// operator's, and republication touches only the first. Two territories, two
// mechanisms:
//
//   - The body. Everything between BeginFence and EndFence is cappy's. Anything
//     before or after them is preserved byte for byte, which is what lets an
//     operator keep their own writing in a file cappy keeps up to date.
//   - The frontmatter. Every key in a Document's Vocabulary is cappy's; a key
//     outside it was put there by somebody else and is preserved. This is the
//     precondition for a mario-published note ever carrying an opt-in key a
//     plugin writes into notes cappy also writes into, and two writers over one page is a
//     conflict nothing here can adjudicate. A fence is not
//     adjudication — it is two writers never reaching for the same bytes.
//
// Inside its own territory cappy still overwrites nothing it did not put there.
// Integrity seals exactly that territory — cappy's frontmatter lines and the
// fenced body, and nothing outside either — so an edit cappy would destroy is
// detected, while an edit it can safely keep is not mistaken for one. Before
// the fence existed the seal covered the whole file, which made any edit
// anywhere permanent: the note was reported from then on and never updated
// again. That is the capability this package adds.
package okf

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// The fence markers. HTML comments, so Obsidian renders nothing for them and a
// reader sees only the two regions and not the boundary.
const (
	BeginFence = "<!-- mario:begin -->"
	EndFence   = "<!-- mario:end -->"
)

// ErrNoFence reports a note whose cappy region cannot be located, which is the
// one thing Update refuses to guess at. Writing a fence into a file whose body
// cappy did not write would claim the operator's prose as cappy's and delete it
// on the next run.
// Fences are every pair of markers a reader accepts, the written pair first:
// the cappy spelling is read beside the cappy one, so a note written by a
// later release that writes it stays this one's to update. Writers still
// write BeginFence and EndFence.
var Fences = [][2]string{{BeginFence, EndFence}, {"<!-- cappy:begin -->", "<!-- cappy:end -->"}}

// TrimFence is line without a begin marker it opens with or an end marker it
// closes with, of either spelling, for a reader that wants a region's words.
func TrimFence(line string) string {
	for _, fence := range Fences {
		line = strings.TrimSuffix(strings.TrimPrefix(line, fence[0]), fence[1])
	}
	return line
}

// SameKey reports whether a and b are one frontmatter key: equal, or one the
// cappy spelling of the other (marioNote and cappyNote), which readers accept
// beside the cappy one that writers still write.
func SameKey(a, b string) bool {
	return a == b || cappySpelling(a) == b || cappySpelling(b) == a
}

func cappySpelling(key string) string {
	if rest, ok := strings.CutPrefix(key, "mario"); ok {
		return "cappy" + rest
	}
	return key
}

var ErrNoFence = errors.New("okf: note has no cappy region")

// Document is the note cappy means to write.
type Document struct {
	// Vocabulary is every frontmatter key cappy's renderer may write, whether
	// or not this document carries a value for it. It is what tells cappy's
	// frontmatter from everybody else's, and it must be the renderer's whole
	// vocabulary rather than this document's fields: a key cappy writes only
	// sometimes is still cappy's when it is absent, and reading the territory
	// off the present fields instead would call last run's own line foreign.
	Vocabulary []string
	// Integrity is the frontmatter key that seals cappy's territory.
	Integrity string
	// Fields are cappy's frontmatter, in the order they are written. Empty
	// values are skipped, so a document may carry fewer lines than keys.
	Fields []Field
	// Body is cappy's Markdown. It lives inside the fence.
	Body string
}

// Field is one frontmatter entry. The four constructors exist because the
// four shapes have different escaping rules and choosing between them is not
// something a caller should have to remember.
type Field struct {
	key     string
	value   string
	values  []string
	records [][]Field
	list    bool
	raw     bool
	// written is a field Reopen read back: its lines exactly as they sat in
	// the note, so writing it again cannot re-escape what was escaped once.
	written bool
}

// Key is the frontmatter key the field writes.
func (f Field) Key() string { return f.key }

// Text is a scalar cappy did not choose the contents of, so it is quoted.
func Text(key, value string) Field { return Field{key: key, value: value} }

// Verbatim is a scalar whose own grammar already makes it safe, written
// unquoted. ISO 8601 dates are the case that matters: quoted, Obsidian's
// Dataview reads them as strings rather than dates. Safe precisely because no
// colon starts a value and no leading character is a YAML indicator.
func Verbatim(key, value string) Field { return Field{key: key, value: value, raw: true} }

// List is a sequence of quoted scalars.
func List(key string, values []string) Field {
	return Field{key: key, values: values, list: true}
}

// Records is a sequence of mappings, one per record, each field written as
// its own constructor writes it and an empty one left out; a record with
// nothing in it is no entry. Its fields are scalars: a record holds no list.
// Its indented lines are one block with its key, as a list's are, so a
// foreign key around it survives an update.
func Records(key string, records [][]Field) Field {
	return Field{key: key, records: records, list: true}
}

// Render composes a new note, sealed.
//
// The blank line handed over as the region's prefix is the conventional one
// between a frontmatter block and a body. It sits outside the seal because
// everything outside the fence does, and it round-trips through Update rather
// than being re-added each time — which is what keeps a note from growing a
// blank line per run.
func Render(doc Document) string {
	return compose(doc, nil, "\n", "")
}

// Update composes a note that keeps everybody else's territory from existing
// and replaces cappy's: the frontmatter keys outside doc.Vocabulary, and the
// body outside the fence.
//
// A note with no fence is an error: nothing in it can be told to be cappy's.
// The whole-file seal the fence replaced is not read any more; every sealed
// note in the vault carried the fence when its migration was dropped.
func Update(existing string, doc Document) (string, error) {
	blocks, body, ok := split(existing)
	if !ok {
		return "", ErrNoFence
	}

	before, _, after, fenced := carve(body)
	if !fenced {
		return "", ErrNoFence
	}

	return compose(doc, foreign(blocks, doc), before, after), nil
}

// Reopen is a note Render wrote, as the Document that renders it again byte for
// byte: its frontmatter in order, each line kept exactly as written, and its
// fenced body. It is how a note sealed in one place is written in another
// without a second renderer guessing at its fields. ok is false for a note
// whose seal its territory no longer matches, one carrying a key outside
// vocabulary — somebody else's, which a fresh Render never holds — and one
// with anything outside its fence, which Render never writes either.
func Reopen(note string, vocabulary []string, integrity string) (Document, bool) {
	blocks, body, ok := split(note)
	if !ok || !Intact(note, vocabulary, integrity) {
		return Document{}, false
	}
	before, region, after, fenced := carve(body)
	if !fenced || before != "\n" || after != "" {
		return Document{}, false
	}
	doc := Document{Vocabulary: vocabulary, Integrity: integrity, Body: region}
	for _, b := range blocks {
		switch {
		case SameKey(b.key, integrity):
		case !owned(b.key, vocabulary):
			return Document{}, false
		default:
			doc.Fields = append(doc.Fields, Field{key: b.key, value: strings.Join(b.lines, "\n"), written: true})
		}
	}
	return doc, true
}

// Value reads one scalar frontmatter value. Deliberately not a YAML parser:
// the only values read back are ones Render wrote.
func Value(note, key string) string {
	blocks, _, ok := split(note)
	if !ok {
		return ""
	}
	for _, b := range blocks {
		if SameKey(b.key, key) {
			_, value, _ := strings.Cut(b.lines[0], ": ")
			return strings.Trim(value, `"`)
		}
	}
	return ""
}

// Keys is every frontmatter key of note in order, none for a note with no
// frontmatter.
func Keys(note string) []string {
	blocks, _, _ := split(note)
	keys := make([]string, 0, len(blocks))
	for _, b := range blocks {
		keys = append(keys, b.key)
	}
	return keys
}

// Region reads the body cappy fenced in note, without its markers, for a
// reader that wants a note's words and not its frontmatter. fenced is false
// for a note with no fence, whose body nothing here can call cappy's.
func Region(note string) (region string, fenced bool) {
	_, region, _, fenced = carveNote(note)
	return region, fenced
}

// Intact reports whether cappy's territory in note is exactly what cappy left
// there.
//
// The seal is measured over cappy's territory alone, so an operator's writing
// outside the fence does not make the note untouchable. A note with no seal or
// no fence is somebody's work and is never rewritten — reported, the safe way
// round.
func Intact(note string, vocabulary []string, integrity string) bool {
	sealed := Value(note, integrity)
	if sealed == "" {
		return false
	}
	if _, _, _, fenced := carveNote(note); !fenced {
		return false
	}
	return sealed == hash(territory(note, vocabulary, integrity))
}

// compose writes the note: cappy's frontmatter, then everybody else's, then the
// seal, then the body with cappy's region fenced inside it.
//
// Cappy's keys go first and in cappy's order, and foreign keys keep their own
// relative order after them. Interleaving them by where they used to sit would
// need a rule for a key that moved and one for a key cappy stopped writing, and
// neither rule is worth the ambiguity — a frontmatter block is a mapping, and
// its order is for the reader, not the parser.
func compose(doc Document, foreignBlocks []block, before, after string) string {
	var mine strings.Builder
	for _, f := range doc.Fields {
		f.write(&mine)
	}

	region := BeginFence + "\n" + terminate(doc.Body) + EndFence + "\n"
	sealLine := doc.Integrity + ": " + quote(hash(seal(mine.String(), region))) + "\n"

	var front strings.Builder
	front.WriteString("---\n")
	front.WriteString(mine.String())
	for _, b := range foreignBlocks {
		for _, line := range b.lines {
			front.WriteString(line + "\n")
		}
	}
	front.WriteString(sealLine)

	return front.String() + "---\n" + before + region + after
}

// seal is the exact byte string Integrity hashes: cappy's frontmatter lines and
// cappy's fenced region, and nothing else. Everything a note holds outside
// those two — foreign frontmatter keys, the body before and after the fence —
// is deliberately absent, because leaving it out is what lets somebody else
// write in the file without making it unupdatable.
//
// compose and territory must produce the same string for the same note. They
// call this one function so that agreeing is not something either has to
// remember.
func seal(cappyFrontmatter, region string) string {
	return "---\n" + cappyFrontmatter + "---\n" + region
}

// territory is the sealed bytes read out of an existing note rather than
// re-rendered, so the value a note carries and the value computed from it on
// disk are the same thing.
func territory(note string, vocabulary []string, integrity string) string {
	blocks, _, _ := split(note)

	var mine strings.Builder
	for _, b := range blocks {
		if SameKey(b.key, integrity) || !owned(b.key, vocabulary) {
			continue
		}
		for _, line := range b.lines {
			mine.WriteString(line + "\n")
		}
	}

	_, body, _ := split(note)
	_, region, _, fence, _ := carveFence(body)
	return seal(mine.String(), fence[0]+"\n"+region+fence[1]+"\n")
}

// foreign returns the frontmatter blocks that are not cappy's.
func foreign(blocks []block, doc Document) []block {
	var kept []block
	for _, b := range blocks {
		if SameKey(b.key, doc.Integrity) || owned(b.key, doc.Vocabulary) {
			continue
		}
		kept = append(kept, b)
	}
	return kept
}

func owned(key string, vocabulary []string) bool {
	for _, known := range vocabulary {
		if SameKey(key, known) {
			return true
		}
	}
	return false
}

// block is one frontmatter entry as it sits in a file: its own line, plus the
// indented lines that belong to it. A list is one block, not one per item,
// because preserving a foreign key means preserving its whole value.
type block struct {
	key   string
	lines []string
}

// split takes a note apart into its frontmatter blocks and its body. ok is
// false for a file with no leading frontmatter block at all.
func split(note string) (blocks []block, body string, ok bool) {
	const open = "---\n"
	if !strings.HasPrefix(note, open) {
		return nil, note, false
	}
	rest := note[len(open):]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return nil, note, false
	}

	for _, line := range strings.Split(rest[:end], "\n") {
		key, _, isEntry := strings.Cut(line, ":")
		switch {
		case strings.HasPrefix(line, " ") || strings.HasPrefix(line, "-") || !isEntry:
			// A continuation of the entry above, or a line this reader has no
			// grammar for. Either way it belongs to the block before it, and a
			// line with no block before it is dropped rather than guessed at.
			if len(blocks) > 0 {
				blocks[len(blocks)-1].lines = append(blocks[len(blocks)-1].lines, line)
			}
		default:
			blocks = append(blocks, block{key: key, lines: []string{line}})
		}
	}

	// rest[end:] opens with "\n---"; the body is what follows that line.
	body = rest[end+len("\n---"):]
	if idx := strings.IndexByte(body, '\n'); idx >= 0 {
		body = body[idx+1:]
	} else {
		body = ""
	}
	return blocks, body, true
}

// carve splits a body around the fence. fenced is false when there is no
// region, in which case the whole body is returned as before.
func carve(body string) (before, region, after string, fenced bool) {
	before, region, after, _, fenced = carveFence(body)
	return before, region, after, fenced
}

// carveFence is carve, also returning the pair of Fences it found, which the
// seal of the note covers as written.
func carveFence(body string) (before, region, after string, fence [2]string, fenced bool) {
	for _, fence := range Fences {
		start := strings.Index(body, fence[0])
		if start < 0 {
			continue
		}
		rest := body[start+len(fence[0]):]
		rest = strings.TrimPrefix(rest, "\n")

		end := strings.Index(rest, fence[1])
		if end < 0 {
			continue
		}
		tail := rest[end+len(fence[1]):]
		return body[:start], rest[:end], strings.TrimPrefix(tail, "\n"), fence, true
	}
	return body, "", "", Fences[0], false
}

// carveNote is carve over a whole note, for the readers that do not need the
// frontmatter blocks.
func carveNote(note string) (before, region, after string, fenced bool) {
	_, body, ok := split(note)
	if !ok {
		return note, "", "", false
	}
	return carve(body)
}

func (f Field) write(out *strings.Builder) {
	switch {
	case f.key == "":
		return
	case f.written:
		out.WriteString(f.value + "\n")
	case f.records != nil:
		var entries []string
		for _, record := range f.records {
			var entry strings.Builder
			for _, field := range record {
				field.write(&entry)
			}
			if entry.Len() > 0 {
				entries = append(entries, entry.String())
			}
		}
		if len(entries) == 0 {
			return
		}
		out.WriteString(f.key + ":\n")
		for _, entry := range entries {
			lines := strings.Split(strings.TrimSuffix(entry, "\n"), "\n")
			for i, line := range lines {
				marker := "    "
				if i == 0 {
					marker = "  - "
				}
				out.WriteString(marker + line + "\n")
			}
		}
	case f.list:
		if len(f.values) == 0 {
			return
		}
		out.WriteString(f.key + ":\n")
		for _, value := range f.values {
			out.WriteString("  - " + quote(value) + "\n")
		}
	case f.value == "":
		return
	case f.raw:
		out.WriteString(f.key + ": " + f.value + "\n")
	default:
		out.WriteString(f.key + ": " + quote(f.value) + "\n")
	}
}

// quote keeps YAML from reinterpreting a value. A subject like "No: really" is
// a mapping to a YAML parser and a title to everybody else.
//
// The line breaks matter as much as the quotes: a meeting subject is whatever
// somebody typed into a calendar invitation, and one containing a newline would
// otherwise end the value and continue the frontmatter with the rest of the
// title — or with whatever the rest of the title was chosen to look like.
var escape = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)

func quote(value string) string { return `"` + escape.Replace(value) + `"` }

// terminate makes sure cappy's body ends with exactly one newline, so the end
// marker starts its own line whatever the caller handed over.
func terminate(body string) string {
	if body == "" {
		return ""
	}
	return strings.TrimRight(body, "\n") + "\n"
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}
