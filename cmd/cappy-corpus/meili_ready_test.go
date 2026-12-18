package main

import (
	"errors"
	"net/http"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	"github.com/morris-frank/cappy/internal/search/adapter/meilisearch"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// An instance with an upgrade unfinished is not consulted: no read reaches
// it, a search says so, and a listing is serve's own documents. Once no
// upgrade is left it answers, and idle is then trusted for meiliIdleFresh.
func TestAnIndexUpgradingIsNotConsultedUntilIdle(t *testing.T) {
	corpus := &indexedCorpus{Meetings: []indexedMeeting{{Document: doc("trial", "# Trial\n\nThe lower block responded."), Participants: ada()}}}
	index := &meiliIndex{pending: []meilisearch.Task{{UID: 7, Status: "processing", Type: "upgradeDatabase"}}}
	index.indexed(corpus, nil, slackid.Directory{}, nil)
	serve, _ := meiliServe(t, corpus, index)
	ctx := readerContext("ada@acme.example")

	if entries, err := serve.List(ctx); err != nil || len(entries) != 1 || entries[0].Locator != "trial" {
		t.Errorf("busy, List = %+v, %v, want serve's own document", entries, err)
	}
	errs := map[string]error{}
	_, errs["search"] = serve.Search(ctx, "lower block", corpusapp.SearchAll)
	_, errs["semantic"] = serve.Semantic(ctx, "which block", corpusapp.Narrowing{})
	for read, err := range errs {
		var notConsulted corpusapp.NotConsulted
		if !errors.As(err, &notConsulted) || notConsulted.Reason == "" {
			t.Errorf("busy, %s = %v, want corpusapp.NotConsulted saying why", read, err)
		}
	}
	if len(index.bodies) != 0 {
		t.Fatalf("busy, the index was searched %d times, want never", len(index.bodies))
	}

	index.mu.Lock()
	index.pending = nil
	index.mu.Unlock()
	hits, err := serve.Search(ctx, "lower block", corpusapp.SearchAll)
	if err != nil || len(hits) != 1 {
		t.Fatalf("idle, Search = %+v, %v, want the index's hit", hits, err)
	}
	reads := index.taskReads
	if _, err := serve.Search(ctx, "lower block", corpusapp.SearchAll); err != nil {
		t.Fatal(err)
	}
	if index.taskReads != reads {
		t.Errorf("idle was asked again %d times within meiliIdleFresh, want it cached", index.taskReads-reads)
	}
}

// A pass writing into the index does not stop a search: Meilisearch commits
// each task whole, so the read answers from the index as last committed.
func TestAPassWritingDoesNotStopASearch(t *testing.T) {
	corpus := &indexedCorpus{Meetings: []indexedMeeting{{Document: doc("trial", "# Trial\n\nThe lower block responded."), Participants: ada()}}}
	index := &meiliIndex{pending: []meilisearch.Task{{UID: 10592, Status: "processing", Type: "documentAdditionOrUpdate"}}}
	index.indexed(corpus, nil, slackid.Directory{}, nil)
	serve, _ := meiliServe(t, corpus, index)
	if hits, err := serve.Search(readerContext("ada@acme.example"), "lower block", corpusapp.SearchAll); err != nil || len(hits) != 1 {
		t.Fatalf("a pass writing, Search = %+v, %v, want the index's hit", hits, err)
	}
}

// Tasks that cannot be read are the index not consulted, never ready, though
// its searches answer.
func TestAnIndexWhoseTasksCannotBeReadIsNotConsulted(t *testing.T) {
	corpus := &indexedCorpus{Meetings: []indexedMeeting{{Document: doc("trial", "# Trial"), Participants: ada()}}}
	for _, status := range []int{http.StatusForbidden, http.StatusBadGateway} {
		index := &meiliIndex{tasksStatus: status, code: "x"}
		index.indexed(corpus, nil, slackid.Directory{}, nil)
		serve, _ := meiliServe(t, corpus, index)
		var notConsulted corpusapp.NotConsulted
		if _, err := serve.Search(readerContext("ada@acme.example"), "trial", corpusapp.SearchAll); !errors.As(err, &notConsulted) || len(index.bodies) != 0 {
			t.Errorf("tasks answering %d, Search = %v after %d searches, want corpusapp.NotConsulted and none", status, err, len(index.bodies))
		}
	}
}
