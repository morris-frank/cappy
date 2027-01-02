package domain

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// SpeakerRule is which rule named an unnamed speaker label.
type SpeakerRule string

const (
	// InferredByOtherTranscript is a label whose turns overlap in time, after
	// the best constant clock offset, a named speaker's turns in another
	// transcript of the same call.
	InferredByOtherTranscript SpeakerRule = "other-transcript"
	// InferredBySelfIntroduction is a label whose turns say "I'm X", "this is
	// X", "ich bin X" or "hier ist X" of one attendee.
	InferredBySelfIntroduction SpeakerRule = "self-introduction"
	// InferredByAddress is a label whose turns follow turns addressing one
	// attendee ("thanks, X", "danke, X").
	InferredByAddress SpeakerRule = "direct-address"
	// InferredByElimination is the one label left in a call of two attendees
	// and two labels once the other is named.
	InferredByElimination SpeakerRule = "elimination"
)

// SpeakerInference is an unnamed label of the canonical transcript taken for
// a person: inferred, never measured, so it sits beside the turns and never
// rewrites their labels. Evidence is the other transcript's content hash, or
// the turns (turn:N, from 0) the cues were read from.
type SpeakerInference struct {
	Label      string
	Name       string
	Handle     string
	Rule       SpeakerRule
	Evidence   []string
	Confidence float64
}

// OtherTranscript is a non-canonical transcript of the same meeting.
type OtherTranscript struct {
	ContentHash string
	Utterances  []Utterance
}

// placeholder is a label a diariser or a transcript gives a speaker it did
// not name: Jamie's "Speaker 0" and "Speaker -1", "SPEAKER_02", and
// plaintext's and vtt's Unknown.
var placeholder = regexp.MustCompile(`(?i)^(speaker[ _-]?-?\d+|unknown)$`)

// PlaceholderSpeaker is whether label names nobody.
func PlaceholderSpeaker(label string) bool { return placeholder.MatchString(strings.TrimSpace(label)) }

// nameable is a placeholder a diariser gave one voice. Unknown and Jamie's
// Speaker -1 hold whatever it could not place, several people at once.
func nameable(label string) bool {
	return PlaceholderSpeaker(label) && !pooled.MatchString(strings.TrimSpace(label))
}

var pooled = regexp.MustCompile(`(?i)^(speaker[ _-]?-1|unknown)$`)

// InferSpeakers names the placeholder labels of turns it has clear evidence
// for, conservatively: a label is named only where one candidate dominates,
// never for an attendee a named label or another placeholder already claims.
// Another transcript of the call is asked first, then the turns' own cues,
// restricted to the attendees' names; with two attendees and two diarised
// labels, one inferred label names the other.
func InferSpeakers(participants []Participant, turns []Utterance, others []OtherTranscript) []SpeakerInference {
	var unnamed, labels []string
	for _, u := range turns {
		label := strings.TrimSpace(u.Speaker)
		if label == "" || slices.Contains(labels, label) {
			continue
		}
		labels = append(labels, label)
		if nameable(label) {
			unnamed = append(unnamed, label)
		}
	}
	if len(unnamed) == 0 {
		return nil
	}
	attendees := attendeeForms(participants)
	taken := map[string]bool{}
	for _, label := range labels {
		if !PlaceholderSpeaker(label) {
			taken[attendees.key(participants, label)] = true
		}
	}

	found, disagree := map[string]SpeakerInference{}, map[string]bool{}
	for _, other := range others {
		for label, inference := range transferLabels(turns, other) {
			if prior, ok := found[label]; ok && prior.Name != inference.Name {
				disagree[label] = true
			}
			found[label] = inference
		}
	}
	cued, against := cueLabels(attendees, participants, turns)
	for label, inference := range cued {
		if _, ok := found[label]; !ok {
			found[label] = inference
		}
	}

	claims := map[string][]string{}
	for label, inference := range found {
		if disagree[label] {
			delete(found, label)
			continue
		}
		if p, ok := attendees.resolve(participants, inference.Name); ok {
			inference.Handle = attendees.handle[p]
			found[label] = inference
		}
		key := attendees.key(participants, inference.Name)
		claims[key] = append(claims[key], label)
	}
	for key, claimed := range claims {
		if taken[key] || len(claimed) > 1 {
			for _, label := range claimed {
				delete(found, label)
			}
		}
	}
	eliminate(participants, attendees, labels, against, found)

	out := make([]SpeakerInference, 0, len(found))
	for _, label := range unnamed {
		if inference, ok := found[label]; ok {
			out = append(out, inference)
		}
	}
	return out
}

