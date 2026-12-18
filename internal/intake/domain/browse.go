package domain

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// ConversationKinds are the source kinds whose captures are a conversation:
// one message, or the notes of one huddle.
//
// Two of the six, and the exclusion is the decision rather than an oversight.
// A Teams transcript and a OneDrive recording are captures of a meeting, and a
// meeting is assembled into a document that `browse` already puts in front of
// a reader — projecting them here as loose artifacts would be a second, worse
// view of a corpus that already has one. A local file is whatever somebody
// handed cappy. What is left is exactly the corpus nothing else can read back:
// the messages and huddle notes that are captured, stored, and then projected
// by nothing.
//
// A kind earns a place here by being a conversation cappy captures and does
// not assemble, which is a statement about a capture path rather than about a
// vendor.
func ConversationKinds() []SourceKind {
	return []SourceKind{SourceKindHubSpot, SourceKindSlack}
}

// DocumentKinds are the source kinds whose captures are a document: a page,
// an item, a paper or an agent session, read by the corpus's library from the
// projection held beside its bytes. A local file is a
// document only where no meeting cites it, which the meeting
// context knows and this one does not, so the composition root says which
// (intake/app's DocumentProjector). Every other kind is a meeting's or a
// session's: see TestEveryKindHasOneProjection.
func DocumentKinds() []SourceKind {
	return []SourceKind{
		SourceKindLink,
		SourceKindZotero,
		SourceKindFeed,
		SourceKindLiterature,
		SourceKindLocalFile,
		SourceKindSessions,
	}
}

// SourceKinds is every kind cappy captures under.
//
// The list exists because the store is addressed per kind: a reader of the
// whole corpus has to ask for each one, and an enumeration written at a caller
// is the one that silently misses the seventh kind. It is not a taxonomy —
// ConversationKinds above is the only statement about what a kind *means*.
//
// SourceKindFeed and SourceKindLiterature are in, and public by no rule of
// their own: neither carries a participant, so a reader is answered them only
// where [search] public names them, as Zotero is.
func SourceKinds() []SourceKind {
	return []SourceKind{
		SourceKindLocalFile,
		SourceKindTeams,
		SourceKindOneDrive,
		SourceKindHubSpot,
		SourceKindSlack,
		SourceKindLink,
		SourceKindZotero,
		SourceKindFeed,
		SourceKindLiterature,
		SourceKindJamie,
		SourceKindSessions,
	}
}

// CopiedSources is which kinds a copy of hosted custody onto a workstation
// takes, in SourceKinds' order: every kind serve gives the reader, private
// ones included, or only what narrowed names where it is non-empty. A name
// that is no source is an error, since it would copy something other than
// what was written.
func CopiedSources(narrowed []string) ([]SourceKind, error) {
	for _, name := range narrowed {
		if !slices.Contains(SourceKinds(), SourceKind(name)) {
			return nil, fmt.Errorf("sources names %q, which is no capture source", name)
		}
	}
	var on []SourceKind
	for _, kind := range SourceKinds() {
		if len(narrowed) == 0 || slices.Contains(narrowed, string(kind)) {
			on = append(on, kind)
		}
	}
	return on, nil
}

// StoredCapture is one capture as a browser reads it back: the store's own
// address for the artifact, and the record beside it.
//
// The key and not the content hash. Two messages whose bytes are identical are
// two messages, so a hash does not identify a capture here the way a meeting
// document's hash identifies a meeting — and the key is what reads the bytes
// back, which is what a caller handed one wants it for.
type StoredCapture struct {
	Key    string
	Intake Intake
}

// CaptureRow is one stored capture with a legible name for it.
type CaptureRow struct {
	Key    string
	Label  string
	Intake Intake

	// Thread is the captured messages of the thread this capture is in, oldest
	// first and including this one — only what cappy holds, which is not
	// necessarily everything the source does. Empty where the capture is not a
	// message, or its bytes were not read.
	Thread []Message
	// ThreadID names the thread Thread is, as Words named it: what an
	// arrival selects the rows its message changes by. Empty where Thread is.
	ThreadID string
	// Unread is why this capture's bytes would not read, where they would not.
	// The row is kept: the record is fine, and a reader told where the bytes
	// are can go and look.
	Unread string
	// People is who the row is between, as internal/intake/app resolved it
	// from the record and the thread — the list's second line, where the
	// title the preview already states would be said twice.
	People People
	// Projection is the markdown cappy derived from a document's bytes, where
	// it holds one: the sealed note extract wrote, served as it is, or an
	// older shape's text alone. Empty for a conversation.
	Projection string
}

// Party is one person a row is between, as a source captured them: the name
// it gave, and the handle — a Slack user id — where it gave one. Both are
// kept, because a directory may know a person by either.
type Party struct {
	Name   string
	Handle string
}

// Captured is the party as the source wrote them: the name, or the handle
// where it gave none.
func (p Party) Captured() string {
	if p.Name != "" {
		return p.Name
	}
	return p.Handle
}

// People is who one row is between: who spoke, whom it went to, and — for
// Slack — the channel it was said in, as its id.
type People struct {
	From, To []Party
	In       string
}

