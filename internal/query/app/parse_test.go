package app_test

import (
	"reflect"
	"testing"

	"github.com/morris-frank/cappy/internal/query/app"
)

// Parse hands a surface the grammar's reading as plain values: known fields
// under their canonical name, free text with no field, an unknown field kept
// apart as typed.
func TestParseHandsTheGrammarsReadingAsPlainValues(t *testing.T) {
	got := app.Parse(`soil who:ada -Source:teams lab:x "two words"`, map[string]string{"who": "participant", "source": "source"})
	want := app.Parsed{
		Terms: []app.Term{
			{Value: "soil"},
			{Field: "participant", Value: "ada"},
			{Field: "source", Value: "teams", Negated: true},
			{Value: "two words", Quoted: true},
		},
		Unknown: []app.Term{{Field: "lab", Value: "x"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse = %#v, want %#v", got, want)
	}
}

// A term typed back parses to itself, so a link carrying one keeps it.
func TestATermTypedBackParsesToItself(t *testing.T) {
	fields := map[string]string{"participant": "participant"}
	for _, line := range []string{"soil", `"two words"`, "-draft", `participant:"ada l"`, "-participant:bob"} {
		parsed := app.Parse(line, fields)
		if len(parsed.Terms) != 1 {
			t.Fatalf("Parse(%q) = %#v, want one term", line, parsed)
		}
		if back := parsed.Terms[0].String(); back != line {
			t.Errorf("Parse(%q).Terms[0].String() = %q", line, back)
		}
	}
}
