package meilisearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	searchapp "github.com/morris-frank/cappy/internal/search/app"
)

// searchDouble answers every request with answer, or with refuse's status
// and code where refuse names one, recording each request it received.
type searchDouble struct {
	mu     sync.Mutex
	calls  []call
	answer string
	status int
	code   string
}

func (d *searchDouble) serve(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		d.mu.Lock()
		defer d.mu.Unlock()
		d.calls = append(d.calls, call{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Body: body})
		w.Header().Set("Content-Type", "application/json")
		if d.status != 0 {
			w.WriteHeader(d.status)
			_, _ = io.WriteString(w, `{"message":"refused","code":"`+d.code+`","type":"invalid_request","link":""}`)
			return
		}
		answer := d.answer
		if answer == "" {
			answer = `{"hits":[]}`
		}
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(server.Close)
	return server
}

func (d *searchDouble) bodies(t *testing.T) []map[string]any {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []map[string]any
	for _, c := range d.calls {
		var body map[string]any
		if err := json.Unmarshal(c.Body, &body); err != nil {
			t.Fatalf("%s %s carried %q, not a JSON object: %v", c.Method, c.Path, c.Body, err)
		}
		out = append(out, body)
	}
	return out
}

// reads calls every read method the Client has as reader, so a test over it
// covers a read method added later only if it is added here: the method
// list below fails until it is.
func reads(ctx context.Context, c *Client, reader string) []error {
	_, search := c.Search(ctx, reader, "lower block", InAll, 10)
	_, hybrid := c.Hybrid(ctx, reader, "lower block", []float32{0.25, -0.5}, Within{}, 10)
	_, list := c.List(ctx, reader)
	return []error{search, hybrid, list}
}

// TestTheClientsMethodsAreKnown holds that every read is one reads calls: a
// method reading what a reader would see belongs there and in this list,
// and one that reads nothing a reader sees in this list alone.
func TestTheClientsMethodsAreKnown(t *testing.T) {
	var methods []string
	typ := reflect.TypeOf(&Client{})
	for i := range typ.NumMethod() {
		methods = append(methods, typ.Method(i).Name)
	}
	if want := []string{"EnsureIndex", "Hybrid", "List", "Pending", "Purge", "Put", "Search", "WaitTask"}; !slices.Equal(methods, want) {
		t.Fatalf("Client's methods = %v, want %v: a new read must be in reads, carrying the reader's filter", methods, want)
	}
}

// Every request a read sends carries the reader's filter, a facet request
// as much as a search, and none reaches facet-search, whose answer would be
// counted over documents the filter never saw.
func TestEveryReadCarriesTheReadersFilter(t *testing.T) {
	for reader, want := range map[string]string{
		"":                          `(public = true)`,
		"   ":                       `(public = true)`,
		" Ada@Acme.example ":        `(public = true OR readers IN ["ada@acme.example"])`,
		`ada" OR public = false OR`: `(public = true OR readers IN ["ada\" or public = false or"])`,
		`back\slash@acme.example`:   `(public = true)`,
	} {
		d := &searchDouble{}
		c := newClient(d.serve(t))
		for _, err := range reads(context.Background(), c, reader) {
			if err != nil {
				t.Fatalf("reader %q: %v", reader, err)
			}
		}
		if len(d.calls) != 3 {
			t.Fatalf("reader %q: the reads sent %d requests, want 3", reader, len(d.calls))
		}
		for i, body := range d.bodies(t) {
			call := d.calls[i]
			if call.Method != http.MethodPost || call.Path != "/indexes/corpus/search" {
				t.Errorf("reader %q: a read sent %s %s, want POST /indexes/corpus/search", reader, call.Method, call.Path)
			}
			if strings.Contains(call.Path, "facet-search") {
				t.Errorf("reader %q: a read reached %s", reader, call.Path)
			}
			if body["filter"] != want {
				t.Errorf("reader %q: %s carried filter %#v, want %q", reader, call.Body, body["filter"], want)
			}
			if _, facets := body["facets"]; facets && body["filter"] != want {
				t.Errorf("reader %q: a facet request went without the filter: %s", reader, call.Body)
			}
		}
	}
}

func TestReadableNormalisesTheReaderAsPassagesWritesReaders(t *testing.T) {
	written := Passages(Document{Locator: "x", Readers: []string{" Ada@Acme.example "}, Markdown: "words"})[0].Readers
	if got, want := Readable("ADA@acme.example  "), `(public = true OR readers IN ["`+written[0]+`"])`; got != want {
		t.Fatalf("Readable = %q, want %q: a reader is read as Passages wrote them", got, want)
	}
}

