// Package note writes a captured item's note into the vault: a Zotero item, a
// paper, a feed entry, a link, a local file or a conversation, each the note
// derived for it — extract/app's RenderNote over its projection, sealed where
// it was derived, or CaptureNote over a capture with none — written unchanged,
// the same bytes the corpus's copy button gives.
//
// It is internal/meeting's note for everything that is not a meeting. A
// meeting's note is drawn from its assembled document; an item's is either
// the sealed projection note, which this package never redraws, or
// CaptureNote over the capture's own record and words. publish.Reopen hands a
// note back as the Note that renders it again, and what the vault adds is only
// what it needs beside it: the folder, the name, and a PDF's link. The store is
// the composition root's, through the port below, for the reason meeting's
// note gives.
package note

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

// folders is where each rendered source lands in the vault root, and the whole
// of what is rendered as a note: a source not named here — a meeting's, which
// is the Republisher's, an agent session, which lands as its raw bytes
// (SessionFile) — gets no note. None is team/ or meetings/, so this package never
// writes either. A conversation's folder is its source as the corpus names it
// (corpus/app's sourceLabels, pinned by cmd/cappy-corpus's
// TestVaultConversationFoldersAreTheCorpusSourceNames), each at the vault
// root, where Slack and HubSpot once shared conversations/.
var folders = map[domain.SourceKind]string{
	domain.SourceKindZotero:     "Zotero",
	domain.SourceKindLiterature: "research",
	domain.SourceKindFeed:       "news",
	domain.SourceKindLink:       "links",
	domain.SourceKindLocalFile:  "files",
	domain.SourceKindSlack:      "Slack",
	domain.SourceKindHubSpot:    "HubSpot",
}

// dated is the kinds whose notes are named date first, so their folder sorts
// by day: a conversation is read by when it was said, and its subject alone —
// often none, a channel or a sender — names hundreds alike.
var dated = map[domain.SourceKind]bool{
	domain.SourceKindSlack:   true,
	domain.SourceKindHubSpot: true,
}

// Folder is where an item of kind lands in the vault root, and false for a
// kind that gets no note.
func Folder(kind domain.SourceKind) (string, bool) {
	folder, ok := folders[kind]
	return folder, ok
}

// sessionsFolder is where an agent session lands in the vault root: beside
// the notes the park skill writes of sessions,
// "sessions/YYYY-MM-DD <Title> <first 8 of the id>.md", under the same name
// with .jsonl, so each pairs with its note by day, title and id.
const sessionsFolder = "sessions"

// SessionFiles is where a held agent session may land in the vault root,
// first to last, as the JSONL custody holds — redacted, the bytes and nothing
// drawn from them — and nil for any other capture. It is named by its
// SessionDay, its title (else its harness's word for a session) and the first
// eight characters of its id, so a folder sorts by day, stays legible and is
// never a day beside a hash alone; the id is what tells two alike apart, and
// the whole id the rare two whose first eight agree.
func SessionFiles(capture domain.Intake) []string {
	if capture.Source.Kind != domain.SourceKindSessions {
		return nil
	}
	harness, id, ok := strings.Cut(capture.Source.Locator, "/")
	if !ok {
		id = capture.Source.Locator
	}
	title := filename(capture.Association.Title)
	if title == "" {
		title = filename(cmpOr(capture.Artifact.Kind, harness, "agent") + " session")
	}
	var names []string
	for _, id := range slices.Compact([]string{id[:min(len(id), 8)], id}) {
		base := strings.Join(strings.Fields(SessionDay(capture)+" "+title+" "+filename(id)), " ")
		names = append(names, path.Join(sessionsFolder, base+".jsonl"))
	}
	return names
}

// SessionDay is the day a session began, else the day it was captured, ""
// where neither is known.
func SessionDay(capture domain.Intake) string {
	for _, at := range []time.Time{capture.Association.OccurredAt, capture.CapturedAt} {
		if !at.IsZero() {
			return at.UTC().Format(time.DateOnly)
		}
	}
	return ""
}

