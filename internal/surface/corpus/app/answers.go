// Package app is cappy's corpus surface: `cappy-corpus corpus search`, one document
// by its locator, and the list of what may be fetched, answered over REST here, started by
// `cappy-corpus serve`.
//
// It is a driving adapter with no inbound edges, like every surface. What
// lives here is the one port both surfaces read through, the answers both
// give, the REST routing table, and the identity gate; the listener, its bind
// and its drain are the composition root's.
//
// # What it can reach, and who decides
//
// Two scopes, and the listener decides which by whether it was given an
// Identifier. Without one nobody is known, and the corpus is the public scope
// alone: the capture sources config.toml's [search] public names, bound to
// loopback. With one, every request is verified before any route runs
// (Identified), and the corpus is what that reader may read: the public
// sources, and every meeting and conversation whose roster carries the
// reader's address — access derived from the attendee list (meeting/domain's
// MayRead). Corpus has no method taking a scope, a source, a path or a
// reader, so nothing a request's query or body carries can widen what is
// read: the reader arrives only in the context, from a verified credential.
//
// # The page's script
//
// The page may carry a small amount of plain JavaScript, as progressive
// enhancement only (the operator's 2026-10-17 decision, reversing a page with
// none): every view still renders and works without it, filters and state
// stay in URL parameters, and there is no framework, no build step and no
// third-party script. It is one embedded file, page.js, served from the
// page's own listener and loaded by one deferred <script src>; the CSP adds
// script-src 'self', and connect-src 'self' for the query line's palette to
// read DiscoveryPath, so an inline script is still refused, captured
// markdown's script is still stripped before it is drawn, and the script
// reaches no origin but the page's own.
package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	queryapp "github.com/morris-frank/cappy/internal/query/app"

	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// Scope is the scope a search answers when nobody is known, named in every
// search payload so a reader never has to infer which corpus a hit came
// from; ScopeReadable is the other.
const Scope = "public"

// resultVersion versions the payloads inside the console envelope.
const resultVersion = 1

// Hit is one search result, the shape `cappy-corpus corpus search` answers with;
// Marks are the byte spans of Line holding each query word.
type Hit struct {
	Source  string `json:"source"`
	Title   string `json:"title"`
	Locator string `json:"locator"`
	Line    string `json:"line"`
	Marks   []Mark `json:"marks,omitempty"`
}

// Mark is the bytes [Start, End) of a Hit's Line.
type Mark struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// Piece is a run of a Hit's Line, Marked where it holds a query word.
type Piece struct {
	Text   string
	Marked bool
}

// Pieces is h's Line cut at its marks, for the page to highlight; a mark
// outside the line, or out of order, is dropped rather than trusted.
//
// A Slack message's line is drawn as slackText reads it, never its ids, and
// without its emphasis marks: a mark touching one of its tokens or emphasised
// runs covers the whole of it, so each lies in one piece and reads there. A captured message's heading line,
// its subject or a sender's, is drawn as messageSnippet reads it, whole.
func (h Hit) Pieces() []Piece {
	marks := h.Marks
	slack := h.Source == "slack"
	if (slack || h.Source == "hubspot") && strings.HasPrefix(h.Line, "#") {
		if text := messageSnippet(h.Line, nil, slack); text != "" {
			return []Piece{{Text: text, Marked: len(marks) > 0}}
		}
		return nil
	}
	if slack {
		marks = slices.Clone(marks)
		tokens := slackMarkup.FindAllStringIndex(h.Line, -1)
		for _, run := range emphasis {
			tokens = append(tokens, run.FindAllStringIndex(h.Line, -1)...)
		}
		for _, token := range tokens {
			for i, mark := range marks {
				if mark.Start < token[1] && mark.End > token[0] {
					marks[i] = Mark{Start: min(mark.Start, token[0]), End: max(mark.End, token[1])}
				}
			}
		}
	}
	var pieces []Piece
	at := 0
	for _, mark := range marks {
		if mark.Start < at || mark.End > len(h.Line) || mark.Start >= mark.End {
			continue
		}
		if mark.Start > at {
			pieces = append(pieces, Piece{Text: h.Line[at:mark.Start]})
		}
		pieces = append(pieces, Piece{Text: h.Line[mark.Start:mark.End], Marked: true})
		at = mark.End
	}
	if at < len(h.Line) {
		pieces = append(pieces, Piece{Text: h.Line[at:]})
	}
	if slack {
		for i := range pieces {
			pieces[i].Text = plainEmphasis(slackText(pieces[i].Text, nil))
		}
	}
	return pieces
}

// Document is one document whole: its markdown is what the terminal's
// browser prints for it. Metadata is a meeting's, and nil on anything else.
type Document struct {
	Source   string    `json:"source"`
	Title    string    `json:"title"`
	Locator  string    `json:"locator"`
	Markdown string    `json:"markdown"`
	Metadata *Metadata `json:"metadata,omitempty"`
	// Citation is a Zotero item's or a paper's reference (library.go).
	Citation *Citation `json:"citation,omitempty"`
	// Session is an agent session's counted facts, where the index holds
	// only its lead; nil reads them off Markdown.
	Session *SessionFacts `json:"-"`
	// From is a captured message's sender as its capture's participants
	// name them, where the index's lead predates the note's sender heading.
	From string `json:"-"`
}

