package domain

import (
	"sort"
	"strings"
)

// HeardWord is one word an engine heard, timed in milliseconds from the start
// of the recording. Speaker is the engine's own label, "" where it has none.
type HeardWord struct {
	Text           string
	StartMs, EndMs int64
	Speaker        string
}

// Hearing is what one engine heard of a recording, word by word.
type Hearing struct {
	Engine string
	Words  []HeardWord
}

// ConsensusWord is one word of a combined transcript with its provenance:
// the engines that heard it as written, and whether a settling model chose it
// among disagreeing engines rather than a majority carrying it.
type ConsensusWord struct {
	HeardWord
	Heard   []string
	Settled bool
}

// Dispute is a stretch where no majority of engines agrees: what each engine
// heard there (Options, one per distinct reading, "" for nothing), between the
// words around it. ID names it to Settle.
type Dispute struct {
	ID            int
	Before, After string
	Options       []string
}

// contextWords is how much agreed text a dispute shows on either side.
const contextWords = 12

// Consensus is several hearings of one recording lined up on the first, whose
// speakers and timeline the result keeps: the first hearing is the one
// engine trusted for who spoke, and the others vote on what was said.
type Consensus struct {
	hearings []Hearing
	slots    []slot
	runs     []run
	// Disputes are the runs no majority settles, for a model to choose in.
	Disputes []Dispute
}

// slot is one place in the first hearing: its word pivot (or, where pivot is
// -1, the gap before word gapAt), and what each hearing heard there.
type slot struct {
	pivot  int
	heard  [][]HeardWord
	winner int // the hearing whose reading a majority shares, -1 for none
}

// run is a stretch of slots: an agreed slot alone, or a disputed stretch with
// the gaps around it, numbered as its Dispute.
type run struct {
	from, to int // slots[from:to]
	dispute  int // the Dispute's ID, -1 where agreed
}

// Combine lines every hearing up on the first by minimum edit alignment over
// normalized words, lets a strict majority carry each word and each gap, and
// gathers where none does into Disputes.
func Combine(hearings []Hearing) *Consensus {
	c := &Consensus{hearings: hearings}
	if len(hearings) == 0 {
		return c
	}
	pivot := hearings[0].Words
	n := len(pivot)
	words := make([][][]HeardWord, n) // [pivot word][hearing]
	gaps := make([][][]HeardWord, n+1)
	for i := range words {
		words[i] = make([][]HeardWord, len(hearings))
		words[i][0] = []HeardWord{pivot[i]}
	}
	for i := range gaps {
		gaps[i] = make([][]HeardWord, len(hearings))
	}
	ref := keyed(pivot)
	for k := 1; k < len(hearings); k++ {
		hyp := keyed(hearings[k].Words)
		for _, o := range align(ref, hyp) {
			switch o.kind {
			case opMatch, opSub:
				words[o.r][k] = append(words[o.r][k], hearings[k].Words[o.h])
			case opIns:
				gaps[o.r][k] = append(gaps[o.r][k], hearings[k].Words[o.h])
			}
		}
	}
	for i := 0; i <= n; i++ {
		c.slots = append(c.slots, c.vote(slot{pivot: -1, heard: gaps[i]}))
		if i < n {
			c.slots = append(c.slots, c.vote(slot{pivot: i, heard: words[i]}))
		}
	}
	c.gather()
	return c
}

// keyed is words as align compares them: each normalized and joined, so
// "don't" is "dont"; a word with no normalized form, a hesitation, keeps its
// lower case so engines still agree on it.
func keyed(ws []HeardWord) []word {
	out := make([]word, len(ws))
	for i, w := range ws {
		out[i] = word{tok: key(w.Text)}
	}
	return out
}

func key(text string) string {
	if k := strings.Join(Normalize(text), ""); k != "" {
		return k
	}
	return strings.ToLower(strings.TrimSpace(text))
}

func keyOf(ws []HeardWord) string {
	keys := make([]string, len(ws))
	for i, w := range ws {
		keys[i] = key(w.Text)
	}
	return strings.Join(keys, " ")
}

// vote sets s.winner to the first hearing whose reading more than half share.
func (c *Consensus) vote(s slot) slot {
	s.winner = -1
	counts := map[string]int{}
	for _, h := range s.heard {
		counts[keyOf(h)]++
	}
	for k, h := range s.heard {
		if 2*counts[keyOf(h)] > len(s.heard) {
			s.winner = k
			break
		}
	}
	return s
}

// gather splits the slots into runs: each agreed word alone, and each
// stretch holding a disputed slot, with the gaps on either side of it, as one
// Dispute, so an engine that heard one word as two is read as one option.
func (c *Consensus) gather() {
	for i := 0; i < len(c.slots); {
		j := i
		disputed := false
		for j < len(c.slots) && (c.slots[j].pivot < 0 || c.slots[j].winner < 0) {
			disputed = disputed || c.slots[j].winner < 0
			j++
		}
		switch {
		case disputed:
			c.runs = append(c.runs, run{from: i, to: j, dispute: len(c.Disputes)})
			c.Disputes = append(c.Disputes, Dispute{ID: len(c.Disputes), Options: c.options(i, j)})
		case j > i: // agreed gaps alone
			for k := i; k < j; k++ {
				c.runs = append(c.runs, run{from: k, to: k + 1, dispute: -1})
			}
		default: // an agreed word
			j = i + 1
			c.runs = append(c.runs, run{from: i, to: j, dispute: -1})
		}
		i = j
	}
	provisional := c.words(nil, false)
	for r, at := range c.runs {
		if at.dispute < 0 {
			continue
		}
		before, after := c.context(provisional, r)
		c.Disputes[at.dispute].Before, c.Disputes[at.dispute].After = before, after
	}
}

