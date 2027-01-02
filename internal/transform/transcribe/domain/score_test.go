package domain

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func TestNormalizeGermanAndEnglish(t *testing.T) {
	got := Normalize("Das Schöne-Wetter, geht's? Straße 3,5 äh ÄRGER scho\u0308n don't um 10.")
	want := []string{"das", "schöne", "wetter", "gehts", "strasse", "3,5", "ärger", "schön", "dont", "um", "10"}
	if !slices.Equal(got, want) {
		t.Fatalf("Normalize = %q, want %q", got, want)
	}
}

func seg(speaker string, start, end int, text, lang string) Segment {
	return Segment{Speaker: speaker, StartMs: start, EndMs: end, Text: text, Lang: lang}
}

func TestScoreCountsSubstitutionsDeletionsInsertions(t *testing.T) {
	ref := []Segment{seg("Ada", 0, 1000, "a b c d", "en")}
	hyp := []Segment{seg("Ada", 0, 1000, "a x c d e", "")}
	got := Score(ref, hyp, nil).WER
	if got != (Counts{Sub: 1, Ins: 1, Ref: 4}) {
		t.Fatalf("WER = %+v", got)
	}
	if rate, _ := got.Rate(); rate != 0.5 {
		t.Fatalf("rate = %v", rate)
	}
	if _, ok := (Counts{}).Rate(); ok {
		t.Fatal("a rate over no reference words is defined")
	}
}

func TestScoreTermsMustBeReproducedWordForWord(t *testing.T) {
	ref := []Segment{seg("Ada", 0, 1000, "we saw Fusarium graminearum on wheat and more wheat", "en")}
	hyp := []Segment{seg("Ada", 0, 1000, "we saw fusarium grammy on wheat and more wheat", "")}
	got := Score(ref, hyp, []string{"Fusarium graminearum", "Wheat", "  "}).Terms
	if got != (Terms{Occurrences: 3, Missed: 1}) {
		t.Fatalf("Terms = %+v", got)
	}
	// An insertion inside a multi-word term breaks it.
	hyp = []Segment{seg("Ada", 0, 1000, "we saw fusarium big graminearum on wheat and more wheat", "")}
	if got := Score(ref, hyp, []string{"Fusarium graminearum"}).Terms; got.Missed != 1 {
		t.Fatalf("Terms with insertion = %+v", got)
	}
}

func TestCpWERFindsTheBestSpeakerMapping(t *testing.T) {
	ref := []Segment{
		seg("Ada Lovelace", 0, 1000, "hello there", "en"),
		seg("Bob Builder", 1000, 2000, "good morning", "en"),
		seg("Ada Lovelace", 2000, 3000, "how are you", "en"),
	}
	anonymous := []Segment{
		seg("Speaker 1", 0, 1000, "hello there", ""),
		seg("Speaker 0", 1000, 2000, "good morning", ""),
		seg("Speaker 1", 2000, 3000, "how are you", ""),
	}
	r := Score(ref, anonymous, nil)
	if r.CpWER != (Counts{Ref: 7}) {
		t.Fatalf("cpWER = %+v", r.CpWER)
	}
	if r.Names.Named != 0 {
		t.Fatalf("names scored against an anonymous hypothesis: %+v", r.Names)
	}

	// The same words with the last turn given to the wrong speaker.
	misattributed := []Segment{
		seg("Ada Lovelace", 0, 1000, "hello there", ""),
		seg("Bob Builder", 1000, 2000, "good morning", ""),
		seg("bob builder", 2000, 3000, "how are you", ""),
	}
	r = Score(ref, misattributed, nil)
	if r.WER.Errors() != 0 {
		t.Fatalf("WER = %+v", r.WER)
	}
	// Swapping the two speakers (4 errors) beats keeping them (3 deleted, 3 inserted).
	if r.CpWER.Errors() != 4 || r.CpWER.Ref != 7 {
		t.Fatalf("cpWER = %+v", r.CpWER)
	}
	if r.Names != (Names{Named: 7, Correct: 4}) {
		t.Fatalf("Names = %+v", r.Names)
	}

	// More hypothesis speakers than reference ones: the extra is all insertion.
	split := append(slices.Clone(anonymous), seg("Speaker 7", 3000, 4000, "bye", ""))
	if r := Score(ref, split, nil); r.CpWER != (Counts{Ins: 1, Ref: 7}) {
		t.Fatalf("cpWER with an extra speaker = %+v", r.CpWER)
	}
}