// Metadata is what a meeting's record says about it beside its words: the
// date and what it rests on, the attendees by handle, the sources, and the
// kind of claim the meeting document is. DateClaim is the date's own claim,
// the one value here whose kind varies from meeting to meeting. SummaryBy is
// the source whose capture carried the summary, cappy writing none, and
// Inputs the content hashes of the captures the document was assembled from,
// its provenance block's.
type Metadata struct {
	Date       string           `json:"date,omitempty"`
	DateSource string           `json:"dateSource,omitempty"`
	DateClaim  provenance.Claim `json:"dateClaim,omitempty"`
	// Time is the meeting's clock time, HH:MM in the operator's zone, empty
	// at date precision: a time never synthesised.
	Time string `json:"time,omitempty"`
	// Approximate is a Time measured near the start rather than at it.
	Approximate bool `json:"approximate,omitempty"`
	// NeedsTranscript is a meeting holding a recording whose transcript has
	// not arrived yet.
	NeedsTranscript bool     `json:"needsTranscript,omitempty"`
	Participants    []string `json:"participants,omitempty"`
	Sources         []string `json:"sources,omitempty"`
	// Holds is what cappy holds of the meeting, meeting/domain's Holdings:
	// transcript, audio, video or recording, each only where it is held, and
	// nil where nothing is or the index predates it, never read as absent.
	Holds     []string         `json:"holds,omitempty"`
	Claim     provenance.Claim `json:"claim"`
	SummaryBy string           `json:"summaryBy,omitempty"`
	Inputs    []string         `json:"inputs,omitempty"`
	// Attribution is the meeting read model's matrix, nil where no list
	// names anybody or the index predates it.
	Attribution *meetingapp.AttributionMatrix `json:"attribution,omitempty"`
	// Named is whom the filer of a transcript filed through serve's page
	// named with it, where no source stated an attendee list: their naming,
	// asserted or a model's they confirmed, and never Participants, so it
	// grants no reader anything.
	Named *meetingapp.FilerNamed `json:"named,omitempty"`
	// Origin is the source label a transcript's filer recorded as its
	// origin, OriginGranular where Granular filed it: the filer's claim,
	// drawn beside Sources and never one of them, and granting nothing.
	Origin string `json:"origin,omitempty"`
	// Excluded is set only under serve --excluded, on a meeting an exclude
	// in force hides from every other reader.
	Excluded *Exclusion `json:"excluded,omitempty"`
}

// Person is one of a meeting's people as its page draws them: Label their
// name or handle, Evidence the strongest list that names them — "attendee"
// the attendee list, "speaker" a handle the transcript names as speaking,
// "heard" a bare name it does that matches nobody, "filer" the filer's naming
// alone — Says that in words, and Participant the handle a participant
// filter reads, only for an attendee who has one.
type Person struct {
	Label, Evidence, Says, Participant string
}

// People is everyone the attendee list, the attribution matrix and the
// filer name, once each by handle or else by name, strongest evidence first;
// the filer's naming of one already drawn under the same word is said beside it.
func (m *Metadata) People() []Person {
	var people []Person
	seen := map[string]int{}
	add := func(handle, name, evidence, says string) {
		key := strings.ToLower(cmp.Or(handle, name))
		if at, ok := seen[key]; ok || key == "" {
			if ok && evidence == "filer" {
				people[at].Says += "; also named by the filer"
			}
			return
		}
		seen[key] = len(people)
		person := Person{Label: cmp.Or(name, handle), Evidence: evidence, Says: says}
		if evidence == "attendee" {
			person.Participant = handle
		}
		people = append(people, person)
	}
	if m.Attribution != nil {
		for _, p := range m.Attribution.People {
			spoke := p.Spoke == meetingapp.MarkYes || p.NamedAsSpeaker == meetingapp.MarkYes
			switch {
			case p.Invited == meetingapp.MarkYes && spoke && p.MatchedBy != "":
				add(p.Handle, p.Name, "attendee", "On the attendee list, and heard speaking, the transcript's name matched by "+string(p.MatchedBy))
			case p.Invited == meetingapp.MarkYes && spoke:
				add(p.Handle, p.Name, "attendee", "On the attendee list, and heard speaking")
			case p.Invited == meetingapp.MarkYes:
				add(p.Handle, p.Name, "attendee", "On the attendee list")
			case spoke && p.Handle != "":
				add(p.Handle, p.Name, "speaker", "Heard speaking, matched by handle; not on the attendee list")
			case spoke:
				add("", p.Name, "heard", "A speaker's name in the transcript, matched to nobody")
			}
		}
	}
	for _, handle := range m.Participants {
		add(handle, "", "attendee", "On the attendee list")
	}
	if m.Named != nil {
		for _, name := range m.Named.People {
			add("", name, "filer", "Named by the filer alone: not an attendee, granting nothing")
		}
	}
	rank := map[string]int{"attendee": 0, "speaker": 1, "heard": 2, "filer": 3}
	slices.SortStableFunc(people, func(a, b Person) int { return rank[a.Evidence] - rank[b.Evidence] })
	return people
}

// withNames draws an attendee people knows only by handle by the name the
// other listed meetings (all a reader may read) most often pair with it, the
// earlier name on a tie. The match is derived, never this meeting's list, so
// its Says names the handle and how many meetings gave the name; the link
// still reads the handle.
func withNames(people []Person, locator string, listed []Entry) []Person {
	for i, p := range people {
		if p.Participant == "" || p.Label != p.Participant {
			continue
		}
		best, n := nameByAddress(p.Participant, locator, listed)
		if best == "" {
			continue
		}
		meetings := "meeting"
		if n != 1 {
			meetings += "s"
		}
		people[i].Label = best
		people[i].Says = strings.Replace(p.Says, "On the attendee list", "On the attendee list as "+p.Participant, 1) +
			fmt.Sprintf("; the name is matched by address from %d other %s", n, meetings)
	}
	return people
}

// nameByAddress is the name listed meetings other than locator most often
// pair with address, the earlier on a tie, and how many do; "" where none.
func nameByAddress(address, locator string, listed []Entry) (string, int) {
	counts := map[string]int{}
	for _, e := range listed {
		if name, ok := e.Names[strings.ToLower(address)]; ok && e.Locator != locator {
			counts[name]++
		}
	}
	return mostNamed(counts)
}

// namesByAddress is nameByAddress's name for every address entries pair
// with one, counted in one pass: a menu names thousands of addresses, and
// a pass over entries for each cost a page seconds.
func namesByAddress(entries []Entry) map[string]string {
	counts := map[string]map[string]int{}
	for _, e := range entries {
		for address, name := range e.Names {
			if counts[address] == nil {
				counts[address] = map[string]int{}
			}
			counts[address][name]++
		}
	}
	names := make(map[string]string, len(counts))
	for address, c := range counts {
		names[address], _ = mostNamed(c)
	}
	return names
}