// eliminate names the one open label of a call of two attendees and two
// labels, both diarised, once the other is inferred: a label a source named
// may be its own guess, and is not evidence enough to name a second. Never
// for an attendee the open label addressed.
func eliminate(participants []Participant, attendees forms, labels []string, against map[string]map[int]bool, found map[string]SpeakerInference) {
	if len(attendees.people) != 2 || len(labels) != 2 || !nameable(labels[0]) || !nameable(labels[1]) {
		return
	}
	basis, ok := found[labels[0]]
	open := labels[1]
	if _, both := found[open]; both || !ok {
		basis, ok = found[labels[1]]
		open = labels[0]
	}
	if _, both := found[open]; both || !ok {
		return
	}
	named, _ := attendees.resolve(participants, basis.Name)
	for _, p := range attendees.people {
		if p != named && !against[open][p] {
			found[open] = SpeakerInference{
				Label: open, Name: displayOrHandle(participants[p]), Handle: attendees.handle[p], Rule: InferredByElimination,
				Evidence: []string{"label:" + basis.Label}, Confidence: basis.Confidence,
			}
		}
	}
}

// forms is each attendee's spoken names, folded: the display name, its first
// word and the address's first word, each of three letters or more and only
// where it is one attendee's. A roster listing one person twice, by name
// and by an address that spells it, is one attendee (same), the first.
type forms struct {
	byForm map[string]int
	people []int
	same   []int
	handle map[int]string
}

func attendeeForms(participants []Participant) forms {
	f := forms{byForm: map[string]int{}, same: make([]int, len(participants)), handle: map[int]string{}}
	for i, p := range participants {
		f.same[i] = i
		if strings.TrimSpace(p.DisplayName) != "" || p.Handle == "" {
			continue
		}
		var named []int
		for j, q := range participants {
			if q.Handle == "" && q.DisplayName != "" && !PlaceholderSpeaker(q.DisplayName) && answers(Participant{Handle: p.Handle}, q.DisplayName, MatchedByAddress) {
				named = append(named, j)
			}
		}
		if len(named) == 1 {
			f.same[i] = named[0]
		}
	}
	add := func(form string, i int) {
		if len([]rune(form)) < 3 {
			return
		}
		if prior, ok := f.byForm[form]; ok && prior != i {
			f.byForm[form] = -1
			return
		}
		f.byForm[form] = i
	}
	for i, p := range participants {
		name := foldName(p.DisplayName)
		if PlaceholderSpeaker(p.DisplayName) || name == "" && p.Handle == "" {
			continue
		}
		i := f.same[i]
		if !slices.Contains(f.people, i) {
			f.people = append(f.people, i)
		}
		if p.Handle != "" {
			f.handle[i] = p.Handle
		}
		if name != "" {
			add(name, i)
			add(strings.Fields(name)[0], i)
		}
		local, _, _ := strings.Cut(strings.ToLower(p.Handle), "@")
		if words := strings.Fields(foldName(local)); len(words) > 0 {
			add(words[0], i)
		}
	}
	return f
}

// resolve is the one attendee name is, by a spoken form or by
// SpeakerAttendees' rules.
func (f forms) resolve(participants []Participant, name string) (int, bool) {
	if p, ok := f.byForm[foldName(name)]; ok && p >= 0 {
		return p, true
	}
	if link, ok := speakerAttendee(participants, name); ok {
		return f.same[link.Participant], true
	}
	return 0, false
}

// key is who name is for uniqueness: its attendee, or else the name itself.
func (f forms) key(participants []Participant, name string) string {
	if p, ok := f.resolve(participants, name); ok {
		return fmt.Sprintf("attendee:%d", p)
	}
	return "name:" + foldName(name)
}

func displayOrHandle(p Participant) string {
	if name := strings.TrimSpace(p.DisplayName); name != "" {
		return name
	}
	return strings.TrimSpace(p.Handle)
}

