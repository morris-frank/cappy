package meilisearch

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// purged is the task log as a purge finds it: a deletion naming the
// locator from an earlier run that stopped before forgetting it, one naming
// it among a shrunk document's stale ordinals, and one naming another
// document, which stays.
func purged() []map[string]any {
	deletion := func(uid int, filter string) map[string]any {
		return map[string]any{"uid": uid, "status": "succeeded", "type": "documentDeletion", "details": map[string]any{"originalFilter": filter}}
	}
	return []map[string]any{
		deletion(9, `locator = "sha256:abc"`),
		deletion(8, `locator = "kept.md"`),
		deletion(7, `locator = "a \"quoted\" one.md" AND ordinal >= 2`),
	}
}

var purgeLocators = []string{"sha256:abc", `a "quoted" one.md`}

func sequence(d *double) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for _, c := range d.calls {
		out = append(out, c.Method+" "+c.Path)
	}
	return out
}

// A purge deletes by locator filter, compacts, and forgets every finished
// deletion naming a purged locator, its own and any earlier run's, waiting
// for each task in turn.
func TestPurgeDeletesCompactsThenForgetsEachDeletionNamingTheLocators(t *testing.T) {
	d := &double{taskLog: purged()}
	if err := newClient(d.serve(t)).Purge(t.Context(), purgeLocators); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	want := []string{
		"POST /indexes/corpus/documents/delete", "GET /tasks/1",
		"POST /indexes/corpus/compact", "GET /tasks/2",
		"GET /tasks",
		"DELETE /tasks", "GET /tasks/3",
	}
	if got := sequence(d); !slices.Equal(got, want) {
		t.Fatalf("Purge sent\n%v\nwant\n%v", got, want)
	}
	writes := d.writes()
	assertJSON(t, writes[0].Body, `{"filter": "locator = \"sha256:abc\" OR locator = \"a \\\"quoted\\\" one.md\""}`)
	if list := d.calls[4].Query; !strings.Contains(list, "types=documentDeletion") || !strings.Contains(list, "indexUids=corpus") {
		t.Errorf("the task log was read as %q, want the index's deletions alone", list)
	}
	if got := writes[2].Query; got != "uids=1%2C7%2C9" {
		t.Errorf("forgot tasks %q, want the purge's own and the earlier two naming its locators, never 8", got)
	}
}

func TestPurgeOfNoLocatorSendsNothing(t *testing.T) {
	d := &double{}
	if err := newClient(d.serve(t)).Purge(t.Context(), nil); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	if calls := sequence(d); len(calls) != 0 {
		t.Fatalf("Purge of nothing sent %v", calls)
	}
}

// Each step's refusal or failed task fails the purge, and no later step
// runs: a purge that stops is a failure to rerun, never a silent partial.
func TestPurgeFailsAtEachStepAndGoesNoFurther(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    *double
		last string
	}{
		{"delete refused", &double{answer: map[string]int{"POST /indexes/corpus/documents/delete": http.StatusBadRequest}}, "POST /indexes/corpus/documents/delete"},
		{"delete failed", &double{statuses: map[string][]string{"1": {"failed"}}, failures: map[string]string{"1": "invalid_document_filter"}}, "GET /tasks/1"},
		{"compact refused", &double{answer: map[string]int{"POST /indexes/corpus/compact": http.StatusNotFound}}, "POST /indexes/corpus/compact"},
		{"compact failed", &double{statuses: map[string][]string{"2": {"failed"}}, failures: map[string]string{"2": "internal"}}, "GET /tasks/2"},
		{"task log refused", &double{answer: map[string]int{"GET /tasks": http.StatusInternalServerError}}, "GET /tasks"},
		{"forgetting refused", &double{answer: map[string]int{"DELETE /tasks": http.StatusBadRequest}}, "DELETE /tasks"},
		{"forgetting failed", &double{statuses: map[string][]string{"3": {"canceled"}}}, "GET /tasks/3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.d.taskLog = purged()
			if err := newClient(tc.d.serve(t)).Purge(t.Context(), purgeLocators); err == nil {
				t.Fatal("Purge succeeded")
			}
			calls := sequence(tc.d)
			if calls[len(calls)-1] != tc.last {
				t.Errorf("Purge went on to %v after %s failed", calls, tc.last)
			}
		})
	}
}