// mostNamed is the name counts holds most, the earlier on a tie, and how
// many times; "" where it holds none.
func mostNamed(counts map[string]int) (string, int) {
	best, n := "", 0
	for name, c := range counts {
		if c > n || c == n && name < best {
			best, n = name, c
		}
	}
	return best, n
}

// samePeople is entries with each person they name written one way, so a
// participant filter finds one person once: an address lowercased, and every
// spelling of one person (personKeys) as their address where they have one,
// else as their fullest name. The join is inferred, never recorded: a typed
// spelling still finds its person (spelled).
func samePeople(entries []Entry) []Entry {
	person, named := personKeys(entries)
	out := make([]Entry, len(entries))
	for i, e := range entries {
		e.inferred, e.person = named, person
		var participants []string
		for _, p := range e.Participants {
			if person(p) != p {
				e.spelled = append(slices.Clone(e.spelled), p)
			}
			if p = person(p); !slices.Contains(participants, p) {
				participants = append(participants, p)
			}
		}
		if e.Participants != nil {
			e.Participants = participants
		}
		var others []string
		for _, o := range e.Others {
			if was := o; person(o) != was {
				e.spelled = append(slices.Clone(e.spelled), was)
			}
			if o = person(o); !slices.Contains(e.Participants, o) && !slices.Contains(others, o) {
				others = append(others, o)
			}
		}
		e.Others = others
		out[i] = e
	}
	return out
}

// personKeys joins the spellings entries give one person, and returns how
// each is written and, by address, the name an address only a spelling
// joined goes by. Only obvious joins are made, each to exactly one person:
// a source's pairing of a name with an address (a one-word name with only
// one); a name's case, accents, "Surname, Given" order and a trailing
// "(…)" or "| …"; a full name's words cut short (Bram St); an address's
// local part spelling a full name (wilma.wren@); and a bare first name or
// local part only one known full name begins with.
func personKeys(entries []Entry) (func(string) string, map[string]string) {
	j := collectSpellings(entries)
	j.pairAddresses()
	j.joinShortNames()
	j.joinLocalParts()
	j.joinFirstNames()
	return j.written()
}

// personJoin is the people personKeys joins: a union-find over spellings'
// keys (find, union), the spellings each key was seen as, and the addresses a
// source pairs with each name.
type personJoin struct {
	parent    map[string]string
	spellings map[string]map[string]int // key -> spelling -> count
	paired    map[string][]string       // name key -> the addresses paired with it
	pairs     map[string]map[string]int // address -> name key -> how many lists pair them
	keys      []string                  // spellings' keys, sorted
	fullKeys  []string                  // the keys that are full names (fullName)
	wordsOf   map[string][]string       // a full name's words
}

func (j *personJoin) find(k string) string {
	if p, ok := j.parent[k]; ok && p != k {
		j.parent[k] = j.find(p)
		return j.parent[k]
	}
	j.parent[k] = k
	return k
}

func (j *personJoin) union(a, b string) { j.parent[j.find(a)] = j.find(b) }

// see counts one spelling of a person, and returns its key.
func (j *personJoin) see(written string) string {
	key := personKey(written)
	if key == "" {
		return ""
	}
	j.find(key)
	if j.spellings[key] == nil {
		j.spellings[key] = map[string]int{}
	}
	j.spellings[key][written]++
	return key
}

// collectSpellings sees every spelling entries give a person, and each name a
// source pairs with an address.
func collectSpellings(entries []Entry) *personJoin {
	j := &personJoin{parent: map[string]string{}, spellings: map[string]map[string]int{}, paired: map[string][]string{}, pairs: map[string]map[string]int{}, wordsOf: map[string][]string{}}
	see, paired, pairs := j.see, j.paired, j.pairs
	for _, e := range entries {
		for _, p := range e.Participants {
			see(p)
		}
		for _, o := range slices.Concat(e.Others, e.spelled) {
			see(o)
		}
		for address, name := range e.Names {
			see(address)
			key, address := see(name), strings.ToLower(address)
			if key == "" {
				continue
			}
			if pairs[address] == nil {
				pairs[address] = map[string]int{}
			}
			pairs[address][key]++
			if !slices.Contains(paired[key], address) {
				paired[key] = append(paired[key], address)
			}
		}
	}
	j.keys = slices.Sorted(maps.Keys(j.spellings))
	// Each key's words and whether it is a full name, once: the joins compare
	// every full name with every other.
	for _, k := range j.keys {
		if j.fullName(k) {
			j.fullKeys, j.wordsOf[k] = append(j.fullKeys, k), strings.Fields(k)
		}
	}
	return j
}

// pairAddresses joins a name to the addresses sources pair it with: a
// one-word name with only one.
func (j *personJoin) pairAddresses() {
	for _, name := range j.keys {
		if addresses := j.paired[name]; len(addresses) == 1 || len(addresses) > 1 && strings.Contains(name, " ") {
			for _, a := range addresses {
				if mostPaired(j.pairs[a]) == name { // not a list's slip (another's account, a mistyped row)
					j.union(name, a)
				}
			}
		}
	}
}

// fullName is whether k is a key some spelling writes as a name of several
// words, each capitalised but a particle, not a phrase a summary wrote
// ("Bram reinforced").
func (j *personJoin) fullName(k string) bool {
	if strings.Contains(k, "@") || len(strings.Fields(k)) < 2 {
		return false
	}
	for s := range j.spellings[k] {
		if capitalised(bareName(s)) {
			return true
		}
	}
	return false
}

// joinShortNames joins a full name cut short to the one it shortens.
func (j *personJoin) joinShortNames() {
	find, wordsOf := j.find, j.wordsOf
	for _, short := range j.fullKeys {
		words := wordsOf[short]
		var to []string
		for _, long := range j.fullKeys {
			if lw := wordsOf[long]; long != short && len(lw) == len(words) && prefixes(words, lw) && !slices.Contains(to, find(long)) {
				to = append(to, find(long))
			}
		}
		if len(to) == 1 {
			j.union(short, to[0])
		}
	}
}