// Drawn is whether an item of kind gets a note, projected saying whether a
// projection of its words is held: a local file only where one is — a
// recording nobody converted is a meeting's part, or an excluded one's, and
// no reader's document — and every other kind Folder names always.
func Drawn(kind domain.SourceKind, projected bool) bool {
	_, ok := folders[kind]
	return ok && (projected || kind != domain.SourceKindLocalFile)
}

// The vault note's own keys beside the derived note's. identityKey is the one
// both renderers already write; attachmentKey links the PDF beside the note.
const (
	identityKey   = "locator"
	attachmentKey = "attachment"
)

// vocabulary is the territory a vault note is read by: every key a captured
// item's note may carry, the attachment, and the two keys the desk's library
// notes wrote before notes were derived once — source and link — kept cappy's
// so such a note is rewritten as the derived one rather than read as edited.
// The retired pair goes once no vault note carries either.
var vocabulary = slices.Concat(publish.CaptureVocabulary, []string{attachmentKey, "source", "link"})

// Notes is the note store this package publishes through: publish's
// application API, never its store, for meeting's note's reason.
type Notes interface {
	Publish(ctx context.Context, publication publish.Publication) (publish.Result, error)
}

// Publisher writes items' notes through notes and a PDF beside each through
// files, which is the same vault root as a store of bytes.
type Publisher struct {
	notes Notes
	files objectstore.Store
}

func New(notes Notes, files objectstore.Store) Publisher {
	return Publisher{notes: notes, files: files}
}

// Item is one captured item to render: its capture as its sidecar describes
// it, the sealed note derived for it, and its bytes where Attached says they
// land beside the note, nil otherwise.
type Item struct {
	Capture domain.StoredCapture
	Note    string
	File    []byte
}

// OnePerPaper is items with each paper's full text folded into the paper's
// own item: the paper keeps its capture, so its name and locator, and takes
// its full text's note, whose words are the paper's whole; the full text is
// no item of its own. Both share a title, so a second note would only ever
// land beside the first under a hash-suffixed name. A full text whose paper
// is not among items stands alone.
func OnePerPaper(items []Item) []Item {
	papers := map[string]int{}
	for i, item := range items {
		if item.Capture.Intake.Source.Kind == domain.SourceKindLiterature {
			papers[item.Capture.Intake.Source.Locator] = i
		}
	}
	folded := make([]Item, 0, len(items))
	notes := map[int]string{}
	for _, item := range items {
		paper, ok := domain.PaperOfFullText(item.Capture.Intake.Source.Locator)
		if at, held := papers[paper]; ok && held && item.Capture.Intake.Source.Kind == domain.SourceKindLiterature {
			notes[at] = item.Note
			continue
		}
		folded = append(folded, item)
	}
	for i := range folded {
		if note, ok := notes[papers[folded[i].Capture.Intake.Source.Locator]]; ok && folded[i].Capture.Intake.Source.Kind == domain.SourceKindLiterature {
			folded[i].Note = note
		}
	}
	return folded
}

// Attached is whether a capture's bytes land in the vault beside its note: a
// PDF, which Obsidian opens where it lies, Zotero's attachment being the case
// that matters. Anything else stays in custody, its words already the note's.
func Attached(capture domain.Intake) bool {
	return capture.Artifact.MediaType == "application/pdf"
}

// Result is what publishing one item did: the note's, and the PDF's key in
// the vault root where one was written or already lay there.
type Result struct {
	publish.Result
	Attachment string
}

