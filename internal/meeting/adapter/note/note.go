// Package note projects a meeting into the note cappy publishes for it.
//
// The Markdown is a projection of the canonical JSON, and its one reader is
// Turns, so a transcript can be scored against history (`cappy recording
// score`); nothing reads a note back into custody. What it has is a human,
// which is why the note is named for the meeting rather than for its hash, and
// why the layout is stable enough that an unchanged meeting produces an
// unchanged file.
//
// Everything here is what makes a *meeting's* note that meeting's: the names it
// may take, the two frontmatter keys that identify it, its vocabulary, and its
// body. What a note is mechanically — its type, its seal, its fence, and the
// compare-and-swap that keeps cappy from overwriting somebody's work — belongs
// to internal/publish and arrives through the port below. That is the dependency
// law's collaboration rule taken literally: this package names publish's
// application API and never its store, so the store is the composition root's
// choice and a hosted bucket needs no change here.
package note

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/contract"
	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

// The two frontmatter keys that make a note identifiable as this meeting's.
//
// keyMeeting is the meeting's own identity, which survives a part joining it
// (domain.identify). keyRender is the rendered document's hash, which does
// change, and is what says whether a second run has anything new to say. Only
// the first of those is ever rewritten.
//
// The third key this used to declare — the note's own seal — is publish's now,
// as publish.IntegrityKey: it is in every note cappy writes and not just in this
// kind, and two spellings of one seal would be two seals.
const (
	keyMeeting = "marioMeeting"
	keyRender  = "marioRender"
)

// noteVocabulary is every frontmatter key *this* renderer may write. It is what
// tells cappy's frontmatter from the operator's, so it lists the keys the
// renderer *can* emit rather than the ones a given meeting fills in: a meeting
// with no seriesKey does not stop seriesKey being cappy's.
//
// It is this renderer's own half. publish.Territory adds the keys every cappy
// note carries, and nothing here may name them a second time.
//
// A key outside the territory is somebody else's and survives republication,
// as a plugin that opts a note into something by writing into it needs.
var noteVocabulary = []string{
	"date", "occurredAt", "title", "dateSource", "datePrecision",
	"sources", "participants", "speakers", "speakersInferred", "seriesKey", "sourceUrl",
	keyMeeting, keyRender,
}

// Notes is the note store this projection publishes through.
//
// A port rather than the concrete publisher, for the ordinary reason and for one
// that is specific to this edge: internal/publish's store adapter is another
// context's adapter, which the dependency law says is never a collaboration
// point. Naming publish's application API here and letting cmd/* supply the
// implementation is the alternative that law prescribes.
type Notes interface {
	Publish(ctx context.Context, publication publish.Publication) (publish.Result, error)
}

// Result is one meeting's publication, in the meeting vocabulary.
type Result struct {
	Outcome domain.PublishOutcome
	// Path is the note, or empty for a quarantined meeting that has none.
	Path string
	// Duplicates are the other notes carrying this meeting's identity that
	// somebody wrote into, each an OutcomeDuplicate publishing kept; one that
	// is cappy's render alone is removed instead.
	Duplicates []string
}

// Publisher publishes meeting notes.
type Publisher struct {
	notes   Notes
	lexicon []domain.LexiconEntry
}

func New(notes Notes) Publisher { return Publisher{notes: notes} }

// WithLexicon is p resolving garbled names against the team's lexicon as
// well as each meeting's own attendees (domain.ResolveNames).
func (p Publisher) WithLexicon(lexicon []domain.LexiconEntry) Publisher {
	p.lexicon = lexicon
	return p
}

// Publish renders meeting and hands it to the note store.
//
// documentHash is the canonical JSON document's own content hash, which the note
// records so a later run can recognise its own output. kin are the documents
// that are this meeting by shared bytes (domain.Kin): a note rendered from one
// of them is this meeting's and is updated in place, never shadowed by a
// second note beside it.
func (p Publisher) Publish(ctx context.Context, meeting domain.Meeting, documentHash string, kin []string) (Result, error) {
	// The date gate lives at the projection, and here rather than
	// in the store because it is a rule about the meeting and not about a file:
	// publish's outcomes describe what a note on disk turned out to be, and a
	// meeting that never reaches disk has no note for one of them to describe.
	if meeting.Quarantined() {
		return Result{Outcome: domain.OutcomeQuarantined}, nil
	}

	published, err := p.notes.Publish(ctx, publication(meeting, documentHash, kin, p.lexicon))
	if err != nil {
		return Result{}, err
	}

	outcome, ok := outcomes[published.Outcome]
	if !ok {
		// Publish grew an outcome this context has no word for. Reporting it as
		// anything at all would be a guess about whether a note was written.
		return Result{}, fmt.Errorf("meeting: publish reported %q, which has no meeting outcome", published.Outcome)
	}
	result := Result{Outcome: outcome, Path: published.Path}
	for _, duplicate := range published.Duplicates {
		result.Duplicates = append(result.Duplicates, duplicate.Path)
	}
	return result, nil
}