// heardIn is what hearing k heard across slots[from:to].
func (c *Consensus) heardIn(k, from, to int) []HeardWord {
	var out []HeardWord
	for _, s := range c.slots[from:to] {
		out = append(out, s.heard[k]...)
	}
	return out
}

func spoken(ws []HeardWord) string {
	texts := make([]string, len(ws))
	for i, w := range ws {
		texts[i] = w.Text
	}
	return strings.Join(texts, " ")
}

// options is each distinct reading of slots[from:to], in hearing order.
func (c *Consensus) options(from, to int) []string {
	var out []string
	seen := map[string]bool{}
	for k := range c.hearings {
		ws := c.heardIn(k, from, to)
		if seen[keyOf(ws)] {
			continue
		}
		seen[keyOf(ws)] = true
		out = append(out, spoken(ws))
	}
	return out
}

// context is up to contextWords of provisional's text either side of run r.
func (c *Consensus) context(provisional [][]ConsensusWord, r int) (before, after string) {
	var b, a []string
	for i := r - 1; i >= 0 && len(b) < contextWords; i-- {
		for j := len(provisional[i]) - 1; j >= 0 && len(b) < contextWords; j-- {
			b = append([]string{provisional[i][j].Text}, b...)
		}
	}
	for i := r + 1; i < len(provisional) && len(a) < contextWords; i++ {
		for _, w := range provisional[i] {
			if len(a) < contextWords {
				a = append(a, w.Text)
			}
		}
	}
	return strings.Join(b, " "), strings.Join(a, " ")
}

// Settle is the combined transcript: every agreed stretch as the majority
// heard it, and every dispute as choices names it by ID. A choice is taken
// only where each of its words was heard there by some engine, as often as
// one engine heard it, and where it is empty only if an engine heard nothing
// there; anything else, a missing choice included, keeps the first hearing's
// words, unsettled. A model may choose or merge what was heard, never add.
func (c *Consensus) Settle(choices map[int]string) []ConsensusWord {
	var out []ConsensusWord
	for _, ws := range c.words(choices, true) {
		out = append(out, ws...)
	}
	return out
}

// words is each run's words; settle says whether choices apply.
func (c *Consensus) words(choices map[int]string, settle bool) [][]ConsensusWord {
	out := make([][]ConsensusWord, len(c.runs))
	for r, at := range c.runs {
		if at.dispute < 0 {
			s := c.slots[at.from]
			out[r] = c.attribute(s.heard[s.winner], at.from, at.to, false)
			continue
		}
		choice, ok := choices[at.dispute]
		if picked, valid := c.pick(choice, at); settle && ok && valid {
			out[r] = picked
			continue
		}
		out[r] = c.attribute(c.heardIn(0, at.from, at.to), at.from, at.to, false)
	}
	return out
}

// pick is choice as words of run at, each timed by an engine that heard it
// there, and whether choice holds only what was heard.
func (c *Consensus) pick(choice string, at run) ([]ConsensusWord, bool) {
	fields := strings.Fields(choice)
	if len(fields) == 0 {
		for k := range c.hearings {
			if len(c.heardIn(k, at.from, at.to)) == 0 {
				return nil, true
			}
		}
		return nil, false
	}
	// The most times any one engine heard each word here.
	most := map[string]int{}
	for k := range c.hearings {
		counts := map[string]int{}
		for _, w := range c.heardIn(k, at.from, at.to) {
			counts[key(w.Text)]++
		}
		for t, n := range counts {
			most[t] = max(most[t], n)
		}
	}
	used := map[string]int{}
	var heard []HeardWord
	for _, f := range fields {
		t := key(f)
		if used[t]++; used[t] > most[t] {
			return nil, false
		}
		w, found := c.timed(t, used[t], at)
		if !found {
			return nil, false
		}
		w.Text = f
		heard = append(heard, w)
	}
	return c.attribute(heard, at.from, at.to, true), true
}

// timed is the nth word keyed t an engine heard in run at, the first
// hearing preferred, with its exact spelling as heard.
func (c *Consensus) timed(t string, nth int, at run) (HeardWord, bool) {
	for k := range c.hearings {
		seen := 0
		for _, w := range c.heardIn(k, at.from, at.to) {
			if key(w.Text) == t {
				if seen++; seen == nth {
					return w, true
				}
			}
		}
	}
	return HeardWord{}, false
}

// attribute gives words over slots[from:to] their provenance, spelling as
// heard and the first hearing's speaker: its own word's where it is one,
// otherwise that of its word nearest in time.
func (c *Consensus) attribute(ws []HeardWord, from, to int, settled bool) []ConsensusWord {
	out := make([]ConsensusWord, len(ws))
	for i, w := range ws {
		var heard []string
		for k, h := range c.hearings {
			for _, x := range c.heardIn(k, from, to) {
				if key(x.Text) == key(w.Text) {
					heard = append(heard, h.Engine)
					break
				}
			}
		}
		w.Speaker = c.speakerAt(w.StartMs)
		out[i] = ConsensusWord{HeardWord: w, Heard: heard, Settled: settled}
	}
	return out
}

// speakerAt is the speaker of the first hearing's word nearest ms.
func (c *Consensus) speakerAt(ms int64) string {
	pivot := c.hearings[0].Words
	if len(pivot) == 0 {
		return ""
	}
	i := sort.Search(len(pivot), func(i int) bool { return pivot[i].StartMs >= ms })
	switch {
	case i == len(pivot):
		i--
	case i > 0 && ms-pivot[i-1].StartMs < pivot[i].StartMs-ms:
		i--
	}
	return pivot[i].Speaker
}