// Publish writes item's PDF first, create-only, then its note linking it — the
// derived note unchanged save that link — so a note never names a file that is
// not there. A note that is not one cappy sealed, intact, is refused: it would
// be drawn a second time here, which is what this package exists not to do.
func (p Publisher) Publish(ctx context.Context, item Item) (Result, error) {
	folder, ok := Folder(item.Capture.Intake.Source.Kind)
	if !ok {
		return Result{}, fmt.Errorf("%s: a %s capture gets no note", item.Capture.Key, item.Capture.Intake.Source.Kind)
	}
	note, ok := publish.Reopen(item.Note, vocabulary)
	if !ok {
		return Result{}, fmt.Errorf("%s: its note is not one cappy sealed", item.Capture.Key)
	}
	var result Result
	if item.File != nil {
		var err error
		if result.Attachment, err = p.attach(ctx, item); err != nil {
			return Result{}, err
		}
		note.Fields = linked(note.Fields, result.Attachment)
	}
	locator := item.Capture.Intake.Source.Locator
	published, err := p.notes.Publish(ctx, publish.Publication{
		Names:       Names(folder, item),
		IdentityKey: identityKey,
		// The note's own locator too, should its renderer have named the item
		// otherwise: a note matched on one alone would be foreign next time.
		Identities: slices.Compact([]string{locator, okf.Value(item.Note, identityKey)}),
		Note:       note,
	})
	result.Result = published
	return result, err
}

// linked is fields with the attachment's link before the provenance, where a
// reader looks for what the note is about rather than how it was made.
func linked(fields []okf.Field, attachment string) []okf.Field {
	at := slices.IndexFunc(fields, func(f okf.Field) bool { return slices.Contains(provenance.Keys, f.Key()) })
	if at < 0 {
		at = len(fields)
	}
	return slices.Insert(slices.Clone(fields), at, okf.Text(attachmentKey, "[["+attachment+"]]"))
}

// attach writes item's bytes under the first of its names that is free or
// already holds them, never over another file.
func (p Publisher) attach(ctx context.Context, item Item) (string, error) {
	folder, _ := Folder(item.Capture.Intake.Source.Kind)
	for _, name := range Names(folder, item) {
		key := strings.TrimSuffix(name, ".md") + ".pdf"
		err := p.files.Create(ctx, key, bytes.NewReader(item.File))
		if err == nil {
			return key, nil
		}
		if !errors.Is(err, objectstore.ErrExists) {
			return "", fmt.Errorf("%s: write its PDF: %w", item.Capture.Key, err)
		}
		held, err := p.files.Get(ctx, key)
		if err != nil {
			return "", fmt.Errorf("%s: read %s: %w", item.Capture.Key, p.files.Location(key), err)
		}
		if bytes.Equal(held.Data, item.File) {
			return key, nil
		}
	}
	return "", fmt.Errorf("%s: each name its PDF may take holds another file", item.Capture.Key)
}

// Held is whether a note for item is at one of its names already, which a
// pass that renders only what is new reads before writing anything.
func (p Publisher) Held(ctx context.Context, item Item) bool {
	capture := item.Capture.Intake
	folder, ok := Folder(capture.Source.Kind)
	if !ok {
		return false
	}
	for _, name := range Names(folder, item) {
		if held, err := p.files.Get(ctx, name); err == nil && okf.Value(string(held.Data), identityKey) == capture.Source.Locator {
			return true
		}
	}
	return false
}

// Names is where item's note may land in folder, first to last: its title,
// then the title beside a short hash of its locator, for two items sharing
// one. A conversation's title is its day then its subject (conversationTitle),
// and a second on that day under it takes its time of day before the hash;
// any other item with no title is named by its locator.
func Names(folder string, item Item) []string {
	capture := item.Capture.Intake
	locator := capture.Source.Locator
	short := strings.TrimPrefix(contenthash.String(locator), "sha256:")[:8]
	var bases []string
	if dated[capture.Source.Kind] {
		base := strings.TrimSpace(noteDay(item) + " " + filename(conversationTitle(item)))
		bases = append(bases, base)
		if at := capture.Association.OccurredAt; capture.Association.OccurredAtPrecision == domain.DatePrecisionDateTime && !at.IsZero() {
			bases = append(bases, base+" "+at.UTC().Format("15.04"))
		}
		bases = append(bases, base+" "+short)
	} else {
		base := filename(capture.Association.Title)
		if base == "" {
			base = filename(locator)
		}
		bases = append(bases, base, base+" "+short)
	}
	names := make([]string, len(bases))
	for i, base := range bases {
		names[i] = path.Join(folder, base+".md")
	}
	return names
}