// outcomes maps publish's outcome onto the meeting vocabulary.
//
// Written out rather than converted between the two string types, which would
// compile and mean nothing: these are two contexts' vocabularies that happen to
// spell five words the same way, and a conversion would turn either side's
// rename into a silent defect in the other. TestEveryPublishOutcomeHasAMeetingWord
// asserts this covers publish.Outcomes() and nothing else, which is the half a
// reader of this map cannot see.
var outcomes = map[publish.Outcome]domain.PublishOutcome{
	publish.OutcomePublished: domain.OutcomePublished,
	publish.OutcomeUnchanged: domain.OutcomeUnchanged,
	publish.OutcomeUpdated:   domain.OutcomeUpdated,
	publish.OutcomeStale:     domain.OutcomeStale,
	publish.OutcomeResealed:  domain.OutcomeResealed,
	publish.OutcomeForeign:   domain.OutcomeForeign,
	publish.OutcomeDuplicate: domain.OutcomeDuplicate,
}

// Render produces the note, names resolved against the meeting's attendees
// alone. It is exported so the golden test can lock the format without going
// through a store.
func Render(meeting domain.Meeting, documentHash string) string {
	return publish.Render(document(meeting, documentHash, nil))
}

// publication is everything the note store needs to write this meeting's note.
func publication(meeting domain.Meeting, documentHash string, kin []string, lexicon []domain.LexiconEntry) publish.Publication {
	return publish.Publication{
		Names:       Candidates(meeting),
		IdentityKey: keyMeeting,
		Identities:  meeting.Identities,
		// keyRender names the document a note was rendered from, which is what
		// kin are: the rendered document is a claim the note makes about which
		// bytes it came from, so matching it is an assertion and not a guess.
		ClaimKey: keyRender,
		Claims:   kin,
		Note:     document(meeting, documentHash, lexicon),
	}
}

// document is the note this meeting means to be: this renderer's frontmatter and
// its body, for publish to type and for okf to seal and fence. Its words are
// the meeting's with garbled names resolved, a projection: where any was, the
// note claims an inference by the rule that made it.
func document(meeting domain.Meeting, documentHash string, lexicon []domain.LexiconEntry) publish.Note {
	made := contract.Provenance(meeting)
	if resolved, corrections := domain.ResolveNames(meeting, lexicon); len(corrections) > 0 {
		meeting = resolved
		made.Claim, made.Model = provenance.Inferred, domain.NameRule
	}

	fields := []okf.Field{
		// Unquoted, so Obsidian's Dataview reads them as dates rather than
		// strings. Safe without quoting precisely because they are ISO 8601: no
		// colon starts a value, no leading character is a YAML indicator.
		okf.Verbatim("date", meeting.Date),
		okf.Verbatim("occurredAt", occurredAt(meeting)),
		okf.Text("title", meeting.Title),
		okf.Text("dateSource", string(meeting.DateSource)),
		okf.Text("datePrecision", string(meeting.DatePrecision)),
		okf.List("sources", meeting.Sources),
		okf.List("participants", participantNames(meeting)),
		// Beside participants and not merged into it: the source said one of
		// these was invited and the other spoke, and folding them would lose
		// which.
		okf.List("speakers", meeting.Speakers),
		// What each inferred name in the body rests on, since the turn
		// itself can only say that it was inferred.
		okf.List("speakersInferred", inferredFrom(meeting)),
		okf.Text("seriesKey", meeting.SeriesKey),
		okf.Text("sourceUrl", meeting.SourceURL),
		okf.Text(keyMeeting, meetingIdentity(meeting)),
		okf.Text(keyRender, documentHash),
	}

	return publish.Note{
		// A meeting note is the default kind. It is stated rather than left
		// empty because a reader of this function should not have to know what
		// the default resolves to.
		Type:       publish.TypeNote,
		Vocabulary: noteVocabulary,
		Fields:     fields,
		Body:       body(meeting),
		Provenance: made,
	}
}