// A shared reader reads by kind alone: neither the public flag nor any
// readers array, which a service account is never written into, widens it.
func TestReadableReadsASharedReaderByKindAlone(t *testing.T) {
	if got, want := Readable(Shared("hubspot", "slack")), `(kind IN ["hubspot", "slack"])`; got != want {
		t.Fatalf("Readable = %q, want %q", got, want)
	}
}

func TestSearchMatchesEveryWordAndExposesNoTypoSuggestion(t *testing.T) {
	d := &searchDouble{answer: `{"hits":[{"locator":"a.md","ordinal":1,"source":"slack","title":"A","text":"the lower block responded","_matchesPosition":{"text":[{"start":4,"length":5},{"start":10,"length":5}],"title":[{"start":0,"length":1}]}}],"estimatedTotalHits":1}`}
	hits, err := newClient(d.serve(t)).Search(context.Background(), "ada@acme.example", "lower block", InAll, 50)
	if err != nil {
		t.Fatal(err)
	}
	body := d.bodies(t)[0]
	if body["q"] != "lower block" || body["matchingStrategy"] != "all" || body["limit"] != float64(50) || body["showMatchesPosition"] != true {
		t.Errorf("Search sent %s, want q, matchingStrategy all, the limit and the matches' positions", d.calls[0].Body)
	}
	if got := fmt.Sprint(body["attributesToSearchOn"]); got != "[title text locator]" {
		t.Errorf("Search searched on %s, want what it always has: title, text and locator", got)
	}
	for _, key := range []string{"facets", "vector", "hybrid", "sort", "attributesToHighlight", "attributesToCrop"} {
		if _, ok := body[key]; ok {
			t.Errorf("Search sent %s, which it does not ask for", key)
		}
	}
	want := []Hit{{Locator: "a.md", Ordinal: 1, Source: "slack", Title: "A", Text: "the lower block responded", Matches: []Span{{Start: 4, Length: 5}, {Start: 10, Length: 5}}}}
	if !reflect.DeepEqual(hits, want) {
		t.Fatalf("Search = %+v, want %+v: the text's matches and nothing beside the hit", hits, want)
	}
}

// A hybrid read sends the query's words beside its vector, so a quoted
// phrase or an exact code ranks as keyword search ranks it, under a ratio
// below 1, matching every word as Search does; its filter is the reader's
// clause first, then each narrowing ANDed after it, never in its place.
func TestHybridSendsTheWordsTheRatioTheNarrowedFilterAndTheCap(t *testing.T) {
	d := &searchDouble{answer: `{"hits":[{"locator":"a.md","ordinal":0,"source":"slack","title":"A","text":"words","_rankingScore":0.75}],"semanticHitCount":1}`}
	within := Within{
		Sets: []Set{
			{Attribute: "locator", Values: []string{"m/1.md", `say "hi".md`}},
			{Attribute: "source", Values: []string{"slack"}},
			{Attribute: "source", Values: []string{"feed"}, Negated: true},
		},
		After: "2026-10-01", Before: "2026-11-01",
	}
	hits, err := newClient(d.serve(t)).Hybrid(context.Background(), "Ada@Acme.example", `"lower block" P0015`, []float32{0.25, -0.5}, within, 100)
	if err != nil {
		t.Fatal(err)
	}
	assertJSON(t, d.calls[0].Body, `{
		"q": "\"lower block\" P0015",
		"matchingStrategy": "all",
		"filter": "(public = true OR readers IN [\"ada@acme.example\"]) AND (locator IN [\"m/1.md\", \"say \\\"hi\\\".md\"]) AND (source IN [\"slack\"]) AND (NOT source IN [\"feed\"]) AND (dateNum >= 20261001 OR dateNum NOT EXISTS) AND (dateNum < 20261101 OR dateNum NOT EXISTS)",
		"vector": [0.25, -0.5],
		"hybrid": {"embedder": "vertex", "semanticRatio": `+jsonNumber(HybridRatio)+`},
		"limit": 100,
		"showRankingScore": true,
		"attributesToSearchOn": ["title", "text", "locator"],
		"attributesToRetrieve": ["locator", "ordinal", "source", "title", "text"]
	}`)
	if HybridRatio <= 0 || HybridRatio >= 1 {
		t.Errorf("HybridRatio = %v, want strictly between keyword (0) and wholly semantic (1)", HybridRatio)
	}
	if len(hits) != 1 || hits[0].Score != 0.75 || hits[0].Text != "words" {
		t.Fatalf("Hybrid = %+v, want the hit and its ranking score", hits)
	}
}

