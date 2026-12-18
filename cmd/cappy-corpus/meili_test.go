package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// meiliDouble answers every write as an enqueued task and every task as
// succeeded, recording the paths it was asked for.
func meiliDouble(t *testing.T) (url string, paths func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{"uid": 1, "status": "succeeded"})
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"taskUid": 1, "status": "enqueued"})
	}))
	t.Cleanup(server.Close)
	return server.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func TestMeiliIndexIsOffWhenItsURLAndKeyAreAllThereIs(t *testing.T) {
	url, paths := meiliDouble(t)
	t.Setenv(envCorpusIndex, "")
	t.Setenv(envMeiliURL, url)
	t.Setenv(envMeiliKey, "the-key")
	var stderr bytes.Buffer
	if err := ensureMeiliIndex(context.Background(), &stderr); err != nil {
		t.Fatalf("ensureMeiliIndex = %v", err)
	}
	if stderr.Len() != 0 || len(paths()) != 0 {
		t.Fatalf("switched off, the pass wrote %q and called %v: it must be as before", stderr.String(), paths())
	}
}

func TestMeiliIndexIsOffForAValueNamingNoIndex(t *testing.T) {
	url, paths := meiliDouble(t)
	t.Setenv(envMeiliURL, url)
	t.Setenv(envMeiliKey, "the-key")
	for _, value := range []string{"snapshot", "Meilisearch-ish", "1"} {
		t.Setenv(envCorpusIndex, value)
		if on, _ := meiliSwitch(); on {
			t.Errorf("%s=%q switched Meilisearch on", envCorpusIndex, value)
		}
		var stderr bytes.Buffer
		if err := ensureMeiliIndex(context.Background(), &stderr); err != nil {
			t.Errorf("%s=%q: ensureMeiliIndex = %v, want the index not consulted, never a failed pass", envCorpusIndex, value, err)
		}
	}
	if len(paths()) != 0 {
		t.Fatalf("an index no value named was called: %v", paths())
	}
}

func TestMeiliIndexSwitchedOnEnsuresTheIndex(t *testing.T) {
	url, paths := meiliDouble(t)
	t.Setenv(envCorpusIndex, "meilisearch")
	t.Setenv(envMeiliURL, url)
	t.Setenv(envMeiliKey, "the-key")
	var stderr bytes.Buffer
	if err := ensureMeiliIndex(context.Background(), &stderr); err != nil {
		t.Fatalf("ensureMeiliIndex = %v", err)
	}
	called := strings.Join(paths(), "\n")
	if !strings.Contains(called, "POST /indexes") || !strings.Contains(called, "PATCH /indexes/corpus/settings") {
		t.Fatalf("switched on, the pass called %v, want the index and its settings ensured", paths())
	}
	if !strings.Contains(stderr.String(), "settings ensured") {
		t.Errorf("stderr = %q, want the settings said ensured", stderr.String())
	}
}

func TestMeiliIndexSwitchedOnWithoutItsKeyIsNotConsulted(t *testing.T) {
	url, paths := meiliDouble(t)
	t.Setenv(envCorpusIndex, "meilisearch")
	t.Setenv(envMeiliURL, url)
	t.Setenv(envMeiliKey, "")
	var stderr bytes.Buffer
	if err := ensureMeiliIndex(context.Background(), &stderr); err != nil {
		t.Fatalf("ensureMeiliIndex = %v, want not consulted, never a failed pass", err)
	}
	if len(paths()) != 0 {
		t.Fatalf("an index with no key was called: %v", paths())
	}
}