// noteDay is the day item's note is dated, else the day it occurred, else
// the day it was captured: every capture has that.
func noteDay(item Item) string {
	if date := okf.Value(item.Note, "date"); len(date) >= len(time.DateOnly) {
		if _, err := time.Parse(time.DateOnly, date[:len(time.DateOnly)]); err == nil {
			return date[:len(time.DateOnly)]
		}
	}
	if at := item.Capture.Intake.Association.OccurredAt; !at.IsZero() {
		return at.UTC().Format(time.DateOnly)
	}
	if at := item.Capture.Intake.CapturedAt; !at.IsZero() {
		return at.UTC().Format(time.DateOnly)
	}
	return ""
}

// conversationTitle is what a reader knows a conversation by: its subject,
// as its sidecar or else its note gives it, else its Slack channel's name as
// the note gives it, else who sent it, else what it is. Never its locator,
// which CaptureNote titles a subjectless one by: an identifier alone names
// nothing.
func conversationTitle(item Item) string {
	association := item.Capture.Intake.Association
	if title := cmpOr(association.Title, okf.Value(item.Note, "title")); title != "" && title != item.Capture.Intake.Source.Locator {
		return title
	}
	// CaptureNote's channel is "#name (C…)" where the directory named it,
	// else the id alone, which is no title.
	if channel := okf.Value(item.Note, "channel"); strings.HasPrefix(channel, "#") {
		name, _, _ := strings.Cut(strings.TrimPrefix(channel, "#"), " (")
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	for _, participant := range association.Participants {
		if participant.Role != "sender" {
			continue
		}
		if name := cmpOr(participant.DisplayName, participant.Handle); name != "" {
			return name
		}
	}
	return string(item.Capture.Intake.Source.Kind) + " message"
}

func cmpOr(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// filename is s safe as one file name in a vault: no separator and nothing
// Obsidian reads as link syntax, at most 80 bytes.
func filename(s string) string {
	replaced := strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`/\:|#^[]"?*<>`, r) {
			return ' '
		}
		return r
	}, s)
	trimmed := strings.Join(strings.Fields(replaced), " ")
	if len(trimmed) > 80 {
		trimmed = strings.TrimSpace(strings.ToValidUTF8(trimmed[:80], ""))
	}
	return trimmed
}

// Retention is how many days back by its date a note is kept in each folder
// that has a window; a folder with none keeps everything. news/ and research/
// are a rendering of what custody still holds, regenerable on demand, so a
// window there loses nothing — the carve-out from create-only, which still
// holds for every custody copy.
type Retention struct {
	now  time.Time
	days map[string]int
}

// NewRetention is news/ newsDays and research/ researchDays back from now, 30
// and 90 where either is not positive.
func NewRetention(now time.Time, newsDays, researchDays int) Retention {
	days := map[string]int{"news": 30, "research": 90}
	if newsDays > 0 {
		days["news"] = newsDays
	}
	if researchDays > 0 {
		days["research"] = researchDays
	}
	return Retention{now: now, days: days}
}

// Expired is whether an item of kind dated date has aged out of its folder's
// window; an undated item, or one whose date does not start with a day, never
// has.
func (r Retention) Expired(kind domain.SourceKind, date string) bool {
	return r.expired(folders[kind], date)
}

