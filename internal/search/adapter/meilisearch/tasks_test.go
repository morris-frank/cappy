package meilisearch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	searchapp "github.com/morris-frank/cappy/internal/search/app"
)

// An upgrade unfinished on the instance is the index busy, named by the
// task, and the read asks Meilisearch for that alone: a task bound to the
// index is committed whole, so never asked after.
func TestPendingNamesAnUnfinishedUpgradeAndNothingBoundToTheIndex(t *testing.T) {
	d := &searchDouble{answer: `{"results":[{"uid":42,"status":"processing","type":"upgradeDatabase"}],"total":1,"limit":1,"from":42,"next":null}`}
	c := newClient(d.serve(t))

	task, busy, err := c.Pending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !busy || task.UID != 42 || task.Type != "upgradeDatabase" {
		t.Fatalf("Pending = %+v, %v, want task 42 upgrading", task, busy)
	}
	if len(d.calls) != 1 {
		t.Fatalf("Pending sent %d requests, want 1", len(d.calls))
	}
	got := d.calls[0]
	query, _ := url.ParseQuery(got.Query)
	if got.Method != http.MethodGet || got.Path != "/tasks" || query.Get("statuses") != "enqueued,processing" || query.Get("types") != "upgradeDatabase" || query.Has("indexUids") || query.Get("limit") != "1" {
		t.Errorf("Pending sent %s %s?%s, want the instance's unfinished upgradeDatabase", got.Method, got.Path, got.Query)
	}
}

// No upgrade unfinished is idle, and so is an instance that knows no
// upgrade task.
func TestPendingWithoutAnUpgradeIsIdle(t *testing.T) {
	d := &searchDouble{answer: `{"results":[],"total":0,"limit":1,"from":null,"next":null}`}
	if _, busy, err := newClient(d.serve(t)).Pending(context.Background()); err != nil || busy {
		t.Fatalf("Pending = %v, %v, want idle", busy, err)
	}

	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"message":"unknown type","code":"invalid_task_types","type":"invalid_request","link":""}`)
	}))
	t.Cleanup(old.Close)
	if _, busy, err := newClient(old).Pending(context.Background()); err != nil || busy {
		t.Errorf("an instance knowing no upgradeDatabase: %v, %v, want idle", busy, err)
	}
}

// Refused or not answering is an error saying which, never idle.
func TestPendingRefusedOrUnreachableIsNeverIdle(t *testing.T) {
	for status, want := range map[int]error{http.StatusForbidden: searchapp.ErrNotGranted, http.StatusBadGateway: ErrUnreachable} {
		c := newClient((&searchDouble{status: status, code: "x"}).serve(t))
		if _, busy, err := c.Pending(context.Background()); !errors.Is(err, want) || busy {
			t.Errorf("status %d: Pending = %v, %v, want %v", status, busy, err, want)
		}
	}
}