// joinLocalParts joins an address to the full name its local part spells.
func (j *personJoin) joinLocalParts() {
	for _, k := range j.keys {
		if local, _, ok := strings.Cut(k, "@"); ok {
			if name := strings.Join(strings.FieldsFunc(local, func(r rune) bool { return r == '.' || r == '_' || r == '-' }), " "); strings.Contains(name, " ") {
				if _, known := j.spellings[name]; known {
					j.union(k, name)
				}
			}
		}
	}
}

// joinFirstNames joins a bare first name, or local part, to the one full
// name it begins, and a bare first name with no full name to its address.
func (j *personJoin) joinFirstNames() {
	find := j.find
	byFirst := map[string][]string{} // a full name's first word -> the people it names
	for _, k := range j.fullKeys {
		if words := j.wordsOf[k]; !slices.Contains(byFirst[words[0]], find(k)) {
			byFirst[words[0]] = append(byFirst[words[0]], find(k))
		}
	}
	named := map[string]bool{} // the people some full name already names
	for _, people := range byFirst {
		for _, p := range people {
			named[p] = true
		}
	}
	for _, k := range j.keys {
		first, _, address := strings.Cut(k, "@")
		if strings.ContainsAny(first, " ._-") || !address && strings.Contains(k, " ") || named[find(k)] {
			continue
		}
		if to := byFirst[first]; len(to) == 1 {
			j.union(k, to[0])
		} else if len(to) == 0 && address {
			if _, known := j.spellings[first]; known && len(j.paired[first]) == 0 {
				j.union(first, k)
			}
		}
	}
}

// written chooses how each person is written: as their most-seen address,
// else their most-seen fullest name; an address is said by the name it was
// joined to.
func (j *personJoin) written() (func(string) string, map[string]string) {
	spellings, find, keys := j.spellings, j.find, j.keys
	written, said := map[string]string{}, map[string]string{}
	best := map[string]string{}
	better := func(a, b string) bool { // spelling a over b as the person's
		aa, ba := strings.Contains(a, "@"), strings.Contains(b, "@")
		if aa != ba {
			return aa
		}
		if aw, bw := len(strings.Fields(a)), len(strings.Fields(b)); aw != bw {
			return aw > bw
		}
		ac, bc := spellings[personKey(a)][a], spellings[personKey(b)][b]
		if aa && ac != bc {
			return ac > bc // an address by use
		}
		if len(a) != len(b) {
			return len(a) > len(b) // a name by its surname whole, accents kept
		}
		if ac != bc {
			return ac > bc
		}
		return a < b
	}
	name := map[string]string{}
	for _, k := range keys {
		root := find(k)
		for s := range spellings[k] {
			if strings.Contains(s, "@") {
				s = strings.ToLower(s)
			}
			if b, ok := best[root]; !ok || better(s, b) {
				best[root] = s
			}
			if !strings.Contains(s, "@") {
				if n, ok := name[root]; !ok || better(s, n) {
					name[root] = s
				}
			}
		}
	}
	for _, k := range keys {
		written[k] = best[find(k)]
		if a := written[k]; strings.Contains(a, "@") && name[find(k)] != "" {
			said[a] = name[find(k)]
		}
	}
	return func(v string) string {
		if w, ok := written[personKey(v)]; ok {
			return w
		}
		if strings.Contains(v, "@") {
			return strings.ToLower(v)
		}
		return v
	}, said
}

// personKey is how a spelling of a person compares: an address lowercased;
// a name lowercased, its accents and a trailing "(…)" or "| …" dropped,
// "Surname, Given" turned, titles and generational suffixes dropped. A
// placeholder speaker never reaches it: meetingapp.Attribution counts those.
func personKey(v string) string {
	v = strings.TrimSpace(v)
	if strings.Contains(v, "@") {
		return strings.ToLower(v)
	}
	return unaccented.Replace(strings.ToLower(bareName(v)))
}

// bareName is a name in "Given Surname" order, without a trailing "(…)" or
// "| …", titles or generational suffixes, its case kept.
func bareName(v string) string {
	v, _, _ = strings.Cut(v, "|")
	if i := strings.Index(v, "("); i > 0 {
		v = v[:i]
	}
	if surname, given, ok := strings.Cut(v, ","); ok {
		v = given + " " + surname
	}
	var words []string
	for _, w := range strings.Fields(v) {
		switch strings.ToLower(strings.Trim(w, ".")) {
		case "dr", "prof", "ii", "iii", "jr", "sr":
			continue
		}
		words = append(words, w)
	}
	return strings.Join(words, " ")
}

// mostPaired is the name key lists pair an address with most, the first in
// order on a tie.
func mostPaired(names map[string]int) string {
	best, n := "", 0
	for _, k := range slices.Sorted(maps.Keys(names)) {
		if names[k] > n {
			best, n = k, names[k]
		}
	}
	return best
}

var unaccented = strings.NewReplacer("ä", "a", "ö", "o", "ü", "u", "ß", "ss", "á", "a", "à", "a", "â", "a", "ã", "a", "é", "e", "è", "e", "ê", "e", "ë", "e", "í", "i", "ì", "i", "î", "i", "ï", "i", "ó", "o", "ò", "o", "ô", "o", "õ", "o", "ú", "u", "ù", "u", "û", "u", "ç", "c", "ñ", "n", "ø", "o", "å", "a")

// capitalised is whether each of name's words begins with a capital, a
// lowercase particle (von, di, …) aside.
func capitalised(name string) bool {
	for _, w := range strings.Fields(name) {
		switch w {
		case "von", "van", "der", "den", "de", "di", "da", "du", "la", "le", "zu", "y":
			continue
		}
		if r, _ := utf8.DecodeRuneInString(w); !unicode.IsUpper(r) {
			return false
		}
	}
	return true
}

// prefixes is whether each of short's words begins the same word of long,
// each at least two letters.
func prefixes(short, long []string) bool {
	for i, w := range short {
		if len(w) < 2 || !strings.HasPrefix(long[i], strings.TrimSuffix(w, ".")) {
			return false
		}
	}
	return true
}

