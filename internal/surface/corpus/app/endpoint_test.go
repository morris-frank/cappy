package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/console"
)

// fakeCorpus is the public corpus as a list, recording what it was asked.
type fakeCorpus struct {
	docs    []Document
	failing error
	asked   []string
}

func (f *fakeCorpus) Search(_ context.Context, query string, in SearchIn) ([]Hit, error) {
	f.asked = append(f.asked, "search "+query)
	if in != SearchAll {
		f.asked[len(f.asked)-1] += fmt.Sprintf(" in %d", in)
	}
	if f.failing != nil {
		return nil, f.failing
	}
	var hits []Hit
	for _, doc := range f.docs {
		if strings.Contains(doc.Markdown, query) {
			hits = append(hits, Hit{Source: doc.Source, Title: doc.Title, Locator: doc.Locator, Line: doc.Markdown})
		}
	}
	return hits, nil
}

func (f *fakeCorpus) Fetch(_ context.Context, locator string) (Document, bool, error) {
	f.asked = append(f.asked, "fetch "+locator)
	if f.failing != nil {
		return Document{}, false, f.failing
	}
	for _, doc := range f.docs {
		if doc.Locator == locator {
			return doc, true, nil
		}
	}
	return Document{}, false, nil
}

func (f *fakeCorpus) List(context.Context) ([]Entry, error) {
	f.asked = append(f.asked, "list")
	if f.failing != nil {
		return nil, f.failing
	}
	var entries []Entry
	for _, doc := range f.docs {
		entries = append(entries, doc.Entry())
	}
	return entries, nil
}

func slackDoc() Document {
	return Document{Source: "slack", Title: "trial", Locator: "slack/channels/C1/messages/1", Markdown: "nitrogen on plot 4"}
}

func newTestEndpoint(t *testing.T, corpus Corpus, logs *bytes.Buffer) http.Handler {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(logs, nil))
	endpoint, err := New(console.Default(), NewAnswers(corpus, nil), logger)
	if err != nil {
		t.Fatal(err)
	}
	return endpoint.Handler()
}

func get(t *testing.T, handler http.Handler, method, target string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, target, nil))
	var body map[string]any
	if strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s %s answered %q, which is not JSON: %v", method, target, rec.Body.String(), err)
		}
	}
	return rec.Code, body
}

// TestEveryRESTOperationIsRoutedAndNothingElseIs is this surface's half of
// the conformance walk, against the unexported routing table.
func TestEveryRESTOperationIsRoutedAndNothingElseIs(t *testing.T) {
	var routed []string
	for name := range (&Endpoint{}).operations() {
		routed = append(routed, name)
	}
	if err := console.Default().Conformance(console.SurfaceREST, routed); err != nil {
		t.Error(err)
	}
	if len(console.Default().For(console.SurfaceREST)) == 0 {
		t.Error("the catalogue binds no operation to rest, and an empty set conforms to an empty one")
	}
}

func TestNoMutatingOperationIsBoundToTheRESTSurface(t *testing.T) {
	for _, op := range console.Default().For(console.SurfaceREST) {
		if op.Mutating {
			t.Errorf("%s is mutating and bound to rest; the public corpus is read and nothing else", op.Name)
		}
	}
}

func TestASearchAnswersThePublicHitsInTheEnvelope(t *testing.T) {
	corpus := &fakeCorpus{docs: []Document{slackDoc()}}
	status, body := get(t, newTestEndpoint(t, corpus, &bytes.Buffer{}), http.MethodGet, "/v1/search?query=nitrogen")

	if status != http.StatusOK || body["operation"] != "document-search" || body["status"] != "ok" {
		t.Fatalf("status %d, body %v; want 200 and document-search's ok envelope", status, body)
	}
	data, _ := body["data"].(map[string]any)
	if data["scope"] != "public" || data["query"] != "nitrogen" {
		t.Errorf("data = %v, want the public scope and the query as asked", data)
	}
	hits, _ := data["hits"].([]any)
	if len(hits) != 1 {
		t.Fatalf("hits = %v, want one", data["hits"])
	}
	want := map[string]any{"source": "slack", "title": "trial", "locator": "slack/channels/C1/messages/1", "line": "nitrogen on plot 4"}
	if !reflect.DeepEqual(hits[0], want) {
		t.Errorf("hit = %v, want %v", hits[0], want)
	}

	// Nothing matched is an empty list, never null.
	_, body = get(t, newTestEndpoint(t, corpus, &bytes.Buffer{}), http.MethodGet, "/v1/search?query=zzz")
	if hits, ok := body["data"].(map[string]any)["hits"].([]any); !ok || len(hits) != 0 {
		t.Errorf("data = %v, want an empty hits list", body["data"])
	}
}