func TestScoreBreaksDownByLanguage(t *testing.T) {
	ref := []Segment{
		seg("Ada", 0, 1000, "guten morgen zusammen", "de-DE"),
		seg("Bob", 1000, 2000, "good morning all", "en"),
		seg("Ada", 2000, 3000, "das sample ist ready", "mul"),
		seg("Bob", 3000, 4000, "ok", ""),
	}
	hyp := []Segment{
		seg("Ada", 0, 1000, "guten morgen zusammen", ""),
		seg("Bob", 1000, 2000, "good morning all", ""),
		seg("Ada", 2000, 3000, "das simple ist reddy", ""),
		seg("Bob", 3000, 4000, "ok", ""),
	}
	r := Score(ref, hyp, nil)
	if got := r.ByLang[LangMixed].WER; got != (Counts{Sub: 2, Ref: 4}) {
		t.Fatalf("mixed WER = %+v", got)
	}
	if got := r.ByLang[LangGerman].WER; got != (Counts{Ref: 3}) {
		t.Fatalf("de WER = %+v", got)
	}
	if got := r.ByLang[LangUnknown].WER; got != (Counts{Ref: 1}) {
		t.Fatalf("unknown WER = %+v", got)
	}
	if got := r.ByLang[LangMixed].CpWER; got != (Counts{Sub: 2, Ref: 4}) {
		t.Fatalf("mixed cpWER = %+v", got)
	}

	var pooled Report
	pooled.Add(r)
	pooled.Add(r)
	if pooled.WER.Ref != 22 || pooled.ByLang[LangMixed].WER.Sub != 4 {
		t.Fatalf("pooled = %+v", pooled)
	}
}

func TestAssignMatchesExhaustiveSearch(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for trial := range 200 {
		n := 1 + trial%6
		cost := make([][]int64, n)
		for i := range cost {
			cost[i] = make([]int64, n)
			for j := range cost[i] {
				cost[i][j] = rng.Int64N(50)
			}
		}
		total := func(cols []int) (s int64) {
			for i, j := range cols {
				s += cost[i][j]
			}
			return s
		}
		best := int64(-1)
		var permute func(cols []int, k int)
		permute = func(cols []int, k int) {
			if k == n {
				if s := total(cols); best < 0 || s < best {
					best = s
				}
				return
			}
			for i := k; i < n; i++ {
				cols[k], cols[i] = cols[i], cols[k]
				permute(cols, k+1)
				cols[k], cols[i] = cols[i], cols[k]
			}
		}
		cols := make([]int, n)
		for i := range cols {
			cols[i] = i
		}
		permute(cols, 0)
		if got := total(assign(cost)); got != best {
			t.Fatalf("trial %d: assign total %d, exhaustive %d", trial, got, best)
		}
	}
}

func TestScoreByTimeAlignsOnOverlap(t *testing.T) {
	ref := []Segment{
		seg("Ada Lovelace", 0, 10000, "the platform's own words", "en"),
		seg("Bob Builder", 10000, 20000, "worded differently", "de"),
	}
	hyp := []Segment{
		seg("Speaker 1", 0, 10000, "anything", ""),
		seg("Speaker 2", 10000, 15000, "anything", ""),
		seg("Speaker 1", 15000, 20000, "anything", ""),
	}
	r := ScoreByTime(ref, hyp)
	if r.Speaker != (Speech{RefMs: 20000, RightMs: 15000}) {
		t.Fatalf("Speaker = %+v", r.Speaker)
	}
	if r.Names != (Speech{RefMs: 20000}) {
		t.Fatalf("Names = %+v", r.Names)
	}
	if got := r.ByLang[LangGerman].Speaker; got != (Speech{RefMs: 10000, RightMs: 5000}) {
		t.Fatalf("de Speaker = %+v", got)
	}

	named := []Segment{
		seg("ada lovelace", 0, 12000, "anything", ""),
		seg("Bob Builder", 12000, 20000, "anything", ""),
	}
	if got := ScoreByTime(ref, named).Names; got != (Speech{RefMs: 20000, RightMs: 18000}) {
		t.Fatalf("Names = %+v", got)
	}
}

func TestNamedTellsPlaceholdersFromNames(t *testing.T) {
	for _, s := range []string{"Speaker 0", "Speaker -1", "SPEAKER_02", "Speaker A", "B", "", "unknown"} {
		if Named(s) {
			t.Errorf("Named(%q)", s)
		}
	}
	for _, s := range []string{"Ada Lovelace", "Bo"} {
		if !Named(s) {
			t.Errorf("!Named(%q)", s)
		}
	}
}

// The split alignment counts what a full table would, past the size it splits at.
func TestAlignSplitsWithoutLosingOptimality(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	vocab := []string{"a", "b", "c", "d"}
	gen := func(n int) []word {
		ws := make([]word, n)
		for i := range ws {
			ws[i] = word{tok: vocab[rng.IntN(len(vocab))]}
		}
		return ws
	}
	for range 5 {
		ref, hyp := gen(300+rng.IntN(200)), gen(300+rng.IntN(200))
		ops := align(ref, hyp)
		edits, r, h := 0, 0, 0
		for _, o := range ops {
			switch o.kind {
			case opSub, opDel, opIns:
				edits++
			}
			if o.kind == opMatch && ref[o.r].tok != hyp[o.h].tok {
				t.Fatal("a match of two different words")
			}
			if o.kind != opIns {
				r++
			}
			if o.kind != opDel {
				h++
			}
		}
		if r != len(ref) || h != len(hyp) {
			t.Fatalf("ops cover %d/%d ref and %d/%d hyp words", r, len(ref), h, len(hyp))
		}
		if full := appendTabled(nil, ref, hyp, 0, len(ref), 0, len(hyp)); edits != len(full)-countMatches(full) || edits != distance(ref, hyp) {
			t.Fatalf("split alignment has %d edits, distance %d", edits, distance(ref, hyp))
		}
	}
}

func countMatches(ops []op) (n int) {
	for _, o := range ops {
		if o.kind == opMatch {
			n++
		}
	}
	return n
}
