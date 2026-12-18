package domain

import (
	"reflect"
	"testing"
)

func fulltextOf(t *testing.T, docs ...[4]string) Index {
	t.Helper()
	b := NewBuilder()
	for _, d := range docs {
		b.Add(d[0], d[1], CountTerms(d[2], d[3]))
	}
	ix, err := OpenIndex(b.Encode())
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

func rankedIDs(ranked []Ranked) []string {
	ids := []string{}
	for _, r := range ranked {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestFullTextToleratesATypoAndCompletesAPrefix(t *testing.T) {
	ix := fulltextOf(t,
		[4]string{"a", "1", "", "we chose bleve for the index"},
		[4]string{"b", "1", "", "the embeddings are deferred"},
		[4]string{"c", "1", "", "nothing relevant here"},
	)
	for query, want := range map[string][]string{
		"bleev":       {"a"}, // a transposition
		"blevee":      {"a"}, // an insertion
		"embedd":      {"b"}, // a prefix
		"embedings":   {"b"}, // a deletion
		"bleve embed": {},    // every word is required
	} {
		if got := rankedIDs(ix.Search(query, 10).Ranked); !reflect.DeepEqual(got, want) {
			t.Errorf("Search(%q) = %v, want %v", query, got, want)
		}
	}
}

func TestFullTextRanksAnExactTitleWordFirst(t *testing.T) {
	ix := fulltextOf(t,
		[4]string{"body", "1", "unrelated", "a long talk that mentions nitrogen once among many other words here"},
		[4]string{"title", "1", "nitrogen trial", "short"},
		[4]string{"fuzzy", "1", "", "nitrogenn"},
	)
	if got := rankedIDs(ix.Search("nitrogen", 10).Ranked); !reflect.DeepEqual(got, []string{"title", "body", "fuzzy"}) {
		t.Errorf("ranking = %v, want the title first and the typo last", got)
	}
	if got := rankedIDs(ix.Search("nitrogen", 1).Ranked); !reflect.DeepEqual(got, []string{"title"}) {
		t.Errorf("limit 1 = %v", got)
	}
}

func TestFullTextKeepsOnlyTheNamedDocumentsOnRebuild(t *testing.T) {
	b := NewBuilder()
	b.Add("a", "1", CountTerms("", "alpha shared"))
	b.Add("b", "1", CountTerms("", "beta shared"))
	again, err := DecodeBuilder(b.Encode())
	if err != nil {
		t.Fatal(err)
	}
	again.Keep(func(id, version string) bool { return id == "b" })
	again.Add("c", "2", CountTerms("", "gamma shared"))
	ix, err := OpenIndex(again.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if got := ix.Versions(); !reflect.DeepEqual(got, map[string]string{"b": "1", "c": "2"}) {
		t.Errorf("versions = %v", got)
	}
	if got := rankedIDs(ix.Search("alpha", 10).Ranked); len(got) != 0 {
		t.Errorf("a dropped document is still found: %v", got)
	}
	if got := rankedIDs(ix.Search("shared", 10).Ranked); len(got) != 2 {
		t.Errorf("shared = %v, want b and c", got)
	}
}

func TestSnippetIsTheLineHoldingMostQueryWords(t *testing.T) {
	text := "first line about bleve\nwe chose Bleve for the index today\nlast"
	ix := fulltextOf(t, [4]string{"a", "1", "", text})
	if got := Snippet(text, ix.Search("bleev indx", 10).Terms); got != "we chose Bleve for the index today" {
		t.Errorf("snippet = %q", got)
	}
}

func TestFullTextSearchRanksAndCutsToTheLimit(t *testing.T) {
	ix := fulltextOf(t,
		[4]string{"tie1", "1", "", "soil carbon"},
		[4]string{"title", "1", "soil", "carbon"},
		[4]string{"tie2", "1", "", "soil carbon"},
		[4]string{"typo", "1", "", "soill carbon"},
		[4]string{"half", "1", "", "soil only"},
	)
	for _, tc := range []struct {
		name, query string
		limit       int
		want        []string
		terms       [][]string
	}{
		{"all, ties in document order", "soil carbon", 10, []string{"title", "tie1", "tie2", "typo"}, [][]string{{"soil", "soill"}, {"carbon"}}},
		{"cut to the limit", "soil carbon", 2, []string{"title", "tie1"}, [][]string{{"soil", "soill"}, {"carbon"}}},
		{"a repeated word counts once", "Soil soil CARBON", 10, []string{"title", "tie1", "tie2", "typo"}, [][]string{{"soil", "soill"}, {"carbon"}}},
		{"limit zero", "soil carbon", 0, []string{}, [][]string{{"soil", "soill"}, {"carbon"}}},
		{"negative limit", "soil carbon", -1, []string{}, [][]string{{"soil", "soill"}, {"carbon"}}},
		{"no word", " .,; ", 10, []string{}, [][]string{}},
		{"no match", "nitrogen", 10, []string{}, [][]string{{"nitrogen"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			found := ix.Search(tc.query, tc.limit)
			if found.Ranked == nil {
				t.Fatal("Ranked is nil, want empty")
			}
			if got := rankedIDs(found.Ranked); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ranked = %v, want %v", got, tc.want)
			}
			if !reflect.DeepEqual(found.Terms, tc.terms) {
				t.Errorf("terms = %v, want %v", found.Terms, tc.terms)
			}
		})
	}
}
