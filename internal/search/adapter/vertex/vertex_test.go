package vertex

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	searchapp "github.com/morris-frank/cappy/internal/search/app"
)

type token string

func (t token) Token(context.Context) (string, error) { return string(t), nil }

func TestEmbedBatchesAsRetrievalDocumentsWithTheCallersToken(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/v1/projects/example-project/locations/europe-west3/publishers/google/models/"+Model+":predict" {
			t.Errorf("path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer job-token" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		var body struct{ Instances []instance }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		var answer struct {
			Predictions []prediction `json:"predictions"`
		}
		for _, in := range body.Instances {
			if in.TaskType != "RETRIEVAL_DOCUMENT" {
				t.Errorf("task_type %q", in.TaskType)
			}
			var p prediction
			p.Embeddings.Values = make([]float32, Dimensions)
			p.Embeddings.Values[0] = float32(len(in.Content))
			answer.Predictions = append(answer.Predictions, p)
		}
		_ = json.NewEncoder(w).Encode(answer)
	}))
	defer server.Close()

	passages := make([]string, batch+1)
	for i := range passages {
		passages[i] = string(make([]byte, i+1))
	}
	vectors, err := New("example-project", token("job-token"), WithBaseURL(server.URL)).Embed(t.Context(), passages)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 2 || len(vectors) != len(passages) || vectors[batch][0] != float32(batch+1) {
		t.Fatalf("%d requests, %d vectors: want two batches answered in order", requests, len(vectors))
	}
}

func TestEmbedReadsAForbiddenAsNotGranted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"status":"PERMISSION_DENIED"}}`, http.StatusForbidden)
	}))
	defer server.Close()
	_, err := New("p", token("t"), WithBaseURL(server.URL)).Embed(t.Context(), []string{"words"})
	if !errors.Is(err, searchapp.ErrNotGranted) {
		t.Fatalf("Embed = %v, want ErrNotGranted", err)
	}
}

func TestEmbedReadsATooManyRequestsAsThrottled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"status":"RESOURCE_EXHAUSTED"}}`, http.StatusTooManyRequests)
	}))
	defer server.Close()
	_, err := New("p", token("t"), WithBaseURL(server.URL)).Embed(t.Context(), []string{"words"})
	if !errors.Is(err, searchapp.ErrThrottled) {
		t.Fatalf("Embed = %v, want ErrThrottled", err)
	}
}

func TestEmbedQueryAsksForARetrievalQuery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Instances []instance }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if len(body.Instances) != 1 || body.Instances[0].TaskType != "RETRIEVAL_QUERY" || body.Instances[0].Content != "Bodenfeuchte" {
			t.Errorf("instances %+v", body.Instances)
		}
		var p prediction
		p.Embeddings.Values = make([]float32, Dimensions)
		_ = json.NewEncoder(w).Encode(map[string]any{"predictions": []prediction{p}})
	}))
	defer server.Close()
	vector, err := New("p", token("t"), WithBaseURL(server.URL)).EmbedQuery(t.Context(), "Bodenfeuchte")
	if err != nil || len(vector) != Dimensions {
		t.Fatalf("EmbedQuery = %d dimensions, %v", len(vector), err)
	}
}
