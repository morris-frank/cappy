package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/search/adapter/meilisearch"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// readableFilter is the one filter shape Readable writes. The double below
// answers no other, so a read whose filter it cannot parse fails the test
// rather than being answered unfiltered.
var readableFilter = regexp.MustCompile(`^\(public = true(?: OR readers IN \["((?:[^"\\]|\\")*)"\])?\)(?: AND \(.*\))?$`)

// kindFilter is the shape Readable writes for a shared reader, its kinds
// quoted in the first group.
var kindFilter = regexp.MustCompile(`^\(kind IN \[((?:"[^"]*"(?:, )?)+)\]\)(?: AND \(.*\))?$`)

// meiliIndex is a Meilisearch double holding passages, which answers
// POST /indexes/corpus/search by the filter's rule as Meilisearch applies
// it: a passage public, or one whose readers array holds the one reader.
// Distinct by locator; dateNum:desc sorts with no day last; a q alone
// matches passages holding every word; a vector, the words beside it or
// not, answers in held order, scored down from 0.9. A narrowing ANDed after
// the reader's clause is recorded and not applied. status, where set, refuses every request. GET /tasks answers
// pending, the tasks enqueued or processing, counting each read in
// taskReads, or refuses with tasksStatus, else status where it is no
// index_not_found.
type meiliIndex struct {
	mu          sync.Mutex
	passages    []meilisearch.Passage
	bodies      []map[string]any
	status      int
	code        string
	pending     []meilisearch.Task
	taskReads   int
	tasksStatus int
	// scores, where set, are the vector read's scores in held order, as
	// the index reports them unweighed after its hybrid merge.
	scores []float64
}

