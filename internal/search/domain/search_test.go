package domain

import (
	"reflect"
	"testing"
)

func TestOneLineMustHoldEveryWordInOrder(t *testing.T) {
	docs := []Document{
		{Source: "slack", Title: "one", Locator: "a", Markdown: "# one\n\nthe seed treatment trial"},
		{Source: "slack", Title: "two", Locator: "b", Markdown: "# two\n\nseed here\n\ntreatment there"},
		{Source: "slack", Title: "three", Locator: "c", Markdown: "# three\n\ntreatment before seed"},
		{Source: "slack", Title: "four", Locator: "d", Markdown: "# four\n\nseed coating, then treatment"},
	}

	// Two lines holding a word each are no hit, nor a line holding them out
	// of order; words between the query's do not matter.
	got := Search(docs, "seed treatment")
	if len(got) != 2 || got[0].Locator != "a" || got[1].Locator != "d" {
		t.Fatalf("Search() = %v, want a and d alone", got)
	}
}

func TestAWordMatchesOnlyAWholeWord(t *testing.T) {
	docs := []Document{
		{Locator: "url", Markdown: "sourceUrl: https://teams.microsoft.com/l/meetup-join/seedtreatments"},
		{Locator: "partial", Markdown: "seeds treated"},
		{Locator: "punctuated", Markdown: "(Seed) treatment."},
	}
	got := Search(docs, "seed treatment")
	if len(got) != 1 || got[0].Locator != "punctuated" {
		t.Errorf("Search() = %v, want the punctuated line alone", got)
	}
	if got := Search(docs, "source"); len(got) != 0 {
		t.Errorf("Search(source) = %v, want nothing: sourceUrl is one word", got)
	}
}

func TestCaseIsIgnoredAndTheLineMarksEachWord(t *testing.T) {
	docs := []Document{{
		Source: "teams", Title: "Standup", Locator: "sha256:x",
		Markdown: "# Standup\n\nwe spoke about nitrogen\nNitrogen TRIAL on plot 4\n",
	}}

	got := Search(docs, "nitrogen trial")
	want := []Hit{{Source: "teams", Title: "Standup", Locator: "sha256:x", Line: "Nitrogen TRIAL on plot 4", Marks: []Span{{0, 8}, {9, 14}}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Search() = %v, want %v", got, want)
	}
}

func TestATitleOrLocatorAloneIsAHit(t *testing.T) {
	docs := []Document{{Title: "Fusarium review", Locator: "sha256:abc", Markdown: "nothing relevant"}}
	if got := Search(docs, "fusarium"); len(got) != 1 || got[0].Line != "Fusarium review" {
		t.Errorf("Search(fusarium) = %v, want the title as the line", got)
	}
	if got := Search(docs, "sha256:abc"); len(got) != 1 || got[0].Line != "sha256:abc" {
		t.Errorf("Search(locator) = %v, want the locator as the line", got)
	}
}

// A content hash is a locator to look up whole, never text a short query
// lands in: a fragment of its 64 hex digits — the kind of query a reader types
// first — matches no row, which a hash matched character by character would.
func TestAContentHashFragmentIsNotSearchable(t *testing.T) {
	hash := "sha256:cafe0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	docs := []Document{{Title: "Weekly standup", Locator: hash, Markdown: "# Weekly standup\n"}}
	for _, query := range []string{"cafe", "0123", "cafe0123"} {
		if got := Search(docs, query); len(got) != 0 {
			t.Errorf("Search(%q) = %v, want nothing from a fragment of the hash", query, got)
		}
	}
}

func TestTheOrderIsTheCallersAndNeverAScore(t *testing.T) {
	docs := []Document{
		{Locator: "newest", Markdown: "trial"},
		{Locator: "older", Markdown: "trial trial trial"},
	}
	got := Search(docs, "trial")
	if len(got) != 2 || got[0].Locator != "newest" || got[1].Locator != "older" {
		t.Errorf("Search() = %v, want the order the documents arrived in", got)
	}
}

func TestAQueryWithNoWordMatchesNothing(t *testing.T) {
	for _, query := range []string{"   ", "!!"} {
		if got := Search([]Document{{Markdown: "anything !!"}}, query); len(got) != 0 {
			t.Errorf("Search(%q) = %v, want nothing: no word is no question", query, got)
		}
	}
}