func (r Retention) expired(folder, date string) bool {
	days, windowed := r.days[folder]
	if !windowed || len(date) < len(time.DateOnly) {
		return false
	}
	at, err := time.Parse(time.DateOnly, date[:len(time.DateOnly)])
	return err == nil && at.Before(r.now.AddDate(0, 0, -days))
}

// Pruned is what Prune removed, and each note it could not read or remove.
type Pruned struct {
	Removed []string
	Failed  map[string]error
}

// Prune deletes each note in a windowed folder that has aged out by its own
// date and that cappy provably wrote — its seal intact over this vocabulary —
// and the PDF it links, so a hand-made file, which has no seal, and a note
// somebody edited, whose seal no longer matches, are both kept.
func (p Publisher) Prune(ctx context.Context, retention Retention) (Pruned, error) {
	pruned := Pruned{Failed: map[string]error{}}
	for _, folder := range slices.Sorted(maps.Keys(retention.days)) {
		err := p.sweep(ctx, folder, &pruned, func(note string) bool {
			return folders[sourceOf(note)] == folder && retention.expired(folder, okf.Value(note, "date"))
		})
		if err != nil {
			return pruned, err
		}
	}
	return pruned, nil
}

// PruneUnheld deletes each note of a Zotero item that cappy provably wrote,
// as Prune decides that, whose locator held does not name, and the PDF it
// links: Zotero/ is a rendering of what custody holds, so a note whose item
// custody no longer holds loses nothing by going.
//
// Zotero alone, because only there is an item custody stops holding one that
// was never an item: Zotero's pass keeps an item the library deleted, and
// removes only a capture Zotero says is an annotation (RemoveZoteroAnnotation).
// A note of any other source, whose capture may be out of reach rather than
// gone, is never read here. held must be every Zotero locator custody holds:
// a caller that cannot say so prunes nothing.
func (p Publisher) PruneUnheld(ctx context.Context, held map[string]bool) (Pruned, error) {
	pruned := Pruned{Failed: map[string]error{}}
	err := p.sweep(ctx, folders[domain.SourceKindZotero], &pruned, func(note string) bool {
		return sourceOf(note) == domain.SourceKindZotero && !held[okf.Value(note, identityKey)]
	})
	return pruned, err
}

// sweep deletes each note in folder that cappy provably wrote and gone says
// goes, with the PDF it links, into pruned.
func (p Publisher) sweep(ctx context.Context, folder string, pruned *Pruned, gone func(note string) bool) error {
	remover, ok := p.files.(objectstore.Remover)
	if !ok {
		return errors.New("the vault root's store cannot remove a note")
	}
	keys, err := p.files.List(ctx, folder+"/")
	if err != nil {
		return fmt.Errorf("list %s: %w", folder, err)
	}
	for _, key := range keys {
		if !strings.HasSuffix(key, ".md") {
			continue
		}
		held, err := p.files.Get(ctx, key)
		if err != nil {
			pruned.Failed[key] = err
			continue
		}
		note := string(held.Data)
		if !publish.Intact(note, vocabulary) || !gone(note) {
			continue
		}
		for _, removed := range []string{key, linkedFile(note)} {
			if removed == "" {
				continue
			}
			if err := remover.Remove(ctx, removed); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
				pruned.Failed[removed] = err
				continue
			}
			pruned.Removed = append(pruned.Removed, removed)
		}
	}
	return nil
}

// sourceOf is the source a vault note names: sourceKind, or the retired
// source an older desk note carries.
func sourceOf(note string) domain.SourceKind {
	if kind := okf.Value(note, "sourceKind"); kind != "" {
		return domain.SourceKind(kind)
	}
	return domain.SourceKind(okf.Value(note, "source"))
}

// linkedFile is the vault key a note's attachment links, "" where none.
func linkedFile(note string) string {
	link := okf.Value(note, attachmentKey)
	if !strings.HasPrefix(link, "[[") || !strings.HasSuffix(link, "]]") {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(link, "[["), "]]")
}