// opensWithADate reports whether a title already carries the date a note name
// would otherwise prefix. Only a well-formed one counts: the archive holds a
// "20z26-07-14" that is a typo rather than a date, and it still gets a prefix.
func opensWithADate(title string) bool {
	return leadingDate.MatchString(title)
}

var leadingDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)

// Candidates are the names this meeting may take, in order: the plain one, then
// one per identity.
//
// Exported because a reader asking "is there a note for this meeting" has to
// ask under exactly the names publishing would write, and a second spelling of
// that rule is a browser that reports a note the publisher would not recognise.
//
// One per identity rather than one, because a suffixed note keeps the name it
// was written under and the meeting's primary identity can change beneath it.
// Every token the meeting has ever had is still in the set, so every name it
// could have taken is still looked at.
func Candidates(meeting domain.Meeting) []string {
	base := meeting.Date
	if title := sanitize(meeting.Title); title != "" {
		base += " " + title

		// A title that already opens with a date does not get a second one.
		// The legacy import names 208 of these meetings after their own date, and prefixing
		// again produced "2026-05-27 2026-05-27 V3 Bio-Asset Selection".
		//
		// The title's date wins where the two disagree, and the two notes in the
		// vault that do are why rather than a cost: the IRS dashboard review is
		// titled March and assembly resolved it to 2026-05-16, and the owner
		// confirms March is when it happened. A date a human typed into the title
		// is better evidence of which day they meant than one derived downstream
		// from a page's own timestamps.
		if opensWithADate(title) {
			base = title
		}
	}

	keys := make([]string, 0, 1+len(meeting.Identities))
	keys = append(keys, path.Join(NotesPrefix, base+".md"))
	for _, identity := range meeting.Identities {
		keys = append(keys, path.Join(NotesPrefix, base+" "+shorten(identity)+".md"))
	}
	return keys
}

// NotesPrefix is where notes live: the "meetings" subdirectory of the operator's
// vault locally, the same key prefix in a bucket.
//
// A subdirectory rather than the vault root, because the vault already holds the
// notes the legacy tool wrote and the two have to coexist until cappy's output has
// replaced them. One spelling, here, so the two backends cannot disagree about
// where a note is.
//
// Exported for Candidates' reason: a reader looking for the note a meeting
// already has has to look where publishing would have put it.
const NotesPrefix = "meetings"

// shorten is the filename-sized form of an identity. Eight hex characters
// distinguish the handful of meetings that can ever share one date and title.
func shorten(identity string) string {
	suffix := strings.TrimPrefix(identity, "sha256:")
	if len(suffix) > 8 {
		suffix = suffix[:8]
	}
	return suffix
}

// meetingIdentity is the token a new note records. Which of the meeting's
// identities is primary can change as it gains parts, which is why recognition
// reads the whole set and only writing picks one.
func meetingIdentity(meeting domain.Meeting) string {
	if len(meeting.Identities) == 0 {
		return ""
	}
	return meeting.Identities[0]
}

// occurredAt renders the resolved instant, or nothing at date precision.
func occurredAt(meeting domain.Meeting) string {
	if meeting.OccurredAt.IsZero() {
		return ""
	}
	return meeting.OccurredAt.UTC().Format(time.RFC3339)
}

// body is cappy's half of the note: everything that goes inside the fence.
func body(meeting domain.Meeting) string {
	var out strings.Builder
	out.WriteString("# " + heading(meeting) + "\n")

	// The source's own summary, before the words it summarises. Never one cappy
	// wrote — nothing in cappy writes one — so the heading can say "Summary"
	// without qualifying whose.
	if meeting.Summary != "" {
		out.WriteString("\n## Summary\n\n" + meeting.Summary + "\n")
	}

	if len(meeting.Utterances) == 0 {
		out.WriteString("\nNo transcript captured for this meeting yet.\n")
		return out.String()
	}

	inferred := map[string]string{}
	for _, inference := range meeting.SpeakerInferences {
		inferred[inference.Label] = inference.Name + " (inferred)"
	}
	for _, utterance := range meeting.Utterances {
		speaker := utterance.Speaker
		if name, ok := inferred[strings.TrimSpace(speaker)]; ok {
			speaker = name
		}
		// The turn grammar: `**speaker** · start–end`, a plain newline, the text,
		// and a blank line between turns. An untimed turn is the same grammar
		// with its optional half absent, rather than the same grammar lying
		// about a span. No trailing whitespace: the operator's earlier format
		// ended the label in a two-space hard break, vault commit 4ba7ab0
		// stripped ~95k such lines by hand and publish kept restoring them.
		// Obsidian runs with strictLineBreaks off, so a plain newline renders
		// the same; a trailing backslash would be the other hard break, and is
		// no better.
		span := ""
		if utterance.Timed {
			span = " · " + clock(utterance.Start) + "–" + clock(utterance.End)
		}
		fmt.Fprintf(&out, "\n**%s**%s\n%s\n", speaker, span, utterance.Text)
	}

	return out.String()
}