// Exclusion is why a meeting is hidden: Tag the word drawn on it
// ("deleted" where its source withdrew it, "excluded" otherwise) and Reason
// the exclude's own.
type Exclusion struct {
	Tag    string `json:"tag"`
	Reason string `json:"reason"`
}

// OriginGranular is the one Origin a meeting carries, meeting/app's.
const OriginGranular = meetingapp.OriginGranular

// Entry is one document as a listing names it: what fetch takes, without the
// markdown fetch answers with. Date and Participants are its Metadata's,
// empty where it has none, so a listing can be filtered and drawn on a
// calendar without fetching every document.
type Entry struct {
	Source       string   `json:"source"`
	Title        string   `json:"title"`
	Locator      string   `json:"locator"`
	Date         string   `json:"date,omitempty"`
	Participants []string `json:"participants,omitempty"`
	// Named is how many people its Metadata's Named holds: a filer's
	// naming, counted apart from Participants.
	Named int `json:"named,omitempty"`
	// Others is everyone else its People name — heard speaking, or named by
	// the filer — whom a participant filter finds too, granting nothing.
	Others []string `json:"-"`
	// Names is the name its attribution pairs with each handle, by handle
	// lowercased, for withNames.
	Names map[string]string `json:"-"`
	// spelled are the spellings samePeople wrote as another, which a typed
	// participant: still finds; inferred is the name it joined each address
	// to, for an address no list pairs with one.
	spelled  []string
	inferred map[string]string
	// person is how samePeople writes a spelling, so a participant: of any
	// spelling finds every entry of its person; nil before it ran.
	person func(string) string
	// Sources and Origin are a meeting's Metadata's, every source label it
	// draws beside Source, its first; source: narrows by any of them.
	Sources []string `json:"sources,omitempty"`
	Origin  string   `json:"origin,omitempty"`
	// Holds is a meeting's Metadata's: what cappy holds of it.
	Holds []string `json:"holds,omitempty"`
	// DateClaim, Time and NeedsTranscript are a meeting's Metadata's, for a
	// calendar to draw how its date was established.
	DateClaim       provenance.Claim `json:"dateClaim,omitempty"`
	Time            string           `json:"time,omitempty"`
	Approximate     bool             `json:"approximate,omitempty"`
	NeedsTranscript bool             `json:"needsTranscript,omitempty"`
	// Excluded is a meeting's Metadata's.
	Excluded *Exclusion `json:"excluded,omitempty"`
	// Excerpt is a conversation's first paragraph of words, a paper's
	// abstract or a feed entry's summary, shortened; a meeting has none.
	Excerpt  string    `json:"excerpt,omitempty"`
	Citation *Citation `json:"citation,omitempty"`
	// written is a Slack excerpt as written where a mention in it is one its
	// own note never names, for a listing to name from the corpus (named).
	written string
	// Held is how many of a Slack thread's messages cappy holds, 0 where its
	// markdown states none.
	Held int `json:"held,omitempty"`
	// ChannelName is a Slack message's channel as its note names it, "#name
	// (C…)" where Slack's directory knew it, and SourceURL where its note
	// says the source keeps it.
	ChannelName string `json:"-"`
	SourceURL   string `json:"sourceUrl,omitempty"`
	// From is who sent a captured message as its note's heading names them
	// (sender), "" where it names nobody.
	From string `json:"from,omitempty"`
	// Icon is the host whose held icon the page draws on a feed entry's
	// publication badge, and
	// PublicationTitle the title its feed gave itself, set by the page alone
	// (withIcons).
	Icon             string `json:"-"`
	PublicationTitle string `json:"-"`
	// Sorted, Topic and TopicModel are a feed entry's topic as a model sorted
	// it, set by the page alone (withTopics): Sorted false is not yet sorted,
	// unknown, and Sorted with no Topic is sorted under none.
	Sorted     bool   `json:"-"`
	Topic      *Topic `json:"-"`
	TopicModel string `json:"-"`
	// Session and Duration are an agent session's turns and size, and how
	// long it ran ("" unknown). StartedAt and EndedAt preserve the exact
	// RFC3339 boundaries a listing client needs beside the day in Date.
	Session   *SessionFacts `json:"session,omitempty"`
	Duration  string        `json:"-"`
	StartedAt string        `json:"startedAt,omitempty"`
	EndedAt   string        `json:"endedAt,omitempty"`
	// Agent, Models and Repository are a session's harness, the models it
	// answered under and its repository, as its Filter menu offers them.
	Agent, Repository string   `json:"-"`
	Models            []string `json:"-"`
}

