package app

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// headerIdentifier believes a header, which only a test may do.
type headerIdentifier struct{}

func (headerIdentifier) Identify(r *http.Request) (string, error) {
	if reader := r.Header.Get("X-Test-Reader"); reader != "" {
		return reader, nil
	}
	return "", errors.New("no credential")
}

func TestAnIdentifiedListenerRefusesAnUnverifiedRequestBeforeAnyRoute(t *testing.T) {
	corpus := &fakeCorpus{docs: []Document{slackDoc()}}
	var logs bytes.Buffer
	handler := Identified(newTestEndpoint(t, corpus, &logs), headerIdentifier{}, slog.New(slog.NewTextHandler(&logs, nil)))

	status, body := get(t, handler, http.MethodGet, "/v1/search?query=nitrogen")
	if status != http.StatusUnauthorized || body["error"] != "unverified" {
		t.Fatalf("status %d, body %v; want 401 unverified", status, body)
	}
	if len(corpus.asked) != 0 {
		t.Errorf("the corpus was asked %v before anybody was verified", corpus.asked)
	}
}

func TestAVerifiedSearchIsAnsweredForItsReaderInTheReadableScope(t *testing.T) {
	corpus := &fakeCorpus{docs: []Document{slackDoc()}}
	var seen string
	inner := newTestEndpoint(t, corpus, &bytes.Buffer{})
	spy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = ReaderFrom(r.Context())
		inner.ServeHTTP(w, r)
	})
	handler := Identified(spy, headerIdentifier{}, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/search?query=nitrogen", nil)
	req.Header.Set("X-Test-Reader", "ada@acme.example")
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"scope":"readable"`) {
		t.Fatalf("status %d, body %s; want 200 in the readable scope", rec.Code, rec.Body.String())
	}
	if seen != "ada@acme.example" {
		t.Errorf("the route ran for %q, want the verified reader", seen)
	}
}

func TestNoReaderIsKnownWithoutAVerifiedCredential(t *testing.T) {
	if _, ok := ReaderFrom(t.Context()); ok {
		t.Fatal("a bare context named a reader")
	}
	if _, ok := ReaderFrom(WithReader(t.Context(), "")); ok {
		t.Fatal("an empty reader was taken for somebody")
	}
}
