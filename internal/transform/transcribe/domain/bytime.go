package domain

// Speech is reference speech time and how much of it a hypothesis got right,
// in milliseconds.
type Speech struct {
	RefMs, RightMs int
}

// Rate is the share of reference speech not got right; ok is false when
// there is none.
func (s Speech) Rate() (rate float64, ok bool) {
	if s.RefMs == 0 {
		return 0, false
	}
	return 1 - float64(s.RightMs)/float64(s.RefMs), true
}

func (s *Speech) add(o Speech) { s.RefMs += o.RefMs; s.RightMs += o.RightMs }

// TimeBreakdown is speaker attribution by time over one slice.
//
// Speaker is the time analogue of cpWER: reference speech a hypothesis
// speaker covers under the best one-to-one speaker mapping, so its error is
// confusion and missed speech together. Names is the same with no mapping:
// named reference speech covered by a hypothesis speaker of that very name.
type TimeBreakdown struct {
	Speaker Speech
	Names   Speech
}

// TimeReport is speaker attribution scored by time, overall and by the
// reference segment's language.
type TimeReport struct {
	TimeBreakdown
	ByLang map[string]TimeBreakdown
}

// Add pools another report into r.
func (r *TimeReport) Add(o TimeReport) {
	r.Speaker.add(o.Speaker)
	r.Names.add(o.Names)
	for lang, b := range o.ByLang {
		if r.ByLang == nil {
			r.ByLang = map[string]TimeBreakdown{}
		}
		mine := r.ByLang[lang]
		mine.Speaker.add(b.Speaker)
		mine.Names.add(b.Names)
		r.ByLang[lang] = mine
	}
}

// ScoreByTime measures who-said-what where the reference's words differ from
// the hypothesis's — a meeting platform's own transcript, say, whose speakers
// are named by sign-in — by aligning on time overlap rather than on words.
// The words themselves are not scored.
func ScoreByTime(ref, hyp []Segment) TimeReport {
	refIdx, refOrder := speakerIndex(ref)
	hypIdx, hypOrder := speakerIndex(hyp)
	n := max(len(refOrder), len(hypOrder))
	gain := make([][]int64, n)
	for i := range gain {
		gain[i] = make([]int64, n)
	}
	for _, r := range ref {
		for _, h := range hyp {
			gain[refIdx[r.Speaker]][hypIdx[h.Speaker]] -= int64(overlap(r, h))
		}
	}
	mapped := assign(gain) // most overlap, as least negative overlap

	report := TimeReport{ByLang: map[string]TimeBreakdown{}}
	for _, r := range ref {
		dur := max(r.EndMs-r.StartMs, 0)
		var right, named int
		for _, h := range hyp {
			if mapped[refIdx[r.Speaker]] == hypIdx[h.Speaker] {
				right += overlap(r, h)
			}
			if sameName(r.Speaker, h.Speaker) {
				named += overlap(r, h)
			}
		}
		// Overlapping hypothesis turns may cover a moment twice.
		b := TimeBreakdown{Speaker: Speech{dur, min(right, dur)}}
		if Named(r.Speaker) {
			b.Names = Speech{dur, min(named, dur)}
		}
		lang := LangOf(r.Lang)
		mine := report.ByLang[lang]
		mine.Speaker.add(b.Speaker)
		mine.Names.add(b.Names)
		report.ByLang[lang] = mine
		report.Speaker.add(b.Speaker)
		report.Names.add(b.Names)
	}
	return report
}

func speakerIndex(segments []Segment) (map[string]int, []string) {
	idx := map[string]int{}
	var order []string
	for _, s := range segments {
		if _, ok := idx[s.Speaker]; !ok {
			idx[s.Speaker] = len(order)
			order = append(order, s.Speaker)
		}
	}
	return idx, order
}

func overlap(a, b Segment) int {
	return max(min(a.EndMs, b.EndMs)-max(a.StartMs, b.StartMs), 0)
}