// Entry is the document as a listing names it. A conversation has no
// Metadata, so its date is the day its note's frontmatter says it occurred,
// none where the source stated no day, and never the day it was captured.
func (d Document) Entry() Entry {
	entry := Entry{Source: d.Source, Title: d.Title, Locator: d.Locator}
	if m := d.Metadata; m != nil {
		entry.Date, entry.Participants = m.Date, m.Participants
		if m.Named != nil {
			entry.Named = len(m.Named.People)
		}
		for _, person := range m.People() {
			if person.Participant == "" {
				entry.Others = append(entry.Others, person.Label)
			}
		}
		if m.Attribution != nil {
			for _, p := range m.Attribution.People {
				if p.Handle != "" && p.Name != "" && !strings.EqualFold(p.Handle, p.Name) {
					if entry.Names == nil {
						entry.Names = map[string]string{}
					}
					entry.Names[strings.ToLower(p.Handle)] = p.Name
				}
			}
		}
		entry.Sources, entry.Origin, entry.Holds = m.Sources, m.Origin, m.Holds
		entry.DateClaim, entry.Time, entry.Approximate, entry.NeedsTranscript = m.DateClaim, m.Time, m.Approximate, m.NeedsTranscript
		entry.Excluded = m.Excluded
		return entry
	}
	body := withoutFrontmatter(d.Markdown)
	fields := frontmatter(d.Markdown[:len(d.Markdown)-len(body)])
	entry.Date = frontmatterValue(fields, "date")
	started, _ := time.Parse(time.RFC3339, frontmatterValue(fields, "startedAt"))
	if entry.Date == "" && !started.IsZero() {
		entry.Date = started.UTC().Format(time.DateOnly)
	}
	if d.Source == sessionSource {
		if entry.Session = d.Session; entry.Session == nil {
			entry.Session = SessionFactsOf(d.Markdown)
		}
		entry.StartedAt = frontmatterValue(fields, "startedAt")
		entry.EndedAt = frontmatterValue(fields, "endedAt")
		ended, _ := time.Parse(time.RFC3339, frontmatterValue(fields, "endedAt"))
		entry.Duration = duration(started, ended)
		if harness := frontmatterValue(fields, "agent"); harness != "" {
			entry.Agent = harnessName(harness)
		}
		entry.Models, entry.Repository = modelNames(frontmatterValue(fields, "model")), frontmatterValue(fields, "repository")
		// Who it ran for is its one participant, so ?participant= finds an owner's sessions.
		if owner := frontmatterValue(fields, "owner"); owner != "" {
			entry.Participants = []string{owner}
		}
	}
	entry.Held, _ = strconv.Atoi(frontmatterValue(fields, "threadHeld"))
	entry.ChannelName, entry.SourceURL = frontmatterValue(fields, "channel"), frontmatterValue(fields, "sourceUrl")
	entry.Excerpt, entry.Citation = excerpt(d.Markdown), d.Citation
	entry.From = cmp.Or(sender(body), d.From)
	if d.Source == "slack" {
		names := slackUsers(d.Markdown)
		// Kept as written where a mention is unnamed here, for the listing to read again (named).
		if labelled := slackLabelled(entry.Excerpt, names); strings.Contains(labelled, "<@") {
			entry.written = labelled
		}
		entry.Excerpt = slackText(entry.Excerpt, names)
	}
	if people := frontmatterValue(fields, "participants"); people != "" {
		entry.Participants = strings.Split(people, "; ") // frontmatter's join
	}
	if d.Source == "feed" {
		entry.Title = cmp.Or(noteTitle(d.Markdown[:len(d.Markdown)-len(body)]), entry.Title)
	}
	return entry
}

// Lead is as much of markdown as Entry reads, its frontmatter block, a
// message's sender heading and its excerpt, so an index can hold a
// document's entry without its words.
func Lead(markdown string) string {
	body := withoutFrontmatter(markdown)
	lead := markdown[:len(markdown)-len(body)]
	if heading := senderHeading(body); heading != "" {
		lead += heading + "\n\n"
	}
	return lead + excerpt(markdown) + "\n"
}

// senderHeading is the heading a captured message's note opens the message
// with after its subject's, "## Ada, 2026-06-20 07:15:02 UTC"
// (note.CaptureNote's); "" where the body opens on anything else.
func senderHeading(body string) string {
	for line := range strings.Lines(body) {
		line = strings.TrimSpace(okf.TrimFence(line))
		if line == "" || strings.HasPrefix(line, "# ") {
			continue
		}
		at := strings.LastIndex(line, ", ")
		if !strings.HasPrefix(line, "## ") || at < 0 {
			return ""
		}
		if _, err := time.Parse("2006-01-02 15:04:05 MST", line[at+2:]); err != nil {
			return ""
		}
		return line
	}
	return ""
}

// sender is who senderHeading names, "" where the source named nobody.
func sender(body string) string {
	heading := senderHeading(body)
	if heading == "" {
		return ""
	}
	who := heading[len("## "):strings.LastIndex(heading, ", ")]
	if who == "no source named the sender" {
		return ""
	}
	return who
}

// slackUser is a message heading naming its sender by Slack's directory,
// "## Ada (U0ADA), 2026-06-20 07:15:02 UTC" (note.CaptureNote's author).
var slackUser = regexp.MustCompile(`(?m)^#{2,3} (.+) \(([UW][A-Z0-9]+)\), \d{4}-`)

// slackUsers is each Slack id markdown's headings name, by the name the
// directory gave it.
func slackUsers(markdown string) map[string]string {
	names := map[string]string{}
	for _, m := range slackUser.FindAllStringSubmatch(markdown, -1) {
		names[m[2]] = m[1]
	}
	return names
}

// slackMarkup is one of Slack's angle-bracketed tokens: a mention, a
// channel, a special mention or a link, its label after "|".
var slackMarkup = regexp.MustCompile(`<([^<>\s|]+)(?:\|([^<>]*))?>`)

// slackLabelled is text with each bare mention names holds labelled with its
// name, `<@U0ADA|Ada>`, the rest left as written for slackText.
func slackLabelled(text string, names map[string]string) string {
	return slackMarkup.ReplaceAllStringFunc(text, func(token string) string {
		m := slackMarkup.FindStringSubmatch(token)
		if name := names[strings.TrimPrefix(m[1], "@")]; strings.HasPrefix(m[1], "@") && m[2] == "" && name != "" {
			return "<" + m[1] + "|" + name + ">"
		}
		return token
	})
}

// slackText is a Slack message's text as a reader reads it: a mention as the
// name the note holds for it, else "@member", a member nobody named; a channel or link as its
// label, a bare link as its address; a common emoji shortcode as its emoji;
// and Slack's escapes undone.
func slackText(text string, names map[string]string) string {
	text = slackMarkup.ReplaceAllStringFunc(text, func(token string) string {
		m := slackMarkup.FindStringSubmatch(token)
		target, label := m[1], m[2]
		switch {
		case strings.HasPrefix(target, "@"):
			if name := names[target[1:]]; name != "" {
				return "@" + name
			}
			return "@" + cmp.Or(strings.TrimPrefix(label, "@"), "member")
		case strings.HasPrefix(target, "#"):
			return "#" + cmp.Or(label, "channel")
		case strings.HasPrefix(target, "!"):
			if label != "" {
				return label
			}
			word, _, _ := strings.Cut(target[1:], "^")
			return "@" + word
		}
		return cmp.Or(label, strings.TrimPrefix(target, "mailto:"))
	})
	// A link the excerpt cut short has lost its ">": its fragment goes.
	if at := strings.LastIndexByte(text, '<'); at >= 0 && !strings.Contains(text[at:], ">") {
		text = strings.TrimRight(text[:at], " ,.;:") + "…"
	}
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(withEmoji(text))
}