// inferredFrom is each inferred label as label, name, rule, confidence and
// evidence, in the order the labels first speak.
func inferredFrom(meeting domain.Meeting) []string {
	var out []string
	for _, i := range meeting.SpeakerInferences {
		basis := append([]string{string(i.Rule), fmt.Sprintf("%.2f", i.Confidence)}, strings.Join(i.Evidence, " "))
		out = append(out, fmt.Sprintf("%s: %s (%s)", i.Label, i.Name, strings.Join(slices.DeleteFunc(basis, func(s string) bool { return s == "" }), ", ")))
	}
	return out
}

// turnLine is body's turn header, its span optional as body writes it.
var turnLine = regexp.MustCompile(`^\*\*(.+)\*\*(?: · (\d{2}):(\d{2}):(\d{2})–(\d{2}):(\d{2}):(\d{2}))?$`)

// Turns reads the turns body wrote back out of a rendered note's fence: each
// header line and the text up to the blank line after it. An unfenced note
// is read whole.
func Turns(note string) []domain.Utterance {
	region, fenced := okf.Region(note)
	if !fenced {
		region = note
	}
	var turns []domain.Utterance
	lines := strings.Split(region, "\n")
	for i := 0; i < len(lines); i++ {
		m := turnLine.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		u := domain.Utterance{Speaker: m[1], Timed: m[2] != ""}
		if u.Timed {
			u.Start, u.End = hms(m[2:5]), hms(m[5:8])
		}
		var text []string
		for i++; i < len(lines) && lines[i] != ""; i++ {
			text = append(text, lines[i])
		}
		u.Text = strings.Join(text, "\n")
		turns = append(turns, u)
	}
	return turns
}

func hms(parts []string) time.Duration {
	var d time.Duration
	for _, p := range parts {
		n, _ := strconv.Atoi(p)
		d = d*60 + time.Duration(n)
	}
	return d * time.Second
}

// heading uses the same sanitized title the filename does, so the two agree and
// so a subject containing a line break renders as one heading rather than a
// heading followed by a stray line of somebody's choosing.
func heading(meeting domain.Meeting) string {
	if title := sanitize(meeting.Title); title != "" {
		return title
	}
	return "Meeting on " + meeting.Date
}

// participantNames falls back to the handle, because Graph frequently returns a
// meeting's attendees with an id and a upn but no displayName — a roster of
// empty strings is worse than a roster of addresses, and both are better than
// pretending the meeting had no attendees.
func participantNames(meeting domain.Meeting) []string {
	names := make([]string, 0, len(meeting.Participants))
	for _, participant := range meeting.Participants {
		switch {
		case participant.DisplayName != "":
			names = append(names, participant.DisplayName)
		case participant.Handle != "":
			names = append(names, participant.Handle)
		}
	}
	return names
}

func clock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d:%02d", total/3600, (total/60)%60, total%60)
}

// sanitize turns a title into something a filesystem and Obsidian both accept.
// The characters removed are the ones that break a path or a wikilink, not
// everything unusual — an em-dash in a subject is fine and stripping it would
// make the note harder to recognise, which is the only thing the name is for.
func sanitize(title string) string {
	replaced := strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '|', '#', '^', '[', ']', '"', '?', '*', '<', '>':
			return ' '
		}
		if r < 0x20 {
			return ' '
		}
		return r
	}, title)

	trimmed := strings.Join(strings.Fields(replaced), " ")
	if len(trimmed) > 80 {
		// Cut on a rune boundary, so a truncated title is not invalid UTF-8.
		trimmed = strings.ToValidUTF8(trimmed[:80], "")
		trimmed = strings.TrimSpace(trimmed)
	}
	return trimmed
}
