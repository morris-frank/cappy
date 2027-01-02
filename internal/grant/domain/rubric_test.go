package domain

import (
	_ "embed"
	"testing"
)

// horizonRIA is the public Horizon Europe standard award criteria for a
// Research and Innovation Action, transcribed from General Annex D.
//
//go:embed testdata/horizon-ria.json
var horizonRIA []byte

func TestHorizonRubricParsesAndTotals(t *testing.T) {
	r, err := ParseRubric(horizonRIA)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Criteria) != 3 || r.Criteria[0].Name != "Excellence" || len(r.Criteria[1].Sub) == 0 {
		t.Fatalf("criteria = %+v", r.Criteria)
	}
	total, pass := r.Total(map[string]float64{"Excellence": 4, "Impact": 3.5, "Quality and efficiency of the implementation": 3})
	if total != 10.5 || !pass {
		t.Fatalf("total %v pass %v, want 10.5 true", total, pass)
	}
	// Under one criterion's threshold fails however high the total.
	if _, pass := r.Total(map[string]float64{"Excellence": 5, "Impact": 5, "Quality and efficiency of the implementation": 2.5}); pass {
		t.Fatal("a criterion under its threshold passes")
	}
}

func TestParseRubricRejectsWhatCannotBeScored(t *testing.T) {
	for name, raw := range map[string]string{
		"no criteria": `{"id":"x","scale":{"min":0,"max":5}}`,
		"no scale":    `{"id":"x","criteria":[{"name":"A","weight":1,"text":"t"}]}`,
		"no text":     `{"id":"x","scale":{"min":0,"max":5},"criteria":[{"name":"A","weight":1}]}`,
		"no id":       `{"scale":{"min":0,"max":5},"criteria":[{"name":"A","weight":1,"text":"t"}]}`,
	} {
		if _, err := ParseRubric([]byte(raw)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

func TestVerifyQuotesDropsWhatTheDraftDoesNotSay(t *testing.T) {
	d := "The method is novel.\nWe will  measure   soil\ncarbon at three sites."
	kept, dropped := VerifyQuotes(d, []Penalty{
		{Quote: "We will measure soil carbon at three sites.", Reason: "no baseline"},
		{Quote: "The method is revolutionary.", Reason: "invented"},
		{Quote: "", Reason: "empty"},
	})
	if len(kept) != 1 || len(dropped) != 2 {
		t.Fatalf("kept %v dropped %v", kept, dropped)
	}
}