// withEmoji is text with each shortcode slackEmoji knows as its emoji.
func withEmoji(text string) string {
	return slackShortcode.ReplaceAllStringFunc(text, func(code string) string {
		if glyph, ok := slackEmoji(code[1 : len(code)-1]); ok {
			return glyph
		}
		return code
	})
}

// noteTitle is the title a note's frontmatter block states, "" where it
// states none. A feed entry is listed by it: its document's title is its
// capture's label (intake's Label), the instant before the title, which a
// listing already draws in a slot of its own. Read apart from frontmatter,
// which leaves the title to the page's heading.
func noteTitle(block string) string {
	for _, line := range strings.Split(block, "\n") {
		if value, ok := strings.CutPrefix(line, "title:"); ok {
			return strings.TrimSpace(unquote(strings.TrimSpace(value)))
		}
	}
	return ""
}

// frontmatterValue is one scalar of a note's frontmatter fields, "" where it
// has none: a conversation's note states its day as date and a Slack thread's
// held messages as threadHeld, intake/adapter/note's CaptureNote's keys.
func frontmatterValue(fields []field, key string) string {
	for _, f := range fields {
		if f.Name == key {
			return f.Value
		}
	}
	return ""
}

// maxExcerpt is the most of a paragraph a listing carries, in runes.
const maxExcerpt = 280

// excerpt is markdown's first paragraph that is neither frontmatter, okf's
// fence, a heading, a list, an italic note nor rules alone ("————–", an
// email's signature divider), on one line and shortened.
// A listing asks it of every document, so it reads line by line and only as
// far as it must: a paragraph is passed over on its first word, and the one
// it answers is read no further than maxExcerpt. A fence ending a line is
// taken off it, so a fence's own line is an empty one, which ends a paragraph.
func excerpt(markdown string) string {
	if rest, ok := strings.CutPrefix(markdown, "---\n"); ok {
		if _, body, closed := strings.Cut(rest, "\n---\n"); closed {
			markdown = body
		}
	}
	words := make([]string, 0, 64)
	skipped, length := false, 0
	for {
		line, rest, more := strings.Cut(markdown, "\n")
		if more {
		fences:
			for _, pair := range okf.Fences {
				for _, fence := range pair {
					if cut, ok := strings.CutSuffix(line, fence); ok {
						line = cut
						break fences
					}
				}
			}
		}
		for word := range strings.FieldsSeq(line) {
			if skipped {
				break
			}
			words = append(words, word)
			length += utf8.RuneCountInString(word) + 1
			// A list opens on "- ", so "-" is decided by the word after it.
			skipped = len(words) == 1 && (strings.HasPrefix(word, "#") || strings.HasPrefix(word, "_") || strings.HasPrefix(word, "---")) ||
				len(words) == 2 && words[0] == "-"
			if !skipped && length > maxExcerpt+1 {
				return shortened(words)
			}
		}
		if line == "" || !more {
			if !skipped && slices.ContainsFunc(words, func(w string) bool { return strings.ContainsFunc(w, isWordRune) }) {
				return shortened(words)
			}
			words, skipped, length = words[:0], false, 0
		}
		if !more {
			return ""
		}
		markdown = rest
	}
}

// shortened is words on one line, cut to maxExcerpt runes.
func shortened(words []string) string {
	text := strings.Join(words, " ")
	if runes := []rune(text); len(runes) > maxExcerpt {
		text = strings.TrimSpace(string(runes[:maxExcerpt])) + "…"
	}
	return text
}

// Corpus is everything this surface can read, for the reader ReaderFrom
// finds in the context or, where there is none, for nobody. It has no method
// that takes a scope: see the package doc.
type Corpus interface {
	// Search answers the documents matching query in in's part of them that
	// the context may read, in the order internal/search ranks them.
	Search(ctx context.Context, query string, in SearchIn) ([]Hit, error)
	// Fetch answers the document at locator, and false where the context may
	// read none there — which is also what a locator it may not read is.
	Fetch(ctx context.Context, locator string) (Document, bool, error)
	// List answers every document the context may read, in the order Search
	// would meet them.
	List(ctx context.Context) ([]Entry, error)
}

// SearchIn is which part of a document a search reads. A closed set and no
// string, so it can name no scope, source or path (the package doc).
type SearchIn uint8

const (
	// SearchAll reads its title, locator and every word of its markdown.
	SearchAll SearchIn = iota
	// SearchContent reads what was said or written, a meeting's turn labels
	// (who said it) left out.
	SearchContent
	// SearchMeta reads what it is called and who was in it: title, locator,
	// a meeting's speakers and every document's participants.
	SearchMeta
)

// searchParts is each part as the query line's in: names it.
var searchParts = map[string]SearchIn{"all": SearchAll, "content": SearchContent, "meta": SearchMeta}

// searchInField is the query line's one field document-search reads,
// `in:content` or `in:meta`, so the operation keeps its one argument.
const searchInField = "in"

// searchIn cuts query's in: term out of it: the rest as typed, and the part
// it asks to search, SearchAll where it names none. An in: of no known part,
// or two of them, is ErrInvalidArgument.
func searchIn(query string) (string, SearchIn, error) {
	parsed := queryapp.Parse(query, map[string]string{searchInField: searchInField})
	var rest []string
	in, named := SearchAll, false
	for _, term := range parsed.Terms {
		if term.Field != searchInField {
			rest = append(rest, term.String())
			continue
		}
		part, known := searchParts[strings.ToLower(term.Value)]
		switch {
		case named || term.Negated:
			return "", SearchAll, fmt.Errorf("%w: one in: and never negated", ErrInvalidArgument)
		case !known:
			return "", SearchAll, fmt.Errorf("%w: in:%s is no part; in:content, in:meta or in:all", ErrInvalidArgument, term.Value)
		}
		in, named = part, true
	}
	if !named {
		return query, SearchAll, nil
	}
	for _, term := range parsed.Unknown {
		rest = append(rest, term.String())
	}
	return strings.Join(rest, " "), in, nil
}