// The cue patterns, over text lowercased with diacritics dropped; NAME is the
// attendees' forms. A self-introduction by "this is" or "hier ist" counts
// only as a turn's opening, since later in a turn it introduces somebody else.
const (
	selfCue    = `\b(?:i'm|i am|my name is|ich bin|mein name ist|hier spricht)\s+(NAME)\b`
	openingCue = `^(?:(?:hi|hello|hey|hallo|moin|servus|good morning|morning|guten morgen|guten tag)\b[^a-z]*(?:everyone|all|everybody|zusammen|alle)?[^a-z]*)?(?:this is|it's|it is|hier ist|hier spricht)\s+(NAME)\b`
	thanksCue  = `\b(?:thanks|thank you|danke|dankeschon|merci|cheers)[ ,]+(NAME)\b`
	endCue     = `,\s*(NAME)\s*[.!?]*$`
	startCue   = `^(NAME)\s*[,:]`
)

type cue struct {
	self, opening, thanks, end, start *regexp.Regexp
}

func compileCues(f forms) (cue, bool) {
	var names []string
	for form, p := range f.byForm {
		if p >= 0 {
			names = append(names, regexp.QuoteMeta(form))
		}
	}
	if len(names) == 0 {
		return cue{}, false
	}
	sort.Slice(names, func(i, j int) bool {
		return len(names[i]) > len(names[j]) || len(names[i]) == len(names[j]) && names[i] < names[j]
	})
	alt := strings.Join(names, "|")
	build := func(pattern string) *regexp.Regexp {
		return regexp.MustCompile(strings.Replace(pattern, "NAME", alt, 1))
	}
	return cue{build(selfCue), build(openingCue), build(thanksCue), build(endCue), build(startCue)}, true
}

// possessive is whether a name match is followed by 's, which names
// something of theirs rather than them, or by a relative clause ("X here,
// who's my co-founder"), which introduces somebody else.
func possessive(text string, end int) bool {
	return strings.HasPrefix(text[end:], "'s") || strings.HasPrefix(text[end:], "s ") || relative.MatchString(text[end:])
}

var relative = regexp.MustCompile(`^(?:\s+here)?\s*,?\s+(?:who|der|die)\b`)

// cueLabels reads self-introductions and direct address in the turns. A
// self-introduction votes twice for its own label, an address once for the
// next turn's label where a different placeholder speaks it, and against the
// addressing label. A label is named where its leading attendee has two votes
// or more, three quarters of all, and no vote against.
func cueLabels(f forms, participants []Participant, turns []Utterance) (map[string]SpeakerInference, map[string]map[int]bool) {
	patterns, ok := compileCues(f)
	if !ok {
		return nil, nil
	}
	type tally struct {
		votes    map[int]float64
		against  map[int]bool
		self     map[int]bool
		evidence map[int][]string
	}
	tallies := map[string]*tally{}
	at := func(label string) *tally {
		t := tallies[label]
		if t == nil {
			t = &tally{votes: map[int]float64{}, against: map[int]bool{}, self: map[int]bool{}, evidence: map[int][]string{}}
			tallies[label] = t
		}
		return t
	}
	vote := func(label string, p int, weight float64, self bool, turn int) {
		t, at := at(label), fmt.Sprintf("turn:%d", turn)
		if slices.Contains(t.evidence[p], at) {
			return // one turn is one vote, however many cues it holds
		}
		t.votes[p] += weight
		t.self[p] = t.self[p] || self
		t.evidence[p] = append(t.evidence[p], at)
	}
	for i, u := range turns {
		label := strings.TrimSpace(u.Speaker)
		text := strings.TrimSpace(diacritics.Replace(strings.ToLower(strings.ReplaceAll(u.Text, "’", "'"))))
		if nameable(label) {
			for _, re := range []*regexp.Regexp{patterns.self, patterns.opening} {
				for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
					if !possessive(text, m[3]) {
						vote(label, f.byForm[text[m[2]:m[3]]], 2, true, i)
					}
				}
			}
		}
		next := ""
		if i+1 < len(turns) {
			next = strings.TrimSpace(turns[i+1].Speaker)
		}
		for _, re := range []*regexp.Regexp{patterns.thanks, patterns.end, patterns.start} {
			for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
				if possessive(text, m[3]) {
					continue
				}
				p := f.byForm[text[m[2]:m[3]]]
				if nameable(label) {
					at(label).against[p] = true
				}
				// An address in the turn's last words or opening is answered
				// by the next speaker; one mid-turn says only who it is not.
				if (m[2] == 0 || len(text)-m[3] < 40) && next != label && nameable(next) {
					vote(next, p, 1, false, i)
				}
			}
		}
	}
	out, against := map[string]SpeakerInference{}, map[string]map[int]bool{}
	for label, t := range tallies {
		against[label] = t.against
		best, total := -1, 0.0
		for p, v := range t.votes {
			total += v
			if best < 0 || v > t.votes[best] || v == t.votes[best] && p < best {
				best = p
			}
		}
		if best < 0 || t.votes[best] < 2 || t.votes[best] < 0.75*total || t.against[best] {
			continue
		}
		rule := InferredByAddress
		if t.self[best] {
			rule = InferredBySelfIntroduction
		}
		out[label] = SpeakerInference{
			Label: label, Name: displayOrHandle(participants[best]), Rule: rule,
			Evidence: t.evidence[best], Confidence: round2(t.votes[best] / total),
		}
	}
	return out, against
}