// String is the people on one line, as a query is matched against them:
// "Ada, Grace → Alan in C0TRIALS", or the fact that nobody was named.
func (p People) String() string {
	names := func(parties []Party) string {
		out := make([]string, 0, len(parties))
		for _, party := range parties {
			out = append(out, party.Captured())
		}
		return strings.Join(out, ", ")
	}
	line := names(p.From)
	if len(p.To) > 0 {
		line = strings.TrimSpace(line + " → " + names(p.To))
	}
	if p.In != "" {
		line = strings.TrimSpace(line + " in " + p.In)
	}
	if line == "" {
		return "no source named anybody"
	}
	return line
}

// Newest keeps one capture per source locator — the source kind and the
// locator as the sidecar spells it — the one cappy took custody of last, so a
// message a source revised and --on-changed capture filed again is one row.
//
// A projection only: nothing is deleted or rewritten, and every capture stays
// in custody. The locator and not the bytes, because identical bytes under two
// locators are two messages; a tie on the instant keeps the later store key, so
// two browses of one store pick the same capture.
func Newest(stored []StoredCapture) []StoredCapture {
	type locator struct {
		kind SourceKind
		at   string
	}
	newest := map[locator]int{}
	kept := make([]StoredCapture, 0, len(stored))
	for _, capture := range stored {
		id := locator{capture.Intake.Source.Kind, capture.Intake.Source.Locator}
		i, seen := newest[id]
		if !seen {
			newest[id] = len(kept)
			kept = append(kept, capture)
			continue
		}
		held := kept[i]
		if capture.Intake.CapturedAt.After(held.Intake.CapturedAt) ||
			(capture.Intake.CapturedAt.Equal(held.Intake.CapturedAt) && capture.Key > held.Key) {
			kept[i] = capture
		}
	}
	return kept
}

// Corpus orders captures for a reader, newest first.
//
// Newest first. Nothing files this projection, so the only question is where a reader's eye should land, and a conversation corpus is
// read from the present backwards — the message somebody is looking for is far
// more often this week's than 2024's.
//
// A capture with no stated occurrence sorts on when cappy took custody, which
// is the only instant left and is honestly a different claim; the label says
// so by carrying no date.
func Corpus(stored []StoredCapture) []CaptureRow {
	rows := make([]CaptureRow, 0, len(stored))
	for _, capture := range stored {
		rows = append(rows, CaptureRow{
			Key:    capture.Key,
			Label:  capture.Intake.Label(),
			Intake: capture.Intake,
		})
	}

	sort.SliceStable(rows, func(i, j int) bool {
		left, right := rows[i].Intake.at(), rows[j].Intake.at()
		if !left.Equal(right) {
			return left.After(right)
		}
		// The store key, which is the only tiebreak two captures of one instant
		// have and is stable across runs — a corpus whose order moved between
		// two browses of the same store would be unreadable.
		return rows[i].Key < rows[j].Key
	})
	return rows
}

// Documents orders document captures for a reader, newest custody first:
// a page or a paper is found by when cappy took it, since what a source
// states of one — a publication date, an edit — is no occurrence at all.
func Documents(stored []StoredCapture) []CaptureRow {
	rows := Corpus(stored)
	sort.SliceStable(rows, func(i, j int) bool {
		left, right := rows[i].Intake.CapturedAt, rows[j].Intake.CapturedAt
		if !left.Equal(right) {
			return left.After(right)
		}
		return rows[i].Key < rows[j].Key
	})
	return rows
}

// at is the instant a capture is ordered by: when the source says it happened,
// or failing that when cappy took custody of it.
func (i Intake) at() time.Time {
	if !i.Association.OccurredAt.IsZero() {
		return i.Association.OccurredAt
	}
	return i.CapturedAt
}

// Label is the legible name for one capture: when it happened, and the closest
// thing the source gave it to a title.
//
// A projection and never an identity. The locator stands in where there is no
// title, because a Slack message has none and never will — synthesising one
// from the first line of the bytes is exactly what the connectors refuse to do
// on capture, and a browser doing it instead would put cappy's guess in front
// of a reader as though Slack had said it.
//
// Rendered in UTC, and the times are in the label rather than only in the
// detail pane: a channel holds many messages a day, so a date alone would draw
// a screen of rows that differ in nothing a reader can see.
func (i Intake) Label() string {
	parts := make([]string, 0, 2)
	if stamp := i.Stamp(); stamp != "" {
		parts = append(parts, stamp)
	}
	if title := strings.Join(strings.Fields(i.Association.Title), " "); title != "" {
		parts = append(parts, title)
	} else {
		parts = append(parts, i.Source.Locator)
	}
	return strings.Join(parts, " ")
}

// Stamp is the label's date and time: when the source says this happened, or
// nothing where it stated no instant.
func (i Intake) Stamp() string {
	at := i.Association.OccurredAt
	if at.IsZero() {
		return ""
	}
	layout := "2006-01-02 15:04"
	if i.Association.OccurredAtPrecision == DatePrecisionDate {
		layout = "2006-01-02"
	}
	return at.UTC().Format(layout)
}

// Terms is what a browse query asks for: whitespace-separated, each one a
// requirement.
//
// Every term must match, which is fzf's rule: a reader narrowing a corpus
// types the next word expecting fewer rows, and an "any term" filter grows the
// list instead.
func Terms(query string) []string { return strings.Fields(strings.ToLower(query)) }