// The query line's in: says which part of a document is searched, so the
// operation keeps its one argument; the rest of the line is asked as typed.
func TestASearchReadsInFromTheQueryLine(t *testing.T) {
	corpus := &fakeCorpus{}
	handler := newTestEndpoint(t, corpus, &bytes.Buffer{})
	for target, want := range map[string]string{
		"/v1/search?query=" + url.QueryEscape(`in:content Ada "lower block"`): `search Ada "lower block" in 1`,
		"/v1/search?query=" + url.QueryEscape("Ada IN:meta"):                  "search Ada in 2",
		"/v1/search?query=" + url.QueryEscape("in:all Ada"):                   "search Ada",
		"/v1/search?query=" + url.QueryEscape("Ada participant:bo"):           "search Ada participant:bo",
	} {
		corpus.asked = nil
		if status, body := get(t, handler, http.MethodGet, target); status != http.StatusOK || len(corpus.asked) != 1 || corpus.asked[0] != want {
			t.Errorf("GET %s = %d %v, asked %q; want %q", target, status, body, corpus.asked, want)
		}
	}
	corpus.asked = nil
	for _, query := range []string{"in:speakers Ada", "in:content in:meta Ada", "-in:content Ada", "in:content"} {
		if status, _ := get(t, handler, http.MethodGet, "/v1/search?query="+url.QueryEscape(query)); status != http.StatusBadRequest {
			t.Errorf("GET ?query=%s = %d, want 400", query, status)
		}
	}
	if len(corpus.asked) != 0 {
		t.Errorf("the corpus was asked %v; a search of no known part asks nothing", corpus.asked)
	}
}

func TestAFetchAnswersTheDocumentAndAnUnknownLocatorIsNotFound(t *testing.T) {
	handler := newTestEndpoint(t, &fakeCorpus{docs: []Document{slackDoc()}}, &bytes.Buffer{})

	status, body := get(t, handler, http.MethodGet, "/v1/fetch?locator=slack/channels/C1/messages/1")
	doc, _ := body["data"].(map[string]any)["document"].(map[string]any)
	if status != http.StatusOK || body["operation"] != "document-read" || doc["markdown"] != "nitrogen on plot 4" {
		t.Errorf("status %d, body %v; want 200 and the document's markdown", status, body)
	}

	// Outside the public scope and absent read the same: 404, and nothing
	// that says which.
	status, body = get(t, handler, http.MethodGet, "/v1/fetch?locator=teams/meetings/secret")
	if status != http.StatusNotFound || strings.Contains(toJSON(t, body), "teams") {
		t.Errorf("status %d, body %v; want 404 naming nothing of what was asked", status, body)
	}
}

func TestAMissingArgumentIsABadRequestAndAsksTheCorpusNothing(t *testing.T) {
	corpus := &fakeCorpus{}
	handler := newTestEndpoint(t, corpus, &bytes.Buffer{})
	for _, target := range []string{"/v1/search", "/v1/search?query=%20", "/v1/fetch"} {
		if status, _ := get(t, handler, http.MethodGet, target); status != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400", target, status)
		}
	}
	if len(corpus.asked) != 0 {
		t.Errorf("the corpus was asked %v; a request with no argument must reach nothing", corpus.asked)
	}
}

func TestAWriteMethodIsRefusedByTheRoute(t *testing.T) {
	handler := newTestEndpoint(t, &fakeCorpus{}, &bytes.Buffer{})
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if status, _ := get(t, handler, method, "/v1/search?query=x"); status != http.StatusMethodNotAllowed {
			t.Errorf("%s /v1/search = %d, want 405", method, status)
		}
	}
}

func TestAFailureIsLoggedAndNotSent(t *testing.T) {
	var logs bytes.Buffer
	corpus := &fakeCorpus{failing: errors.New("read /Users/somebody/.local/share/mario: permission denied")}
	status, body := get(t, newTestEndpoint(t, corpus, &logs), http.MethodGet, "/v1/search?query=x")

	if status != http.StatusInternalServerError || strings.Contains(toJSON(t, body), "/Users") {
		t.Errorf("status %d, body %v; want 500 without the failure's own words", status, body)
	}
	if !strings.Contains(logs.String(), "permission denied") {
		t.Errorf("log = %q, want the failure where the operator reads it", logs.String())
	}
}

