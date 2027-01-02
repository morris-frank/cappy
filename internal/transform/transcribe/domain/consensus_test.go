package domain

import (
	"slices"
	"strings"
	"testing"
)

// heard spreads text over one word a second from startMs, all said by speaker.
func heard(engine, speaker string, startMs int64, text string) Hearing {
	h := Hearing{Engine: engine}
	for i, w := range strings.Fields(text) {
		at := startMs + int64(i)*1000
		h.Words = append(h.Words, HeardWord{Text: w, StartMs: at, EndMs: at + 900, Speaker: speaker})
	}
	return h
}

func texts(words []ConsensusWord) string {
	var out []string
	for _, w := range words {
		out = append(out, w.Text)
	}
	return strings.Join(out, " ")
}

func TestConsensusTakesTheMajorityAndKeepsWhoHeardIt(t *testing.T) {
	c := Combine([]Hearing{
		heard("a", "A", 0, "we sampled the wheat plots"),
		heard("b", "", 0, "we sampled the weed plots"),
		heard("c", "", 0, "we sampled the wheat plot"),
	})
	if len(c.Disputes) != 0 {
		t.Fatalf("disputes = %+v, want none: every slot has a majority", c.Disputes)
	}
	words := c.Settle(nil)
	if got := texts(words); got != "we sampled the wheat plots" {
		t.Fatalf("text = %q", got)
	}
	if w := words[3]; !slices.Equal(w.Heard, []string{"a", "c"}) || w.Settled {
		t.Fatalf("wheat = %+v, want heard by a and c, not settled", w)
	}
	if w := words[4]; !slices.Equal(w.Heard, []string{"a", "b"}) {
		t.Fatalf("plots = %+v", w)
	}
	for _, w := range words {
		if w.Speaker != "A" {
			t.Fatalf("%q speaker = %q, want the first hearing's A", w.Text, w.Speaker)
		}
	}
}

func TestConsensusDisputesWithoutAMajority(t *testing.T) {
	c := Combine([]Hearing{
		heard("a", "A", 0, "the fusarion count rose"),
		heard("b", "", 0, "the Fusarium count rose"),
		heard("c", "", 0, "the fuzzy ram count rose"),
	})
	if len(c.Disputes) != 1 {
		t.Fatalf("disputes = %+v, want one", c.Disputes)
	}
	d := c.Disputes[0]
	if !slices.Equal(d.Options, []string{"fusarion", "Fusarium", "fuzzy ram"}) {
		t.Fatalf("options = %q", d.Options)
	}
	if d.Before != "the" || d.After != "count rose" {
		t.Fatalf("context = %q / %q", d.Before, d.After)
	}
	words := c.Settle(map[int]string{d.ID: "Fusarium"})
	if got := texts(words); got != "the Fusarium count rose" {
		t.Fatalf("text = %q", got)
	}
	if w := words[1]; !w.Settled || !slices.Equal(w.Heard, []string{"b"}) {
		t.Fatalf("settled word = %+v, want settled, heard by b", w)
	}
}

func TestConsensusNeverTakesAWordNoEngineHeard(t *testing.T) {
	c := Combine([]Hearing{
		heard("a", "A", 0, "the fusarion count rose"),
		heard("b", "", 0, "the fusarian count rose"),
		heard("c", "", 0, "the fuzzy ram count rose"),
	})
	d := c.Disputes[0]
	// An invented spelling falls back to the first hearing, said as unsettled.
	words := c.Settle(map[int]string{d.ID: "Fusarium"})
	if got := texts(words); got != "the fusarion count rose" {
		t.Fatalf("text = %q, want the first hearing kept", got)
	}
	if words[1].Settled {
		t.Fatal("a refused answer is marked settled")
	}
	// A merge of what was heard is taken.
	words = c.Settle(map[int]string{d.ID: "fuzzy fusarian"})
	if got := texts(words); got != "the fuzzy fusarian count rose" {
		t.Fatalf("merged text = %q", got)
	}
}

func TestConsensusGivesAnInsertionTheSpeakerAroundIt(t *testing.T) {
	c := Combine([]Hearing{
		heard("a", "A", 0, "yes we can"),
		heard("b", "", 0, "yes yes we can"),
		heard("c", "", 0, "yes yes we can"),
	})
	words := c.Settle(nil)
	if got := texts(words); got != "yes yes we can" {
		t.Fatalf("text = %q", got)
	}
	inserted := slices.IndexFunc(words, func(w ConsensusWord) bool { return slices.Equal(w.Heard, []string{"b", "c"}) })
	if inserted < 0 || words[inserted].Speaker != "A" {
		t.Fatalf("words = %+v, want one heard by b and c alone, said by A", words)
	}
}

func TestConsensusOfOneHearingIsThatHearing(t *testing.T) {
	c := Combine([]Hearing{heard("a", "A", 0, "just me")})
	if got := texts(c.Settle(nil)); got != "just me" || len(c.Disputes) != 0 {
		t.Fatalf("text = %q, disputes %d", got, len(c.Disputes))
	}
}