func (m *meiliIndex) serve(t *testing.T) *meilisearch.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Path == "/tasks" {
			m.taskReads++
			// An index never written has no tasks, which Meilisearch
			// answers rather than refusing.
			status := m.tasksStatus
			if status == 0 && m.status != http.StatusNotFound {
				status = m.status
			}
			if status != 0 {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"message":"refused","code":"`+m.code+`","type":"invalid_request","link":""}`)
				return
			}
			var pending []meilisearch.Task
			for _, task := range m.pending {
				if types := r.URL.Query().Get("types"); types == "" || slices.Contains(strings.Split(types, ","), task.Type) {
					pending = append(pending, task)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": append([]meilisearch.Task{}, pending...)})
			return
		}
		var body map[string]any
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, &body); err != nil || r.URL.Path != "/indexes/corpus/search" {
			t.Errorf("the double was sent %s %s %s", r.Method, r.URL.Path, data)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		m.bodies = append(m.bodies, body)
		if m.status != 0 {
			w.WriteHeader(m.status)
			_, _ = io.WriteString(w, `{"message":"refused","code":"`+m.code+`","type":"invalid_request","link":""}`)
			return
		}
		filter, _ := body["filter"].(string)
		parsed := readableFilter.FindStringSubmatch(filter)
		var kinds []string
		if shared := kindFilter.FindStringSubmatch(filter); shared != nil {
			for _, kind := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(shared[1], -1) {
				kinds = append(kinds, kind[1])
			}
			parsed = []string{"", ""}
		}
		everyone := kinds == nil && !strings.HasPrefix(filter, "(public") // meilisearch.Everyone's
		if everyone {
			parsed = []string{"", ""}
		}
		if parsed == nil {
			t.Errorf("a read carried filter %q, which is no reader's", filter)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reader := strings.ReplaceAll(parsed[1], `\"`, `"`)
		words := strings.Fields(strings.ToLower(stringOf(body["q"])))
		if _, hybrid := body["vector"]; hybrid {
			words = nil
		}
		seen := map[string]bool{}
		var hits []map[string]any
		for _, p := range m.passages {
			if kinds != nil && !slices.Contains(kinds, p.Kind) || kinds == nil && !everyone && !p.Public && (reader == "" || !slices.Contains(p.Readers, reader)) || seen[p.Locator] {
				continue
			}
			// The attributes a read searches on, as Meilisearch reads them.
			searched, marked := p.Text, "text"
			switch fmt.Sprint(body["attributesToSearchOn"]) {
			case "[body]":
				searched, marked = p.Body, "body"
			case "[title locator speakers participants]":
				searched, marked = strings.Join(slices.Concat([]string{p.Title, p.Locator}, p.Speakers, p.Participants), "\n"), ""
			}
			if !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(strings.ToLower(searched), word) }) {
				seen[p.Locator] = true
				var positions []map[string]int
				for _, word := range words {
					positions = append(positions, map[string]int{"start": strings.Index(strings.ToLower(searched), word), "length": len(word)})
				}
				hits = append(hits, map[string]any{
					"locator": p.Locator, "ordinal": p.Ordinal, "source": p.Source, "title": p.Title, "text": p.Text, "dateNum": p.DateNum,
					"body": p.Body, "speakers": p.Speakers, "participants": p.Participants,
					"_matchesPosition": map[string]any{marked: positions},
				})
			}
		}
		if _, sorted := body["sort"]; sorted {
			slices.SortStableFunc(hits, func(a, b map[string]any) int { return dayOf(b) - dayOf(a) })
		}
		if _, semantic := body["vector"]; semantic {
			for i, hit := range hits {
				hit["_rankingScore"] = 0.9 - 0.1*float64(i)
				if i < len(m.scores) {
					hit["_rankingScore"] = m.scores[i]
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"hits": hits})
	}))
	t.Cleanup(server.Close)
	return meilisearch.New(server.URL, "the-key")
}

func stringOf(v any) string { s, _ := v.(string); return s }

func dayOf(hit map[string]any) int {
	if day, ok := hit["dateNum"].(*int); ok && day != nil {
		return *day
	}
	return -1
}

// indexed puts every document of corpus in the index with the access
// semanticDocuments gives it, which the writes hold the index to.
func (m *meiliIndex) indexed(corpus *indexedCorpus, public []intakedomain.SourceKind, slack slackid.Directory, dates map[string]string) {
	for _, doc := range semanticDocuments(corpus, public, slack) {
		m.passages = append(m.passages, meilisearch.Passages(meilisearch.Document{
			Locator: doc.Locator, Kind: doc.Facets.Kind, Source: doc.Source, Title: doc.Title, Date: dates[doc.Locator],
			Public: doc.Access.Public, Readers: doc.Access.Readers, Markdown: doc.Markdown,
		})...)
	}
}

type queryEmbedder struct{ asked []string }

func (q *queryEmbedder) EmbedQuery(_ context.Context, query string) ([]float32, error) {
	q.asked = append(q.asked, query)
	return []float32{0.5, -0.25}, nil
}

func (q *queryEmbedder) Provenance() provenance.Block {
	return provenance.Block{Claim: provenance.Inferred, Model: "the-model"}
}

func readerContext(reader string) context.Context {
	if reader == "" {
		return context.Background()
	}
	return corpusapp.WithReader(context.Background(), reader)
}

func doc(locator, markdown string) searchdomain.Document {
	return searchdomain.Document{Source: "fixture", Title: "Title " + locator, Locator: locator, Markdown: markdown}
}

// The index's filter over the access a document is written with must name,
// for every reader and either [search] public, exactly the documents
// serve's own rules give them: else
// a reader is shown less than the attendee rule gives them, or the filter is
// all that stands between them and more.
func TestTheMeiliFilterAgreesWithServesMayReadRules(t *testing.T) {
	roster := []meetingdomain.Participant{{DisplayName: "Ada", Handle: " Ada@Acme.example "}, {DisplayName: "Bob"}, {Handle: "U0ROBIN"}}
	people := []intakedomain.Participant{{DisplayName: "Ada", Handle: "ADA@acme.example"}, {DisplayName: "Dee", Handle: "dee@partner.example"}, {DisplayName: "Bob"}}
	slack, err := slackid.New([]slackid.Row{{Address: "robin@acme.example", UserID: "U0ROBIN"}})
	if err != nil {
		t.Fatal(err)
	}
	corpus := &indexedCorpus{Meetings: []indexedMeeting{
		{Document: doc("meeting-ada", "# Ada's meeting"), Participants: roster},
		{Document: doc("meeting-cy", "# Cy's meeting"), Participants: []meetingdomain.Participant{{Handle: "cy@acme.example"}}},
		{Document: doc("meeting-nameless", "# Nobody's meeting"), Participants: []meetingdomain.Participant{{DisplayName: "Ada"}}},
	}}
	for _, kind := range []intakedomain.SourceKind{intakedomain.SourceKindSlack, intakedomain.SourceKindTeams} {
		corpus.Conversations = append(corpus.Conversations, indexedConversation{Document: doc(string(kind), "# "+string(kind)), Kind: kind, Participants: people})
	}
	corpus.Library = []indexedConversation{
		{Document: doc("library-feed", "# A feed entry"), Kind: intakedomain.SourceKindFeed},
		{Document: doc("library-zotero", "# A paper"), Kind: intakedomain.SourceKindZotero},
		{Document: doc("library-local", "# A file"), Kind: intakedomain.SourceKindLocalFile, Participants: people},
	}
	readers := []string{"", "ada@acme.example", "Ada@ACME.example", " dee@partner.example ", "cy@acme.example", "robin@acme.example", "Bob", "nobody@acme.example"}

	for _, public := range [][]intakedomain.SourceKind{nil, {intakedomain.SourceKindSlack, intakedomain.SourceKindFeed}} {
		index := &meiliIndex{}
		index.indexed(corpus, public, slack, nil)
		client := index.serve(t)
		serve := teamCorpus{sources: public, slack: slack, stderr: io.Discard, index: &corpusIndex{fixed: corpus}}
		for _, reader := range readers {
			hits, err := client.List(context.Background(), reader)
			if err != nil {
				t.Fatal(err)
			}
			var filtered []string
			for _, hit := range hits {
				filtered = append(filtered, hit.Locator)
			}
			docs, err := serve.documents(readerContext(reader))
			if err != nil {
				t.Fatal(err)
			}
			var granted []string
			for _, d := range docs {
				granted = append(granted, d.Locator)
			}
			slices.Sort(filtered)
			slices.Sort(granted)
			if !slices.Equal(filtered, granted) {
				t.Errorf("public %v, reader %q: the index's filter answers %v, serve's rules %v", public, reader, filtered, granted)
			}
			if want := strings.ToLower(strings.TrimSpace(reader)); want != "" {
				if got := strings.TrimSuffix(strings.TrimPrefix(meilisearch.Readable(reader), `(public = true OR readers IN ["`), `"])`); got != want {
					t.Errorf("reader %q: the index reads %q, want %q", reader, got, want)
				}
			}
		}
	}
}

// meiliServe is serve over a corpus whose index a test writes by hand.
func meiliServe(t *testing.T, corpus *indexedCorpus, index *meiliIndex, public ...intakedomain.SourceKind) (teamCorpus, *queryEmbedder) {
	t.Helper()
	embedder := &queryEmbedder{}
	return teamCorpus{
		sources: public, stderr: io.Discard,
		index: &corpusIndex{fixed: corpus},
		meili: &meiliReads{client: index.serve(t), embedder: embedder},
	}, embedder
}

func ada() []meetingdomain.Participant {
	return []meetingdomain.Participant{{Handle: "ada@acme.example"}}
}

// Switched on, a listing is still serve's own: the reader's documents newest
// first by their own date, undated last, and the index is asked nothing.
func TestSwitchedOnServeListsItsOwnDocumentsNewestFirst(t *testing.T) {
	dated := func(locator, date string) indexedMeeting {
		return indexedMeeting{Document: doc(locator, "# "+locator), Participants: ada(), Metadata: &corpusapp.Metadata{Date: date}}
	}
	corpus := &indexedCorpus{Meetings: []indexedMeeting{
		dated("old", "2026-01-02"),
		dated("undated", ""),
		dated("new", "2026-11-05"),
		{Document: doc("cy", "# Cy's alone"), Participants: []meetingdomain.Participant{{Handle: "cy@acme.example"}}},
	}}
	index := &meiliIndex{}
	index.indexed(corpus, nil, slackid.Directory{}, nil)
	serve, _ := meiliServe(t, corpus, index)

	entries, err := serve.List(readerContext("ada@acme.example"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		got = append(got, entry.Locator)
	}
	if want := []string{"new", "old", "undated"}; !slices.Equal(got, want) {
		t.Fatalf("List = %v, want %v", got, want)
	}
	if len(index.bodies) != 0 || index.taskReads != 0 {
		t.Errorf("a listing asked the index %d searches and %d task reads, want none", len(index.bodies), index.taskReads)
	}
}

// A corpus admin's search is over every document the index holds: the
// reader's filter, which the attendee rule wrote, is not sent for them.
func TestSwitchedOnServeSearchesEverythingForACorpusAdmin(t *testing.T) {
	corpus := &indexedCorpus{Meetings: []indexedMeeting{
		{Document: doc("ada", "# Ada's"), Participants: ada()},
		{Document: doc("cy", "# Cy's alone"), Participants: []meetingdomain.Participant{{Handle: "cy@acme.example"}}},
	}}
	index := &meiliIndex{}
	index.indexed(corpus, nil, slackid.Directory{}, nil)
	serve, _ := meiliServe(t, corpus, index)
	serve.admins = []string{"ada@acme.example"}

	if _, err := serve.Search(readerContext("Ada@acme.example"), "alone", corpusapp.SearchAll); err != nil {
		t.Fatal(err)
	}
	if len(index.bodies) == 0 {
		t.Fatal("the admin's search asked the index nothing")
	}
	if _, ok := index.bodies[0]["filter"]; ok {
		t.Errorf("the admin's read sent filter %v, want none", index.bodies[0]["filter"])
	}
}

// A shared reader's search, text and semantic, is the shareable sources'
// alone, private or public: the index asked by kind, and serve's allow-list
// beside it, so no meeting and no Jamie, OneDrive, Teams or session capture, nor any
// public link capture is answered however its words match.
func TestSwitchedOnServeSearchesTheShareableSourcesForASharedReader(t *testing.T) {
	const worker = "workbench-runtime@example-project.iam.gserviceaccount.com"
	people := []intakedomain.Participant{{Handle: "ada@acme.example"}}
	corpus := &indexedCorpus{Meetings: []indexedMeeting{{Document: doc("meeting", "# Acme renewal"), Participants: ada()}}}
	for _, kind := range []intakedomain.SourceKind{
		intakedomain.SourceKindHubSpot, intakedomain.SourceKindSlack, intakedomain.SourceKindJamie, intakedomain.SourceKindOneDrive,
		intakedomain.SourceKindTeams, intakedomain.SourceKindSessions, intakedomain.SourceKindLink,
	} {
		corpus.Conversations = append(corpus.Conversations, indexedConversation{Document: doc(string(kind), "# Acme renewal"), Kind: kind, Participants: people})
	}
	corpus.Library = []indexedConversation{{Document: doc("zotero", "# Acme renewal"), Kind: intakedomain.SourceKindZotero}}
	public := []intakedomain.SourceKind{intakedomain.SourceKindLink, intakedomain.SourceKindSlack}
	index := &meiliIndex{}
	index.indexed(corpus, public, slackid.Directory{}, nil)
	serve, _ := meiliServe(t, corpus, index, public...)
	serve.shared = []string{worker}
	ctx := readerContext(worker)

	hits, err := serve.Search(ctx, "acme renewal", corpusapp.SearchAll)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, hit := range hits {
		got = append(got, hit.Locator)
	}
	passages, err := serve.Semantic(ctx, "acme renewal", corpusapp.Narrowing{})
	if err != nil {
		t.Fatal(err)
	}
	var semantic []string
	for _, passage := range passages {
		semantic = append(semantic, passage.Locator)
	}
	slices.Sort(got)
	slices.Sort(semantic)
	want := []string{"hubspot", "slack", "zotero"}
	if !slices.Equal(got, want) || !slices.Equal(semantic, want) {
		t.Errorf("a shared reader's search = %v, semantic = %v, want %v", got, semantic, want)
	}
	if filter := stringOf(index.bodies[0]["filter"]); !strings.HasPrefix(filter, "(kind IN [") {
		t.Errorf("a shared reader's read sent filter %q, want its kinds alone", filter)
	}
}

// Switched on, a search is the index's hits, drawn from serve's own copy of
// each document, and a passage the index holds other than serve does is
// shown to nobody.
func TestSwitchedOnServeSearchesTheIndex(t *testing.T) {
	corpus := &indexedCorpus{Meetings: []indexedMeeting{
		{Document: doc("in-order", "# Trial\n\nThe lower block responded."), Participants: ada()},
		{Document: doc("out-of-order", "# Trial\n\nA block, the lower one, responded."), Participants: ada()},
		{Document: doc("stale", "# Trial\n\nRewritten since the lower block was indexed."), Participants: ada()},
	}}
	index := &meiliIndex{}
	index.indexed(&indexedCorpus{Meetings: corpus.Meetings[:2]}, nil, slackid.Directory{}, nil)
	index.passages = append(index.passages, meilisearch.Passages(meilisearch.Document{Locator: "stale", Readers: []string{"ada@acme.example"}, Markdown: "# Trial\n\nThe lower block, as indexed."})...)
	serve, _ := meiliServe(t, corpus, index)

	hits, err := serve.Search(readerContext("ada@acme.example"), "lower block", corpusapp.SearchAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("Search = %+v, want the two passages serve holds as indexed", hits)
	}
	if hit := hits[0]; hit.Locator != "in-order" || hit.Line != "The lower block responded." || !slices.Equal(hit.Marks, []corpusapp.Mark{{Start: 4, End: 9}, {Start: 10, End: 15}}) {
		t.Errorf("first hit = %+v, want its line and both words marked", hit)
	}
	if hit := hits[1]; hit.Locator != "out-of-order" || hit.Line != "A block, the lower one, responded." {
		t.Errorf("second hit = %+v, want the line the index matched", hit)
	}
	body := index.bodies[0]
	if body["matchingStrategy"] != "all" || body["filter"] != `(public = true OR readers IN ["ada@acme.example"])` {
		t.Errorf("Search sent %v, want every word matched under the reader's filter", body)
	}
}

// A name is mostly who spoke: searched in content, a meeting is found only
// where somebody said it, its line what they said; in metadata, wherever
// the person spoke, its line who did.
func TestSwitchedOnServeSearchesContentOrMetadataAlone(t *testing.T) {
	corpus := &indexedCorpus{Meetings: []indexedMeeting{
		{Document: doc("named", "# Trial\n\n**Ada Lovelace** · 00:01–00:02\nThe lower block responded.\n\n**Bo**\nAda thinks so too."), Participants: ada()},
		{Document: doc("spoke", "# Plan\n\n**Ada Lovelace**\nWe plant on Monday."), Participants: ada()},
	}}
	index := &meiliIndex{}
	index.indexed(corpus, nil, slackid.Directory{}, nil)
	serve, _ := meiliServe(t, corpus, index)
	ctx := readerContext("ada@acme.example")

	lines := func(in corpusapp.SearchIn) map[string]string {
		hits, err := serve.Search(ctx, "ada", in)
		if err != nil {
			t.Fatalf("Search in %q: %v", in, err)
		}
		got := map[string]string{}
		for _, hit := range hits {
			got[hit.Locator] = hit.Line
		}
		return got
	}
	if got, want := lines(corpusapp.SearchContent), map[string]string{"named": "Ada thinks so too."}; !maps.Equal(got, want) {
		t.Errorf("in content = %q, want %q: a turn's label is nobody's words", got, want)
	}
	if got, want := lines(corpusapp.SearchMeta), map[string]string{"named": "Ada Lovelace, Bo", "spoke": "Ada Lovelace"}; !maps.Equal(got, want) {
		t.Errorf("in metadata = %q, want %q", got, want)
	}
	if got := lines(corpusapp.SearchAll); len(got) != 2 {
		t.Errorf("in all = %q, want both, as before", got)
	}
}

// Switched off, the linear pass reads every word, so cannot search content
// or metadata alone: it says it was not consulted rather than answer wider.
func TestSwitchedOffServeDoesNotSearchContentOrMetadataAlone(t *testing.T) {
	var notConsulted corpusapp.NotConsulted
	if _, err := (teamCorpus{}).Search(t.Context(), "ada", corpusapp.SearchContent); !errors.As(err, &notConsulted) {
		t.Fatalf("Search in content switched off = %v, want not consulted", err)
	}
}

// Switched on, a semantic search embeds the query and asks the index for a
// hybrid read of its words and its vector within the page's narrowing, each
// passage recut from serve's own copy and carrying the model's inferred
// claim.
func TestSwitchedOnServeSemanticAnswersFromTheIndex(t *testing.T) {
	markdown := "# Trial\n\n" + strings.Repeat("The lower block responded. ", 60)
	corpus := &indexedCorpus{Meetings: []indexedMeeting{{Document: doc("trial", markdown), Participants: ada()}}}
	index := &meiliIndex{}
	index.indexed(corpus, nil, slackid.Directory{}, nil)
	serve, embedder := meiliServe(t, corpus, index)

	within := corpusapp.Narrowing{Sets: []corpusapp.NarrowSet{{Field: corpusapp.NarrowLocator, Values: []string{"trial"}}}, After: "2026-10-01"}
	passages, err := serve.Semantic(readerContext("ada@acme.example"), `which "block responded"`, within)
	if err != nil {
		t.Fatal(err)
	}
	if len(passages) != 1 {
		t.Fatalf("Semantic = %+v, want the one document's nearest passage", passages)
	}
	got := passages[0]
	if got.Locator != "trial" || got.Passage != searchdomain.ChunksWithin(markdown, meilisearch.PassageLimit)[0] || got.Distance < 0.0999 || got.Distance > 0.1001 {
		t.Errorf("passage = %+v, want the first passage at distance 1 − 0.9", got)
	}
	if want := (provenance.Block{Claim: provenance.Inferred, Model: "the-model", Inputs: []string{contenthash.String(markdown)}}); !reflectEqual(got.Provenance, want) {
		t.Errorf("provenance = %+v, want %+v", got.Provenance, want)
	}
	if !slices.Equal(embedder.asked, []string{`which "block responded"`}) {
		t.Errorf("embedded %v, want the query", embedder.asked)
	}
	body := index.bodies[0]
	if hybrid, _ := body["hybrid"].(map[string]any); hybrid["semanticRatio"] != meilisearch.HybridRatio || body["limit"] != float64(meiliHits) || body["q"] != `which "block responded"` {
		t.Errorf("Semantic sent %v, want a hybrid read of the words, under HybridRatio, of meiliHits", body)
	}
	if want := `(public = true OR readers IN ["ada@acme.example"]) AND (locator IN ["trial"]) AND (dateNum >= 20261001 OR dateNum NOT EXISTS)`; body["filter"] != want {
		t.Errorf("Semantic sent filter %v, want %s", body["filter"], want)
	}
}

// The index's hybrid order weighs words and vector, which its reported
// scores do not, so serve answers its passages in that order, as the page's
// banner says, not by distance.
func TestServeSemanticKeepsTheIndexsOrder(t *testing.T) {
	corpus := &indexedCorpus{Meetings: []indexedMeeting{
		{Document: doc("farther", "# Trial\n\nThe block responded."), Participants: ada()},
		{Document: doc("nearer", "# Trial\n\nThe other block responded."), Participants: ada()},
	}}
	index := &meiliIndex{scores: []float64{0.717, 0.833}}
	index.indexed(corpus, nil, slackid.Directory{}, nil)
	serve, _ := meiliServe(t, corpus, index)

	passages, err := serve.Semantic(readerContext("ada@acme.example"), "block", corpusapp.Narrowing{})
	if err != nil {
		t.Fatal(err)
	}
	if len(passages) != 2 || passages[0].Locator != "farther" || passages[1].Locator != "nearer" {
		t.Errorf("Semantic = %+v, want the index's order, farther first", passages)
	}
}

// Switched on but unconfigured, refused, unwritten or not answering, the
// index is not consulted, and each read says so rather than answering none.
func TestASwitchedOnIndexNotAnsweringIsNotConsulted(t *testing.T) {
	corpus := &indexedCorpus{Meetings: []indexedMeeting{{Document: doc("trial", "# Trial\n\nThe lower block."), Participants: ada()}}}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	answering := (&meiliIndex{}).serve(t)
	for name, reads := range map[string]*meiliReads{
		"unconfigured": {embedder: &queryEmbedder{}},
		"refused":      {client: (&meiliIndex{status: http.StatusForbidden, code: "invalid_api_key"}).serve(t), embedder: &queryEmbedder{}},
		"unwritten":    {client: (&meiliIndex{status: http.StatusNotFound, code: "index_not_found"}).serve(t), embedder: &queryEmbedder{}},
		"unreachable":  {client: meilisearch.New(gone.URL, "the-key"), embedder: &queryEmbedder{}},
		"no embedder":  {client: answering},
	} {
		serve := teamCorpus{stderr: io.Discard, index: &corpusIndex{fixed: corpus}, meili: reads}
		ctx := readerContext("ada@acme.example")
		errs := map[string]error{}
		_, errs["semantic"] = serve.Semantic(ctx, "block", corpusapp.Narrowing{})
		if reads.embedder != nil {
			_, errs["search"] = serve.Search(ctx, "block", corpusapp.SearchAll)
		}
		for read, err := range errs {
			var notConsulted corpusapp.NotConsulted
			if !errors.As(err, &notConsulted) || notConsulted.Reason == "" {
				t.Errorf("%s, %s = %v, want corpusapp.NotConsulted saying why", name, read, err)
			}
		}
	}
}

// Switched off, serve holds no reads of the index, and answers from the
// snapshot as before.
func TestSwitchedOffServeHoldsNoIndexReads(t *testing.T) {
	t.Setenv(envMeiliURL, "http://127.0.0.1:1")
	t.Setenv(envMeiliKey, "the-key")
	t.Setenv(envCorpusIndex, "")
	if reads := corpusIndexReads(); reads != nil {
		t.Fatalf("switched off, serve reads the index: %+v", reads)
	}
	t.Setenv(envCorpusIndex, corpusIndexMeilisearch)
	if reads := corpusIndexReads(); reads == nil || reads.client == nil {
		t.Fatalf("switched on, serve reads %+v, want the index's client", reads)
	}
}

func reflectEqual(a, b provenance.Block) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
