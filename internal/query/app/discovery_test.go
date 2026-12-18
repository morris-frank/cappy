package app_test

import (
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/query/app"
)

var records = []map[string][]string{
	{"participant": {"ada@acme.example", "bob@acme.example"}, "source": {"teams"}},
	{"participant": {"bob@acme.example"}, "source": {"slack"}, "colour": {"green"}},
	{"participant": {"", "Ada@Acme.example"}, "source": {"teams"}},
}

// Each named field lists its distinct values, sorted, an empty one dropped;
// a field nothing names a value of is known and empty, and a field the index
// was not built over is unknown, which is not the same answer.
func TestTheIndexListsEachFieldsDistinctValues(t *testing.T) {
	index := app.NewIndex([]string{"participant", "source", "kind"}, records)
	if got := index.Fields(); !slices.Equal(got, []string{"kind", "participant", "source"}) {
		t.Errorf("Fields = %v, want the three it was built over, sorted", got)
	}
	cases := map[string][]string{
		"participant": {"Ada@Acme.example", "ada@acme.example", "bob@acme.example"},
		"source":      {"slack", "teams"},
		"kind":        nil,
	}
	for field, want := range cases {
		got, known := index.Values(field)
		if !known || !slices.Equal(got, want) {
			t.Errorf("Values(%q) = %v, %t; want %v, true", field, got, known, want)
		}
	}
	if got, known := index.Values("colour"); known || got != nil {
		t.Errorf("Values(colour) = %v, %t; want unknown: the index was not built over it", got, known)
	}
}

// A partial value suggests what the grammar's own match would let it filter
// on: case-folded, a substring or a tight subsequence, in Values' order.
func TestSuggestMatchesAPartialValueAsTheGrammarDoes(t *testing.T) {
	index := app.NewIndex([]string{"participant", "source"}, records)
	cases := []struct {
		field, partial string
		want           []string
	}{
		{"participant", "", []string{"Ada@Acme.example", "ada@acme.example", "bob@acme.example"}},
		{"participant", "ADA", []string{"Ada@Acme.example", "ada@acme.example"}},
		{"source", "tms", []string{"teams"}},
		{"source", "tzzzzzs", nil},
	}
	for _, c := range cases {
		got, known := index.Suggest(c.field, c.partial)
		if !known || !slices.Equal(got, c.want) {
			t.Errorf("Suggest(%q, %q) = %v, %t; want %v, true", c.field, c.partial, got, known, c.want)
		}
	}
	if _, known := index.Suggest("colour", "g"); known {
		t.Error("Suggest on a field the index was not built over answered as known")
	}
}
