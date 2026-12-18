package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/favicon"
	"github.com/morris-frank/cappy/internal/intake/adapter/feedtopic"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/steptrace"
	"github.com/morris-frank/cappy/internal/search/adapter/meilisearch"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	"github.com/morris-frank/cappy/internal/surface/corpus/adapter/hidestore"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// listingRig is serve over a synthetic corpus: the page and its answers
// as serveCorpus builds them, the index a hosted pass wrote held in memory,
// each reader of fixtureReaders one request header away, every request
// traced as the deployment traces it.
type listingRig struct {
	corpus  teamCorpus
	store   *countingStore
	handler http.Handler
	logs    *bytes.Buffer
	// tripped counts the reads the index was asked; the listing is not
	// the index's to answer (meili_reads.go).
	tripped *atomic.Int64
}

// newListingRig is a rig of total entries, bigDocs of them 100–300 KB, with
// [search] public naming the feed and literature sources, a corpus admin,
// 25 hides for ada, a summary of hers, a held icon index and sorted feed topics.
func newListingRig(t testing.TB, total, bigDocs int, delay time.Duration) *listingRig {
	t.Helper()
	root := t.TempDir()
	t.Setenv("CAPPY_DATA_DIR", root)
	t.Setenv(envBucket, "")
	store := &countingStore{Store: localfs.New(root)}
	ctx := context.Background()

	corpus := syntheticCorpus(total, bigDocs)
	tripped := new(atomic.Int64)
	client := tripwire(t, tripped)
	served := teamCorpus{
		sources: []intakedomain.SourceKind{intakedomain.SourceKindFeed, intakedomain.SourceKindLiterature},
		admins:  []string{fixtureAdmin},
		stderr:  io.Discard,
		slack:   slackid.Directory{},
		// A version, as the hosted index's digest is.
		index: &corpusIndex{fixed: corpus, digest: "v1"},
		meili: &meiliReads{client: client},
		cache: newPageCache(),
	}
	hides := hidestore.New(store)
	served.hides = &hides
	rig := &listingRig{corpus: served, store: store, tripped: tripped, logs: new(bytes.Buffer)}

	// The 25 newest documents of ada's own she hides, and a summary over five
	// she may read.
	docs, err := served.documents(corpusapp.WithReader(ctx, fixtureAda))
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range docs[:25] {
		if err := hides.Put(ctx, hidestore.Hide{Reader: fixtureAda, Locator: doc.Locator, RecordedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	var inputs []searchdomain.Input
	for _, doc := range docs[25:30] {
		inputs = append(inputs, searchdomain.Input{Source: doc.Source, Title: doc.Title, Locator: doc.Locator})
	}
	summary := searchapp.Record{Summary: searchdomain.Summary{Reader: fixtureAda, Inferred: true, GeneratedAt: fixtureToday, Inputs: inputs, Text: "- the week"}}
	if err := (summaryStore{store}).Save(ctx, summary); err != nil {
		t.Fatal(err)
	}
	sites, topics := map[string]string{}, map[string]feedtopic.Sorting{}
	for i, doc := range corpus.Library {
		if doc.Kind != intakedomain.SourceKindFeed || i%3 != 0 {
			continue
		}
		sites[strings.Split(doc.Locator, "/")[1]] = "example.org"
		topics[doc.Locator] = feedtopic.Sorting{Topic: feedTopicList()[0].Name, PromptVersion: llmapp.NewFeedSorter(nil).PromptVersion()}
	}
	if err := favicon.NewWriter(store).Merge(ctx, nil, nil, sites, map[string]bool{"example.org": true}); err != nil {
		t.Fatal(err)
	}
	if err := feedtopic.NewWriter(store).Merge(ctx, topics); err != nil {
		t.Fatal(err)
	}
	store.delay = delay

	answers := corpusapp.NewAnswers(served, served).WithSemantic(served)
	page := corpusapp.NewPage(answers, slog.New(slog.DiscardHandler)).
		WithSummaries(served).
		WithIcons(pageIcons{store: favicon.NewStore(store), corpus: served}).
		WithTopics(pageTopics{store: feedtopic.NewStore(store), corpus: served}, feedTopicList()).
		WithHides(served)
	requests := steptrace.New(steptrace.Options{Surface: "corpus", Logger: slog.New(slog.NewJSONHandler(rig.logs, nil))})
	rig.handler = requests.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reader := r.Header.Get("X-Reader"); reader != "" {
			r = r.WithContext(corpusapp.WithReader(r.Context(), reader))
		}
		page.Handler().ServeHTTP(w, r)
	}))
	return rig
}

// get is path asked as reader, "" being nobody.
func (r *listingRig) get(path, reader string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
	if reader != "" {
		req.Header.Set("X-Reader", reader)
	}
	rec := httptest.NewRecorder()
	r.handler.ServeHTTP(rec, req)
	return rec
}

// lastSteps is the stages of the newest request's log line, in ms.
func (r *listingRig) lastSteps() map[string]float64 {
	var line struct {
		Ms    float64            `json:"ms"`
		Steps map[string]float64 `json:"steps"`
	}
	lines := bytes.Split(bytes.TrimSpace(r.logs.Bytes()), []byte("\n"))
	if err := json.Unmarshal(lines[len(lines)-1], &line); err != nil {
		return nil
	}
	line.Steps["total"] = line.Ms
	return line.Steps
}

// tripwire is a Meilisearch client whose instance counts every request and
// refuses it.
func tripwire(t testing.TB, asked *atomic.Int64) *meilisearch.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	return meilisearch.New(server.URL, "the-key")
}