// transferLabels maps each placeholder label of turns to the named speaker of
// other whose turns it overlaps in time, after the clock offset most pairs of
// near-identical turns agree on. A mapping is taken where one named speaker
// holds four fifths or more of at least ten overlapping seconds.
func transferLabels(turns []Utterance, other OtherTranscript) map[string]SpeakerInference {
	offset, ok := clockOffset(turns, other.Utterances)
	if !ok {
		return nil
	}
	overlap := map[string]map[string]time.Duration{}
	for _, c := range turns {
		label := strings.TrimSpace(c.Speaker)
		if !c.Timed || !nameable(label) {
			continue
		}
		for _, o := range other.Utterances {
			name := strings.TrimSpace(o.Speaker)
			if !o.Timed || name == "" || PlaceholderSpeaker(name) {
				continue
			}
			if d := min(c.End, o.End+offset) - max(c.Start, o.Start+offset); d > 0 {
				if overlap[label] == nil {
					overlap[label] = map[string]time.Duration{}
				}
				overlap[label][name] += d
			}
		}
	}
	out := map[string]SpeakerInference{}
	for label, byName := range overlap {
		best, total := "", time.Duration(0)
		for name, d := range byName {
			total += d
			if best == "" || d > byName[best] || d == byName[best] && name < best {
				best = name
			}
		}
		if total < 10*time.Second || float64(byName[best]) < 0.8*float64(total) {
			continue
		}
		var evidence []string
		if other.ContentHash != "" {
			evidence = []string{other.ContentHash}
		}
		out[label] = SpeakerInference{Label: label, Name: best, Rule: InferredByOtherTranscript, Evidence: evidence, Confidence: round2(float64(byName[best]) / float64(total))}
	}
	return out
}

// clockOffset is how far b's clock runs behind a's: the 2-second bin of
// start differences most pairs of turns sharing half their words or more
// fall in, at least three pairs, the median of that bin.
func clockOffset(a, b []Utterance) (time.Duration, bool) {
	words := func(turns []Utterance) []map[string]bool {
		out := make([]map[string]bool, len(turns))
		for i, u := range turns {
			out[i] = map[string]bool{}
			for _, w := range strings.Fields(foldName(u.Text)) {
				out[i][w] = true
			}
		}
		return out
	}
	wa, wb := words(a), words(b)
	bins := map[int64][]time.Duration{}
	for i, x := range a {
		if !x.Timed || len(wa[i]) < 4 {
			continue
		}
		for j, y := range b {
			if !y.Timed || len(wb[j]) < 4 {
				continue
			}
			shared := 0
			for w := range wa[i] {
				if wb[j][w] {
					shared++
				}
			}
			if 2*shared >= len(wa[i])+len(wb[j])-shared {
				d := x.Start - y.Start
				bins[int64(math.Floor(d.Seconds()/2))] = append(bins[int64(math.Floor(d.Seconds()/2))], d)
			}
		}
	}
	var best []time.Duration
	var at int64
	for bin, diffs := range bins {
		if len(diffs) > len(best) || len(diffs) == len(best) && bin < at {
			best, at = diffs, bin
		}
	}
	if len(best) < 3 {
		return 0, false
	}
	slices.Sort(best)
	return best[len(best)/2], true
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }
