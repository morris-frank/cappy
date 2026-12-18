package gcs_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
)

func TestTheMetadataServerIsAskedForATokenOnce(t *testing.T) {
	var asked atomic.Int64
	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		// Without this header the metadata server refuses, and its whole
		// purpose is that a request which can be made by accident — a stray
		// redirect, a confused proxy — does not yield a credential.
		if r.Header.Get("Metadata-Flavor") != "Google" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"metadata-token","expires_in":3599,"token_type":"Bearer"}`)
	}))
	t.Cleanup(metadata.Close)

	tokens := gcs.NewMetadataTokens(gcs.WithMetadataURL(metadata.URL))

	for range 3 {
		got, err := tokens.Token(context.Background())
		if err != nil {
			t.Fatalf("Token() error = %v, want nil", err)
		}
		if got != "metadata-token" {
			t.Errorf("Token() = %q, want the metadata server's token", got)
		}
	}

	// A token lasts an hour and a refresh makes hundreds of requests. Fetching
	// one per request would be hundreds of round trips for nothing.
	if asked.Load() != 1 {
		t.Errorf("asked the metadata server %d times, want 1", asked.Load())
	}
}

// Off a Google runtime there is no metadata server, and the connection failure
// arrives as a dial error rather than as a status. It has to name what is
// missing, because "connection refused" to an address the operator never
// configured explains nothing.
func TestNoMetadataServerSaysSo(t *testing.T) {
	unreachable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	unreachable.Close()

	tokens := gcs.NewMetadataTokens(gcs.WithMetadataURL(unreachable.URL))

	_, err := tokens.Token(context.Background())
	if err == nil {
		t.Fatal("Token() error = nil, want a failure")
	}
	if !strings.Contains(err.Error(), "metadata server") {
		t.Errorf("Token() error = %v, want it to name the metadata server", err)
	}
}

func TestATokenResponseWithoutATokenIsAnError(t *testing.T) {
	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"expires_in":3599}`)
	}))
	t.Cleanup(metadata.Close)

	if _, err := gcs.NewMetadataTokens(gcs.WithMetadataURL(metadata.URL)).Token(context.Background()); err == nil {
		t.Error("Token() error = nil, want a failure: an empty token authenticates nothing")
	}
}
