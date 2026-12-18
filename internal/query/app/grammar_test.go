package app_test

import (
	"reflect"
	"testing"

	"github.com/morris-frank/cappy/internal/query/app"
)

var grammarFields = map[string]string{"from": "sender", "sender": "sender", "Repo": "repository"}

func TestParse(t *testing.T) {
	free := func(v string) app.Term { return app.Term{Value: v} }
	cases := []struct {
		name    string
		input   string
		terms   []app.Term
		unknown []app.Term
	}{
		{name: "empty", input: ""},
		{name: "whitespace only", input: " \t\n "},
		{name: "bare words are free text", input: "soil  trial", terms: []app.Term{free("soil"), free("trial")}},
		{name: "field term", input: "from:jo", terms: []app.Term{{Field: "sender", Value: "jo"}}},
		{name: "alias and case fold to the canonical field", input: "SENDER:jo repo:mario", terms: []app.Term{
			{Field: "sender", Value: "jo"}, {Field: "repository", Value: "mario"},
		}},
		{name: "free and field terms keep input order", input: "a from:b c", terms: []app.Term{
			free("a"), {Field: "sender", Value: "b"}, free("c"),
		}},
		{name: "value keeps later colons", input: "repo:a:b", terms: []app.Term{{Field: "repository", Value: "a:b"}}},
		{name: "quoted phrase is one term", input: `"two words" x`, terms: []app.Term{
			{Value: "two words", Quoted: true}, free("x"),
		}},
		{name: "quoted value", input: `from:"jo smith"`, terms: []app.Term{{Field: "sender", Value: "jo smith", Quoted: true}}},
		{name: "colon inside quotes is text", input: `"from:jo"`, terms: []app.Term{{Value: "from:jo", Quoted: true}}},
		{name: "minus inside quotes is text", input: `"-x"`, terms: []app.Term{{Value: "-x", Quoted: true}}},
		{name: "negated field", input: "-from:jo", terms: []app.Term{{Field: "sender", Value: "jo", Negated: true}}},
		{name: "negated quoted value", input: `-from:"jo s"`, terms: []app.Term{{Field: "sender", Value: "jo s", Negated: true, Quoted: true}}},
		{name: "negated word", input: "-draft", terms: []app.Term{{Value: "draft", Negated: true}}},
		{name: "negated phrase", input: `-"a b"`, terms: []app.Term{{Value: "a b", Negated: true, Quoted: true}}},
		{name: "minus inside a word is text", input: "re-run", terms: []app.Term{free("re-run")}},
		{name: "unknown field is returned as such", input: "x Status:open -lab:y", terms: []app.Term{free("x")}, unknown: []app.Term{
			{Field: "Status", Value: "open"}, {Field: "lab", Value: "y", Negated: true},
		}},
		{name: "lone minus is free text", input: "-", terms: []app.Term{free("-")}},
		{name: "field with no value is free text", input: "from:", terms: []app.Term{free("from:")}},
		{name: "empty quoted value is a field term", input: `from:""`, terms: []app.Term{{Field: "sender", Quoted: true}}},
		{name: "no field name is free text", input: ":jo", terms: []app.Term{free(":jo")}},
		{name: "unterminated quote runs to the end", input: `a "b c`, terms: []app.Term{free("a"), {Value: "b c", Quoted: true}}},
		{name: "unterminated quoted value", input: `from:"jo sm`, terms: []app.Term{{Field: "sender", Value: "jo sm", Quoted: true}}},
		{name: "empty quotes are an empty phrase", input: `""`, terms: []app.Term{{Quoted: true}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := app.Parse(c.input, grammarFields)
			if !reflect.DeepEqual(got.Terms, c.terms) {
				t.Errorf("Terms = %#v, want %#v", got.Terms, c.terms)
			}
			if !reflect.DeepEqual(got.Unknown, c.unknown) {
				t.Errorf("Unknown = %#v, want %#v", got.Unknown, c.unknown)
			}
		})
	}
}

func TestParseWithNoFieldsMakesEveryFieldUnknown(t *testing.T) {
	got := app.Parse("from:jo", nil)
	want := []app.Term{{Field: "from", Value: "jo"}}
	if len(got.Terms) != 0 || !reflect.DeepEqual(got.Unknown, want) {
		t.Fatalf("got %#v, want only Unknown %#v", got, want)
	}
}

func TestFuzzy(t *testing.T) {
	cases := []struct {
		needle, haystack string
		want             bool
	}{
		{"", "anything", true},
		{"", "", true},
		{"x", "", false},
		{"ac", "Acme", true},
		{"SOIL", "topsoil", true},
		{"prj", "project", true},
		{"mtg", "meeting", false},
		{"pj", "p--j", true},
		{"pj", "p---j", false},
		{"pj", "p---j pj", true},
		{"pj", "p---j p.j", true},
		{"ab", "ba", false},
		{"ünï", "ÜNÏCODE", true},
		{"two words", "has two words in it", true},
	}
	for _, c := range cases {
		if got := app.Fuzzy(c.needle, c.haystack); got != c.want {
			t.Errorf("Fuzzy(%q, %q) = %v, want %v", c.needle, c.haystack, got, c.want)
		}
	}
}
