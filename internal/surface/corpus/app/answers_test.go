package app

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/console"
)

// TestEachAnswerIsItsOperationsEnvelopeByteForByte pins Search, List and
// Fetch's whole results — operation, status, summary and the versioned
// payload's JSON both surfaces send — an empty corpus answering empty lists and
// never null.
func TestEachAnswerIsItsOperationsEnvelopeByteForByte(t *testing.T) {
	ctx := context.Background()
	held := NewAnswers(&fakeCorpus{docs: []Document{slackDoc()}}, nil)
	empty := NewAnswers(&fakeCorpus{}, nil)
	for _, c := range []struct {
		name      string
		answer    Operation
		arg       string
		operation string
		summary   string
		data      string
	}{
		{"search", held.Search, "nitrogen", "document-search", "1 hits in public", `{"schemaVersion":1,"scope":"public","query":"nitrogen","hits":[{"source":"slack","title":"trial","locator":"slack/channels/C1/messages/1","line":"nitrogen on plot 4"}]}`},
		{"search nothing", empty.Search, "zzz", "document-search", "0 hits in public", `{"schemaVersion":1,"scope":"public","query":"zzz","hits":[]}`},
		{"list", held.List, "", "document-list", "1 documents in public", `{"schemaVersion":1,"scope":"public","documents":[{"source":"slack","title":"trial","locator":"slack/channels/C1/messages/1","excerpt":"nitrogen on plot 4"}]}`},
		{"list nothing", empty.List, "", "document-list", "0 documents in public", `{"schemaVersion":1,"scope":"public","documents":[]}`},
		{"fetch", held.Fetch, "slack/channels/C1/messages/1", "document-read", "one document", `{"schemaVersion":1,"document":{"source":"slack","title":"trial","locator":"slack/channels/C1/messages/1","markdown":"nitrogen on plot 4"}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			result, err := c.answer(ctx, c.arg)
			if err != nil {
				t.Fatal(err)
			}
			if result.Operation != c.operation || result.Status != console.StatusOK || result.Summary != c.summary {
				t.Errorf("result = %s %s %q, want %s ok %q", result.Operation, result.Status, result.Summary, c.operation, c.summary)
			}
			data, err := json.Marshal(result.Data)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != c.data {
				t.Errorf("data =\n%s\nwant\n%s", data, c.data)
			}
		})
	}
}

// TestEachAnswersFailureKeepsItsWords pins the errors Search, List and Fetch
// return: a missing argument, an absent document, and the corpus's own
// failure wrapped in the operation's words.
func TestEachAnswersFailureKeepsItsWords(t *testing.T) {
	ctx := context.Background()
	failure := errors.New("disk gone")
	failing := NewAnswers(&fakeCorpus{failing: failure}, nil)
	empty := NewAnswers(&fakeCorpus{}, nil)
	for _, c := range []struct {
		name   string
		answer Operation
		arg    string
		want   string
		is     error
	}{
		{"search blank", empty.Search, " ", ErrInvalidArgument.Error(), ErrInvalidArgument},
		{"fetch blank", empty.Fetch, "", ErrInvalidArgument.Error(), ErrInvalidArgument},
		{"fetch absent", empty.Fetch, "slack/nowhere", ErrNotFound.Error(), ErrNotFound},
		{"search failing", failing.Search, "x", "search the corpus: disk gone", failure},
		{"list failing", failing.List, "", "list the corpus: disk gone", failure},
		{"fetch failing", failing.Fetch, "x", "fetch from the corpus: disk gone", failure},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := c.answer(ctx, c.arg)
			if err == nil || err.Error() != c.want || !errors.Is(err, c.is) {
				t.Errorf("err = %v, want %q wrapping %v", err, c.want, c.is)
			}
		})
	}
}

// TestPiecesPinsEachKindOfHit pins Pieces' whole output for the hits the page
// draws: an exact hit cut at its marks, a by-meaning hit with none, one whose
// marks run to both ends, and an empty line, a bad mark dropped, not trusted.
func TestPiecesPinsEachKindOfHit(t *testing.T) {
	for _, c := range []struct {
		name string
		hit  Hit
		want []Piece
	}{
		{"exact", Hit{Line: "nitrogen on plot 4", Marks: []Mark{{12, 16}}}, []Piece{{Text: "nitrogen on "}, {Text: "plot", Marked: true}, {Text: " 4"}}},
		{"by meaning", Hit{Line: "nitrogen on plot 4"}, []Piece{{Text: "nitrogen on plot 4"}}},
		{"highlighted end to end", Hit{Line: "seed treatment", Marks: []Mark{{0, 4}, {4, 5}, {5, 14}}}, []Piece{{Text: "seed", Marked: true}, {Text: " ", Marked: true}, {Text: "treatment", Marked: true}}},
		{"bad marks dropped", Hit{Line: "soil", Marks: []Mark{{2, 2}, {3, 9}, {1, 3}, {0, 1}}}, []Piece{{Text: "s"}, {Text: "oi", Marked: true}, {Text: "l"}}},
		{"empty", Hit{}, nil},
		{"empty with marks", Hit{Marks: []Mark{{0, 1}}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.hit.Pieces(); !slices.Equal(got, c.want) {
				t.Errorf("Pieces() = %#v, want %#v", got, c.want)
			}
		})
	}
}

// TestPersonKeysPinsEachJoin pins how personKeys writes each spelling, and
// what it says an address is, for each join its doc comment lists.
func TestPersonKeysPinsEachJoin(t *testing.T) {
	type ws = map[string]string
	for _, c := range []struct {
		name    string
		entries []Entry
		written ws
		said    ws
	}{
		{"a source pairs a name with an address", []Entry{{Participants: []string{"Julia Jehn"}, Names: ws{"JJ@x.com": "Julia Jehn"}}}, ws{"Julia Jehn": "jj@x.com", "JJ@X.com": "jj@x.com"}, ws{"jj@x.com": "Julia Jehn"}},
		{"a one-word name paired with two addresses stays apart", []Entry{{Names: ws{"a@x.com": "Kai"}}, {Names: ws{"b@x.com": "Kai"}}}, ws{"Kai": "Kai", "a@x.com": "a@x.com", "b@x.com": "b@x.com"}, ws{}},
		{"a list's slip pairs no one", []Entry{{Names: ws{"a@x.com": "Ann Lee"}}, {Names: ws{"a@x.com": "Ann Lee"}}, {Names: ws{"a@x.com": "Bo Ng"}}}, ws{"Ann Lee": "a@x.com", "Bo Ng": "Bo Ng"}, ws{"a@x.com": "Ann Lee"}},
		{"case, accents, Surname, Given and a trailing (…) or | …", []Entry{{Participants: []string{"Anna Müller", "anna muller", "Müller, Anna", "Anna Müller (Acme)", "Anna Muller | Ops"}}}, ws{"anna muller": "Anna Muller | Ops", "Müller, Anna": "Anna Muller | Ops", "ANNA MÜLLER": "Anna Muller | Ops"}, ws{}},
		{"a full name cut short", []Entry{{Participants: []string{"Bruno Steiner", "Bruno St"}}}, ws{"Bruno St": "Bruno Steiner", "Bruno Steiner": "Bruno Steiner"}, ws{}},
		{"a name cut short two ways stays apart", []Entry{{Participants: []string{"Bruno Steiner", "Bruno Stark", "Bruno St"}}}, ws{"Bruno St": "Bruno St"}, ws{}},
		{"a local part spelling a full name", []Entry{{Participants: []string{"julia.jehn@x.com", "Julia Jehn"}}}, ws{"Julia Jehn": "julia.jehn@x.com", "Julia.Jehn@X.com": "julia.jehn@x.com"}, ws{"julia.jehn@x.com": "Julia Jehn"}},
		{"a bare first name only one full name begins with", []Entry{{Participants: []string{"Bruno Steiner", "Bruno"}}}, ws{"Bruno": "Bruno Steiner", "bruno": "Bruno Steiner"}, ws{}},
		{"a bare first name two full names begin with stays apart", []Entry{{Participants: []string{"Bruno Steiner", "Bruno Keller", "Bruno"}}}, ws{"Bruno": "Bruno"}, ws{}},
		{"a local part only one full name begins with", []Entry{{Participants: []string{"Bruno Steiner", "bruno@x.com"}}}, ws{"Bruno Steiner": "bruno@x.com"}, ws{"bruno@x.com": "Bruno Steiner"}},
		{"a bare first name its local part spells, no full name known", []Entry{{Participants: []string{"Kai", "kai@x.com"}}}, ws{"Kai": "kai@x.com"}, ws{"kai@x.com": "Kai"}},
		{"a phrase a summary wrote is no full name", []Entry{{Others: []string{"Bruno reinforced"}, Participants: []string{"Bruno"}}}, ws{"Bruno": "Bruno", "Bruno reinforced": "Bruno reinforced"}, ws{}},
		{"written as the most-used address, said by the fullest name", []Entry{{Participants: []string{"Julia"}, Names: ws{"j@x.com": "Julia Jehn"}}, {Names: ws{"julia@y.com": "Julia Jehn"}}, {Names: ws{"julia@y.com": "Julia Jehn"}}}, ws{"Julia": "julia@y.com", "j@x.com": "julia@y.com", "Julia Jehn": "julia@y.com", "Unknown@Z.com": "unknown@z.com", "Nobody Known": "Nobody Known"}, ws{"julia@y.com": "Julia Jehn"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			person, said := personKeys(c.entries)
			for in, want := range c.written {
				if got := person(in); got != want {
					t.Errorf("person(%q) = %q, want %q", in, got, want)
				}
			}
			if !maps.Equal(said, c.said) {
				t.Errorf("said = %v, want %v", said, c.said)
			}
		})
	}
}