// G1: a listing whose database cannot answer is a 503 to retry, never an
// empty or a stale answer.
func TestAnUnavailableListingIsServiceUnavailable(t *testing.T) {
	var logs bytes.Buffer
	corpus := &fakeCorpus{failing: fmt.Errorf("%w: dial tcp: refused", ErrDependencyUnavailable)}
	status, body := get(t, newTestEndpoint(t, corpus, &logs), http.MethodGet, "/v1/search?query=x")
	if status != http.StatusServiceUnavailable || strings.Contains(toJSON(t, body), "refused") {
		t.Errorf("status %d, body %v; want 503 without the failure's own words", status, body)
	}
}

// An index not consulted is a 503 to retry saying why, never a 500: the
// reader is told the index was not asked, not that the operation broke.
func TestAnIndexNotConsultedIsServiceUnavailableSayingWhy(t *testing.T) {
	corpus := &fakeCorpus{failing: NotConsulted{Reason: "the corpus index is being upgraded"}}
	handler := newTestEndpoint(t, corpus, &bytes.Buffer{})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/search?query=x", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), "the corpus index is being upgraded") {
		t.Errorf("status %d, Retry-After %q, body %s; want 503 naming the reason", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
	}
}

// TestTheRequestLogCarriesTheMethodAndTheStatusAndNothingElse: a query string
// is a caller's words, and on this surface it is what they searched for.
func TestTheRequestLogCarriesTheMethodAndTheStatusAndNothingElse(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	handler := Logged(newTestEndpoint(t, &fakeCorpus{docs: []Document{slackDoc()}}, &bytes.Buffer{}), logger)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/search?query=secretword", nil)
	req.Header.Set("Authorization", "Bearer secrettoken")
	req.Header.Set("User-Agent", "secretagent")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	var record map[string]any
	if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
		t.Fatalf("log = %q, want one JSON record: %v", logs.String(), err)
	}
	for _, secret := range []string{"secretword", "secrettoken", "secretagent", "/v1/search"} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("log = %s carries %q", logs.String(), secret)
		}
	}
	delete(record, "time")
	delete(record, "level")
	delete(record, "msg")
	want := map[string]any{"method": "GET", "status": float64(200)}
	if !reflect.DeepEqual(record, want) {
		t.Errorf("record = %v, want method and status alone", record)
	}
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// TestThePortHasNoMethodThatCouldReadASingleOperatorSource holds the package
// doc's claim as the port's shape: three methods, each taking at most the
// caller's one string and nothing that could name a scope, a source or a path:
// Search's SearchIn is a closed set of numbers, which can name none.
func TestThePortHasNoMethodThatCouldReadASingleOperatorSource(t *testing.T) {
	port := reflect.TypeFor[Corpus]()
	var names []string
	for i := range port.NumMethod() {
		method := port.Method(i)
		names = append(names, method.Name)
		in := method.Type.NumIn()
		if method.Name == "Search" && in == 3 && method.Type.In(2) == reflect.TypeFor[SearchIn]() {
			in = 2
		}
		if in < 1 || in > 2 || method.Type.In(0) != reflect.TypeFor[context.Context]() || (in == 2 && method.Type.In(1).Kind() != reflect.String) {
			t.Errorf("%s takes %v; a read takes a context and at most the caller's one string", method.Name, method.Type)
		}
	}
	if want := []string{"Fetch", "List", "Search"}; !reflect.DeepEqual(names, want) {
		t.Errorf("Corpus has %v, want %v and nothing a scope could arrive through", names, want)
	}
}

// capture-read streams a recording into its envelope's base64 rather than
// reading it whole, and the envelope is the one a buffered read answers.
func TestCaptureReadStreamsACapture(t *testing.T) {
	endpoint, err := New(console.Default(), NewAnswers(&fakeCorpus{}, streamedCustody{t}), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	endpoint.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, Prefix+"/object?key="+recordingKey, nil))
	var envelope struct {
		Operation, Status, Summary string
		Data                       ObjectResult
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/object = %d %s, %v", rec.Code, rec.Body.String(), err)
	}
	want := ObjectResult{SchemaVersion: resultVersion, Key: recordingKey, Data: []byte("0123456789")}
	if envelope.Operation != "capture-read" || envelope.Status != "ok" || envelope.Summary != "10 bytes" || !reflect.DeepEqual(envelope.Data, want) {
		t.Errorf("envelope = %+v, want capture-read's of %+v", envelope, want)
	}

	rec = httptest.NewRecorder()
	endpoint.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, Prefix+"/object?key=intake/teams/other.mp4", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("an unheld capture = %d, want 404", rec.Code)
	}
}