// ErrInvalidArgument is a request missing the value its operation takes.
var ErrInvalidArgument = errors.New("corpus: the operation's argument is missing")

// ErrNotFound is a locator no document the asker may read answers to.
var ErrNotFound = errors.New("corpus: no document at that locator")

// ErrDependencyUnavailable is a Corpus that cannot answer for certain, its
// listing's database unreachable or never loaded: a 503, never a stale or
// empty answer.
var ErrDependencyUnavailable = errors.New("corpus: the listing cannot answer just now")

// Answers is what the surface answers with, so the CLI and REST cannot come
// to disagree about a search: a capability lives once, however many doors it has.
type Answers struct {
	corpus   Corpus
	custody  Custody
	semantic Semantic
	status   Status
	vault    Vault
	renders  vaultRenders
	versions vaultVersions
	flights  vaultFlights
	// renderEvery is WithVaultRenderEvery's, zero for none.
	renderEvery time.Duration
	// rendering admits one whole-vault render at a time (renderNow).
	rendering chan struct{}
}

// NewAnswers binds the answers to the corpus and the custody behind it; a nil
// custody answers an empty holding and no object.
func NewAnswers(corpus Corpus, custody Custody) *Answers {
	return &Answers{corpus: named{corpus}, custody: custody, rendering: make(chan struct{}, 1)}
}

// named is a corpus whose listing reads each Slack excerpt's mentions by
// every member its listed senders name (slackDirectory), not only those its
// own note's headings do.
type named struct{ Corpus }

func (c named) List(ctx context.Context) ([]Entry, error) {
	entries, err := c.Corpus.List(ctx)
	if err != nil {
		return nil, err
	}
	names := slackDirectory(entries)
	for i, e := range entries {
		if e.written != "" {
			entries[i].Excerpt = slackText(e.written, names)
		}
	}
	return entries, nil
}

// SearchResult is document-search's payload.
type SearchResult struct {
	SchemaVersion int    `json:"schemaVersion"`
	Scope         string `json:"scope"`
	Query         string `json:"query"`
	Hits          []Hit  `json:"hits"`
}

// FetchResult is document-read's payload.
type FetchResult struct {
	SchemaVersion int      `json:"schemaVersion"`
	Reader        string   `json:"reader,omitempty"`
	Document      Document `json:"document"`
}

// ListResult is document-list's payload.
type ListResult struct {
	SchemaVersion int     `json:"schemaVersion"`
	Scope         string  `json:"scope"`
	Reader        string  `json:"reader,omitempty"`
	Documents     []Entry `json:"documents"`
}

// Search answers document-search.
func (a *Answers) Search(ctx context.Context, query string) (console.Result, error) {
	words, in, err := searchIn(query)
	if err != nil {
		return console.Result{}, err
	}
	if strings.TrimSpace(words) == "" {
		return console.Result{}, ErrInvalidArgument
	}
	hits, err := a.corpus.Search(ctx, words, in)
	if err != nil {
		return console.Result{}, fmt.Errorf("search the corpus: %w", err)
	}
	hits, scope := orEmpty(hits), scopeOf(ctx)
	return answered("document-search", fmt.Sprintf("%d hits in %s", len(hits), scope),
		SearchResult{SchemaVersion: resultVersion, Scope: scope, Query: query, Hits: hits}), nil
}

// List answers document-list. It takes no argument: what a reader may list is
// the context's, as everything here is.
func (a *Answers) List(ctx context.Context, _ string) (console.Result, error) {
	entries, err := a.corpus.List(ctx)
	if err != nil {
		return console.Result{}, fmt.Errorf("list the corpus: %w", err)
	}
	entries, scope := orEmpty(entries), scopeOf(ctx)
	reader, _ := ReaderFrom(ctx)
	return answered("document-list", fmt.Sprintf("%d documents in %s", len(entries), scope),
		ListResult{SchemaVersion: resultVersion, Scope: scope, Reader: reader, Documents: entries}), nil
}

// scopeOf names the scope ctx is answered from: ScopeReadable where a reader
// is known, Scope where nobody is.
func scopeOf(ctx context.Context) string {
	if _, known := ReaderFrom(ctx); known {
		return ScopeReadable
	}
	return Scope
}

// Fetch answers document-read.
func (a *Answers) Fetch(ctx context.Context, locator string) (console.Result, error) {
	if strings.TrimSpace(locator) == "" {
		return console.Result{}, ErrInvalidArgument
	}
	doc, found, err := a.corpus.Fetch(ctx, locator)
	if err != nil {
		return console.Result{}, fmt.Errorf("fetch from the corpus: %w", err)
	}
	if !found {
		return console.Result{}, ErrNotFound
	}
	reader, _ := ReaderFrom(ctx)
	return answered("document-read", "one document", FetchResult{SchemaVersion: resultVersion, Reader: reader, Document: doc}), nil
}

// answered is operation's ok result: summary for a human, data its versioned
// payload.
func answered(operation, summary string, data any) console.Result {
	return console.Result{Operation: operation, Status: console.StatusOK, Summary: summary, Data: data}
}

// orEmpty is items, or an empty list where it is nil, so a payload answers
// [] and never null.
func orEmpty[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

// Operation is one catalogue row's answer, taking the row's one argument.
type Operation func(ctx context.Context, argument string) (console.Result, error)

// Operations is the routing table both surfaces render: catalogue name to
// answer. Each surface's conformance walk compares its own keys with the
// catalogue, so a row added here and bound nowhere fails both.
func (a *Answers) Operations() map[string]Operation {
	return map[string]Operation{
		"document-search":          a.Search,
		"document-search-semantic": a.Semantic,
		"document-read":            a.Fetch,
		"document-list":            a.List,
		"capture-list":             a.Holdings,
		"capture-read":             a.Object,
		"corpus-status":            a.Status,
		"vault-changes":            a.VaultChanges,
	}
}

// Clock is Time as the "moment" function reads it, "~" before an
// approximate one.
func (m Metadata) Clock() string {
	if m.Approximate && m.Time != "" {
		return "~" + m.Time
	}
	return m.Time
}
