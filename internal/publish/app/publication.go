package app

// Outcome is what publishing one note did.
//
// It lives here rather than in the store adapter for the reason every context's
// outcome vocabulary does: the caller reports on it, and a context's caller must
// not reach for the adapter that produced it. What is new is that the caller is
// in *another* context — a meeting, a transcript — so this is the vocabulary two
// contexts agree in, and each of them keeps its own words for whatever else it
// can do with a note it did not publish.
//
// Seven values, and deliberately not eight. A publisher that declines to publish
// at all — a meeting with no date, which has nowhere to be filed — never reaches
// this package, so there is no "quarantined" here: that is a rule about the
// thing being published rather than about a note on disk, and it belongs to
// whichever context owns the rule.
type Outcome string

const (
	// OutcomePublished wrote a new note.
	OutcomePublished Outcome = "published"
	// OutcomeUnchanged found cappy's own note already rendered from exactly this
	// document. The second run over something nothing has changed.
	OutcomeUnchanged Outcome = "unchanged"
	// OutcomeUpdated rewrote cappy's territory in a note from a newer document.
	// Only a note whose territory is still exactly as cappy left it is rewritten,
	// which is what makes the common case work: a meeting publishes from its
	// recording alone, its transcript arrives on a later day, and the note the
	// operator finds has the words in it rather than a placeholder.
	OutcomeUpdated Outcome = "updated"
	// OutcomeStale found cappy's note rendered from an older document, and found
	// cappy's own territory in it changed since cappy wrote it. The note is left
	// alone: inside its own region cappy cannot tell its text from somebody
	// else's, so anything it did not write exactly is reported rather than
	// replaced. Writing *around* cappy's region is not this — okf's fence is
	// what made that distinction possible.
	OutcomeStale Outcome = "stale"
	// OutcomeResealed found cappy's note with a seal that no longer matches and
	// a territory that is nonetheless byte for byte what cappy would render now
	// — the operator made by hand the change the renderer later made (operator
	// decision of 2026-09-25). Only the seal is rewritten: the text is cappy's
	// own render, so nobody's words are in it to lose.
	OutcomeResealed Outcome = "resealed"
	// OutcomeForeign found a file under this name that cappy did not write, or
	// that belongs to something else.
	OutcomeForeign Outcome = "foreign"
	// OutcomeDuplicate found a second note carrying this thing's identity,
	// beside the one publishing kept. It is reported and never deleted or
	// rewritten: a meeting that absorbed another leaves both notes behind, and
	// which of them holds somebody's words is not something frontmatter says.
	OutcomeDuplicate Outcome = "duplicate"
)

// Outcomes is every outcome a publication can have, in no significant order.
//
// It exists so a context translating these into its own vocabulary can be held
// to covering all of them — the failure it prevents is a value added here and
// silently mapped to nothing by a caller that was written before it existed.
func Outcomes() []Outcome {
	return []Outcome{
		OutcomePublished,
		OutcomeUnchanged,
		OutcomeUpdated,
		OutcomeStale,
		OutcomeResealed,
		OutcomeForeign,
		OutcomeDuplicate,
	}
}

// Publication is one note's publication: where it may go, how a note already
// sitting there is recognised as this one's, and what to write.
//
// It is the whole of what a note store needs, and it names nothing about what is
// being published. That is the point of it: a meeting knows what a meeting is
// and a store knows what a compare-and-swap is, and neither has ever needed the
// other's vocabulary — the previous arrangement, in which the store took a
// domain.Meeting, is why the one publisher cappy has could only ever publish
// meetings.
type Publication struct {
	// Names are the object keys this note may take, in preference order. More
	// than one because two things can want the same name — a standup renamed
	// mid-series, two "Weekly sync"es on one Tuesday — and the second must take
	// an alternate rather than being dropped or clobbering the first.
	//
	// A name cappy already published this note under wins over a free one,
	// wherever in the list it sits. Taking the first free name instead would
	// publish a second note beside cappy's own whenever the order shifted.
	Names []string

	// IdentityKey is the frontmatter key carrying which thing a note is about,
	// and Identities is every token that thing has ever been known by.
	//
	// A set rather than one token, because a note records whichever token was
	// primary when it was written and which one that is can change afterwards —
	// a meeting gaining a transcript is exactly this. Matching against the whole
	// set is what stops cappy reading its own note as somebody else's.
	IdentityKey string
	Identities  []string

	// ClaimKey is a second frontmatter key, and Claims the values of it that
	// make a note this thing's although it records none of its identities. It
	// is how a thing adopts a note another assembly of it wrote: the publisher
	// states exactly which values are an assertion that the note is its own,
	// and the store matches them and infers nothing. Empty claims nothing.
	ClaimKey string
	Claims   []string

	// Note is what to write: its type, its publisher's vocabulary, its fields
	// and its body.
	Note Note
}

// Result is what publishing did, and where.
type Result struct {
	Outcome Outcome
	// Path is the note this outcome is about, in whatever spelling the store
	// gives a human — a filesystem path locally, a bucket URI when hosted.
	Path string
	// Duplicates is every other note carrying the same identity, each as its
	// own OutcomeDuplicate. Only the note at Path was written.
	Duplicates []Result
}
