package meilisearch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	searchapp "github.com/morris-frank/cappy/internal/search/app"
)

// call is one request the double received.
type call struct {
	Method, Path, Query, Auth string
	Body                      []byte
}

// double is the Meilisearch HTTP API as far as the adapter speaks it: each
// write enqueues a task, and GET /tasks/{uid} answers its status from
// statuses, the last one repeating.
type double struct {
	mu       sync.Mutex
	calls    []call
	statuses map[string][]string // task uid → statuses in the order polled
	failures map[string]string   // task uid → error code, once failed
	answer   map[string]int      // "METHOD path" → status refusing it
	held     []map[string]any    // the index's documents, as GET documents pages them
	taskLog  []map[string]any    // finished tasks, as GET /tasks pages them
}

func (d *double) serve(t *testing.T) *httptest.Server {
	t.Helper()
	tasks := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		d.mu.Lock()
		defer d.mu.Unlock()
		d.calls = append(d.calls, call{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Body: body})
		w.Header().Set("Content-Type", "application/json")
		if status, ok := d.answer[r.Method+" "+r.URL.Path]; ok {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"message":"refused","code":"invalid_api_key","type":"auth","link":""}`)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/indexes/corpus/documents" {
			offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			page := d.held[min(offset, len(d.held)):min(offset+limit, len(d.held))]
			_ = json.NewEncoder(w).Encode(map[string]any{"results": page, "offset": offset, "limit": limit, "total": len(d.held)})
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/tasks" {
			from, _ := strconv.Atoi(r.URL.Query().Get("from"))
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			page := d.taskLog[min(from, len(d.taskLog)):min(from+limit, len(d.taskLog))]
			var next any
			if from+limit < len(d.taskLog) {
				next = from + limit
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": page, "limit": limit, "from": from, "next": next, "total": len(d.taskLog)})
			return
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/tasks/") {
			uid := strings.TrimPrefix(r.URL.Path, "/tasks/")
			seen := d.statuses[uid]
			status := "succeeded"
			if len(seen) > 0 {
				status = seen[0]
				if len(seen) > 1 {
					d.statuses[uid] = seen[1:]
				}
			}
			task := map[string]any{"uid": json.Number(uid), "status": status, "type": "settingsUpdate"}
			if status == "failed" {
				task["error"] = map[string]string{"message": "it failed", "code": d.failures[uid], "type": "invalid_request", "link": ""}
			}
			_ = json.NewEncoder(w).Encode(task)
			return
		}
		tasks++
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"taskUid": tasks, "indexUid": "corpus", "status": "enqueued"})
	}))
	t.Cleanup(server.Close)
	return server
}

func (d *double) writes() []call {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []call
	for _, c := range d.calls {
		if c.Method != http.MethodGet {
			out = append(out, c)
		}
	}
	return out
}

func newClient(server *httptest.Server) *Client {
	return New(server.URL+"/", "the-key", WithPollInterval(time.Millisecond))
}

func TestEnsureIndexCreatesTheIndexKeyedByIDThenWritesItsSettings(t *testing.T) {
	d := &double{}
	c := newClient(d.serve(t))
	if err := c.EnsureIndex(context.Background()); err != nil {
		t.Fatalf("EnsureIndex: %v", err)
	}
	writes := d.writes()
	if len(writes) != 2 {
		t.Fatalf("EnsureIndex sent %d writes, want the index's creation and its settings: %+v", len(writes), writes)
	}
	create, settings := writes[0], writes[1]
	if create.Method != http.MethodPost || create.Path != "/indexes" {
		t.Errorf("first write = %s %s, want POST /indexes", create.Method, create.Path)
	}
	assertJSON(t, create.Body, `{"uid":"corpus","primaryKey":"id"}`)
	if settings.Method != http.MethodPatch || settings.Path != "/indexes/corpus/settings" {
		t.Errorf("second write = %s %s, want PATCH /indexes/corpus/settings", settings.Method, settings.Path)
	}
	assertJSON(t, settings.Body, `{
		"searchableAttributes": ["title", "text", "locator", "body", "speakers", "participants"],
		"filterableAttributes": ["kind", "source", "dateNum", "public", "readers", "participants", "locator", "ordinal"],
		"sortableAttributes": ["dateNum"],
		"distinctAttribute": "locator",
		"typoTolerance": null,
		"pagination": {"maxTotalHits": 100000},
		"embedders": {"vertex": {"source": "userProvided", "dimensions": 768}}
	}`)
	for _, c := range d.calls {
		if c.Auth != "Bearer the-key" {
			t.Errorf("%s %s carried Authorization %q, want the key as a bearer", c.Method, c.Path, c.Auth)
		}
	}
	if !d.polled("1") || !d.polled("2") {
		t.Errorf("EnsureIndex did not wait for both tasks: %+v", d.calls)
	}
}

func TestEnsureIndexTakesAnIndexThatAlreadyExists(t *testing.T) {
	d := &double{statuses: map[string][]string{"1": {"failed"}}, failures: map[string]string{"1": "index_already_exists"}}
	if err := newClient(d.serve(t)).EnsureIndex(context.Background()); err != nil {
		t.Fatalf("EnsureIndex over an existing index: %v", err)
	}
	if writes := d.writes(); len(writes) != 2 {
		t.Fatalf("EnsureIndex sent %d writes, want the settings written after the existing index: %+v", len(writes), writes)
	}
}

func TestEnsureIndexFailsOnSettingsMeilisearchRefused(t *testing.T) {
	d := &double{statuses: map[string][]string{"2": {"failed"}}, failures: map[string]string{"2": "invalid_settings_embedders"}}
	err := newClient(d.serve(t)).EnsureIndex(context.Background())
	var failed *TaskError
	if !errors.As(err, &failed) || failed.Code != "invalid_settings_embedders" {
		t.Fatalf("EnsureIndex = %v, want the task's error", err)
	}
}

func TestWaitTaskPollsUntilTheTaskIsDone(t *testing.T) {
	d := &double{statuses: map[string][]string{"7": {"enqueued", "processing", "processing", "succeeded"}}}
	task, err := newClient(d.serve(t)).WaitTask(context.Background(), 7)
	if err != nil {
		t.Fatalf("WaitTask: %v", err)
	}
	if task.Status != "succeeded" || task.UID != 7 {
		t.Fatalf("WaitTask = %+v, want task 7 succeeded", task)
	}
	if n := len(d.calls); n != 4 {
		t.Fatalf("WaitTask polled %d times, want 4", n)
	}
}

func TestWaitTaskReadsACanceledTaskAsAnError(t *testing.T) {
	d := &double{statuses: map[string][]string{"3": {"canceled"}}}
	if _, err := newClient(d.serve(t)).WaitTask(context.Background(), 3); err == nil {
		t.Fatal("WaitTask over a canceled task succeeded")
	}
}

func TestWaitTaskStopsWithItsContext(t *testing.T) {
	d := &double{statuses: map[string][]string{"4": {"processing"}}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := newClient(d.serve(t)).WaitTask(ctx, 4); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitTask = %v, want the context's deadline", err)
	}
}

func TestARefusedKeyIsNotGranted(t *testing.T) {
	d := &double{answer: map[string]int{"POST /indexes": http.StatusForbidden}}
	if err := newClient(d.serve(t)).EnsureIndex(context.Background()); !errors.Is(err, searchapp.ErrNotGranted) {
		t.Fatalf("EnsureIndex = %v, want searchapp.ErrNotGranted", err)
	}
}

func TestPutAddsPassagesAsTheyAreAndWaits(t *testing.T) {
	d := &double{}
	c := newClient(d.serve(t))
	passages := Passages(Document{
		Locator: "meetings/2026/trial review.md", Kind: "meeting", Date: "2026-11-05",
		Source: "meetings", Title: "Trial review", Participants: []string{"Mara Fraser"},
		Readers: []string{" Mara@Acme.example "}, Markdown: "# Trial review\n\nThe lower block responded.",
	})
	passages[0].Embedding = []float32{0.5, -1}
	if err := c.Put(context.Background(), passages); err != nil {
		t.Fatalf("Put: %v", err)
	}
	writes := d.writes()
	if len(writes) != 1 || writes[0].Method != http.MethodPost || writes[0].Path != "/indexes/corpus/documents" || writes[0].Query != "" {
		t.Fatalf("Put sent %+v, want one POST /indexes/corpus/documents", writes)
	}
	assertJSON(t, writes[0].Body, `[{
		"id": "`+passages[0].ID+`",
		"locator": "meetings/2026/trial review.md",
		"ordinal": 0,
		"kind": "meeting",
		"date": "2026-11-05",
		"dateNum": 20261105,
		"source": "meetings",
		"title": "Trial review",
		"participants": ["Mara Fraser"],
		"public": false,
		"readers": ["mara@acme.example"],
		"text": "# Trial review\n\nThe lower block responded.",
		"body": "# Trial review\n\nThe lower block responded.",
		"speakers": [],
		"shape": 1,
		"_vectors": {"vertex": [0.5, -1]}
	}]`)
	if !d.polled("1") {
		t.Errorf("Put did not wait for its task: %+v", d.calls)
	}
}

func TestPassagesAreAtMostPassageLimitWithStableValidIDs(t *testing.T) {
	doc := Document{Locator: "library/Zotero: ä paper (2024).md", Markdown: "# A\n\n" + strings.Repeat("word ", 400) + "\n\n# B\n\n" + strings.Repeat("ä", 900)}
	passages := Passages(doc)
	if len(passages) < 3 {
		t.Fatalf("Passages made %d passages of a ~2,800-byte document, want at least 3", len(passages))
	}
	valid := regexp.MustCompile(`^[A-Za-z0-9_-]{1,511}$`)
	seen := map[string]bool{}
	for i, p := range passages {
		if len(p.Text) > PassageLimit {
			t.Errorf("passage %d holds %d bytes, over PassageLimit", i, len(p.Text))
		}
		if p.Ordinal != i || p.Locator != doc.Locator {
			t.Errorf("passage %d = ordinal %d of %q", i, p.Ordinal, p.Locator)
		}
		if !valid.MatchString(p.ID) || seen[p.ID] {
			t.Errorf("passage %d's id %q is not a distinct Meilisearch id", i, p.ID)
		}
		seen[p.ID] = true
	}
	again := Passages(doc)
	if passages[1].ID != again[1].ID {
		t.Errorf("a passage's id moved between calls: %q, %q", passages[1].ID, again[1].ID)
	}
	if other := Passages(Document{Locator: doc.Locator + "x", Markdown: doc.Markdown}); other[1].ID == passages[1].ID {
		t.Errorf("two locators' passages share id %q", other[1].ID)
	}
}

func TestAPassageOfAnUnknownDateHasNoDateNumAndNoVectorYet(t *testing.T) {
	data, err := json.Marshal(Passages(Document{Locator: "x.md", Date: "sometime", Markdown: "words"})[0])
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["dateNum"]; ok {
		t.Errorf("an unparseable date became dateNum %v: unknown is not zero", got["dateNum"])
	}
	if got["date"] != "sometime" {
		t.Errorf("date = %v, want it as given", got["date"])
	}
	if !reflect.DeepEqual(got["_vectors"], map[string]any{"vertex": nil}) {
		t.Errorf("_vectors = %v, want vertex's null until embedded", got["_vectors"])
	}
	if !reflect.DeepEqual(got["readers"], []any{}) || !reflect.DeepEqual(got["participants"], []any{}) {
		t.Errorf("readers %v, participants %v: want empty arrays, which a filter reads", got["readers"], got["participants"])
	}
}

func (d *double) polled(uid string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.ContainsFunc(d.calls, func(c call) bool { return c.Method == http.MethodGet && c.Path == "/tasks/"+uid })
}

func assertJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("body %s is not JSON: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("want %s is not JSON: %v", want, err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("body = %s\nwant %s", got, want)
	}
}