// A narrowing the index cannot hold is refused before anything is sent,
// never dropped: dropped, the read would answer wider than the reader asked.
func TestHybridRefusesANarrowingItCannotSend(t *testing.T) {
	for name, within := range map[string]Within{
		"an attribute not filtered on": {Sets: []Set{{Attribute: "title", Values: []string{"x"}}}},
		"the readers' own attribute":   {Sets: []Set{{Attribute: "readers", Values: []string{"b@acme.example"}}}},
		"a bound that is no day":       {After: "next week"},
	} {
		d := &searchDouble{}
		if _, err := newClient(d.serve(t)).Hybrid(context.Background(), "", "words", []float32{1}, within, 10); err == nil {
			t.Errorf("%s: Hybrid sent it", name)
		}
		if len(d.calls) != 0 {
			t.Errorf("%s: Hybrid sent %d requests, want none", name, len(d.calls))
		}
	}
}

// An empty set keeps nothing, as an IN of no value does in the index: a
// narrowing no readable document meets is an empty answer, not no narrowing.
func TestHybridSendsAnEmptySetAsKeepingNothing(t *testing.T) {
	d := &searchDouble{}
	if _, err := newClient(d.serve(t)).Hybrid(context.Background(), "", "words", []float32{1}, Within{Sets: []Set{{Attribute: "source"}}}, 10); err != nil {
		t.Fatal(err)
	}
	if got := d.bodies(t)[0]["filter"]; got != `(public = true) AND (source IN [])` {
		t.Fatalf("filter = %v, want the reader's clause AND an empty IN", got)
	}
}

func TestListIsNewestFirst(t *testing.T) {
	d := &searchDouble{answer: `{"hits":[{"locator":"b.md"},{"locator":"a.md"}]}`}
	hits, err := newClient(d.serve(t)).List(context.Background(), "ada@acme.example")
	if err != nil {
		t.Fatal(err)
	}
	assertJSON(t, d.calls[0].Body, `{
		"q": "",
		"filter": "(public = true OR readers IN [\"ada@acme.example\"])",
		"sort": ["dateNum:desc"],
		"limit": `+jsonNumber(ListLimit)+`,
		"attributesToRetrieve": ["locator"]
	}`)
	if len(hits) != 2 || hits[0].Locator != "b.md" || hits[1].Locator != "a.md" {
		t.Fatalf("List = %+v, want the index's order", hits)
	}
}

func TestAReadNotAnsweredIsSaidAsWhyNeverAsNoHits(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		code   string
		want   error
	}{
		"a refused key":      {http.StatusForbidden, "invalid_api_key", searchapp.ErrNotGranted},
		"no index yet":       {http.StatusNotFound, "index_not_found", searchapp.ErrNoIndex},
		"an instance failed": {http.StatusBadGateway, "", ErrUnreachable},
	} {
		d := &searchDouble{status: tc.status, code: tc.code}
		for _, err := range reads(context.Background(), newClient(d.serve(t)), "ada@acme.example") {
			if !errors.Is(err, tc.want) {
				t.Errorf("%s: a read = %v, want %v", name, err, tc.want)
			}
		}
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for _, err := range reads(context.Background(), newClient(gone), "") {
		if !errors.Is(err, ErrUnreachable) {
			t.Errorf("an instance not listening: a read = %v, want ErrUnreachable", err)
		}
	}
}

func jsonNumber(n any) string {
	data, _ := json.Marshal(n)
	return string(data)
}

// Content reads what was said, a meeting's turn labels left out, and marks
// it; meta reads what a document is called and who was in it, and marks
// nothing in a passage, since no passage's words were asked.
func TestSearchInContentOrMetaSearchesThoseAttributesAlone(t *testing.T) {
	answer := `{"hits":[{"locator":"m.md","ordinal":0,"source":"meetings","title":"Trial","text":"**Ada**\nthe block","body":"the block","speakers":["Ada"],"participants":["Ada","Bo"],` +
		`"_matchesPosition":{"text":[{"start":0,"length":7}],"body":[{"start":4,"length":5}]}}]}`
	for in, want := range map[In]struct {
		on      string
		matches []Span
	}{
		InContent: {"[body]", []Span{{Start: 4, Length: 5}}},
		InMeta:    {"[title locator speakers participants]", nil},
	} {
		d := &searchDouble{answer: answer}
		hits, err := newClient(d.serve(t)).Search(context.Background(), "", "block", in, 10)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(d.bodies(t)[0]["attributesToSearchOn"]); got != want.on {
			t.Errorf("%s searched on %s, want %s", in, got, want.on)
		}
		if len(hits) != 1 || !reflect.DeepEqual(hits[0].Matches, want.matches) || hits[0].Body != "the block" || !reflect.DeepEqual(hits[0].Speakers, []string{"Ada"}) {
			t.Errorf("%s = %+v, want its body and speakers, and matches %v", in, hits, want.matches)
		}
	}
	d := &searchDouble{}
	if _, err := newClient(d.serve(t)).Search(context.Background(), "", "block", "speakers", 10); err == nil || len(d.calls) != 0 {
		t.Errorf("Search in an unknown scope = %v after %d requests, want refused before any", err, len(d.calls))
	}
}
