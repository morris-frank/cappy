package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/extract/adapter/openrouterocr"
	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

// fakeOCR points the Mistral converter at a fixture answering status and body,
// and counts what it was asked.
func fakeOCR(t *testing.T, status int, body string) *int {
	t.Helper()
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	previous := newOCRConverter
	newOCRConverter = func(apiKey string) extractapp.Converter {
		return openrouterocr.New(apiKey, openrouterocr.WithBaseURL(srv.URL), openrouterocr.WithHTTPClient(srv.Client()))
	}
	t.Cleanup(func() { newOCRConverter = previous })
	return &posts
}

// ocrConverts points the Mistral converter at a fixture whose OCR reads
// markdown out of every PDF, keys the pass, and counts what it was asked.
func ocrConverts(t *testing.T, markdown string) *int {
	t.Helper()
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "key")
	text := "<file name=\"paper.pdf\">\n" + markdown + "</file>"
	answer, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{
		"role": "assistant", "content": "x",
		"annotations": []any{map[string]any{"type": "file", "file": map[string]any{
			"hash": "h", "name": "paper.pdf", "content": []any{map[string]string{"type": "text", "text": text}},
		}}},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	return fakeOCR(t, http.StatusOK, string(answer))
}

// keepRaw is a cleaner that declines, so a projection's body is the OCR's.
func keepRaw(t *testing.T) {
	t.Helper()
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "key")
	previous := newCompleter
	newCompleter = func(string) llmapp.Completer { return cleaningCompleter{new(string)} }
	t.Cleanup(func() { newCompleter = previous })
}

// OpenRouter's refusal is an item's "could not convert" note, and the pass
// goes on to every other item.
func TestExecute_PullZotero_ARefusedOCRIsACouldNotConvertNoteAndThePassGoesOn(t *testing.T) {
	l := newZoteroLibrary(t)
	t.Setenv(envConverter, "")
	keepRaw(t)
	fakeOCR(t, http.StatusTooManyRequests, `{"error":{"code":429,"message":"Rate limit exceeded"}}`)

	result := l.pull(t, "--full")
	if result.MetadataOnly != result.Found || result.Found == 0 {
		t.Errorf("result = %+v, want every item metadata only", result)
	}
	note := l.projection(t, []byte(zoteroStandIn))
	if !strings.Contains(note, "could not convert the attachment") || !strings.Contains(note, "(429)") {
		t.Errorf("projection =\n%s\nwant it to say the conversion was refused, and how", note)
	}
}

type signingStore struct {
	objectstore.Store
	key string
	ttl time.Duration
}

func (s *signingStore) SignedURL(_ context.Context, key string, ttl time.Duration) (string, error) {
	s.key, s.ttl = key, ttl
	return "https://signed/" + key, nil
}

// Only a store that can sign offers a URL, and it lives one conversion.
func TestCustodyURLIsOfferedOnlyWhereTheStoreSigns(t *testing.T) {
	if custodyURL(localfs.New(t.TempDir()), "intake/a.pdf") != nil {
		t.Error("a data root offered a URL")
	}
	signer := &signingStore{Store: objectstoretest.NewMemory()}
	url := custodyURL(signer, "intake/a.pdf")
	if url == nil {
		t.Fatal("a signing store offered no URL")
	}
	got, err := url(context.Background())
	if err != nil || got != "https://signed/intake/a.pdf" || signer.ttl != signedURLTTL {
		t.Errorf("url = %q, %v; ttl %s", got, err, signer.ttl)
	}
}
