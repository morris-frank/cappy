package adapter_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/adapter"
)

const originToken = "ghp_origin-test-token-do-not-leak"

func TestOpenPullRequestsIsOriginsOpenCountFromOnePost(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "bearer "+originToken {
			t.Errorf("request = %s with Authorization %q", r.Method, r.Header.Get("Authorization"))
		}
		var req struct {
			Query     string            `json:"query"`
			Variables map[string]string `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Variables["owner"] != "Acme" || req.Variables["name"] != "mario" || !strings.Contains(req.Query, "states: OPEN") {
			t.Errorf("query = %q, variables = %v", req.Query, req.Variables)
		}
		_, _ = w.Write([]byte(`{"data":{"repository":{"pullRequests":{"totalCount":3}}}}`))
	}))
	defer srv.Close()

	n, err := adapter.NewOrigin(t.TempDir(), "Acme", "mario", func() string { return originToken },
		adapter.WithOriginEndpoint(srv.URL), adapter.WithHTTPClient(srv.Client())).OpenPullRequests(context.Background())
	if err != nil || n != 3 {
		t.Fatalf("OpenPullRequests = %d, %v; want 3", n, err)
	}
	if calls != 1 {
		t.Errorf("GitHub asked %d times, want 1", calls)
	}
}

// No token, no GitHub coordinate, a refusal and an unresolved repository are
// each an error and never zero pull requests: zero is an answer.
func TestOpenPullRequestsThatCouldNotBeReadIsAnErrorAndNeverZero(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if strings.Contains(r.URL.Path, "refused") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"repository":null},"errors":[{"message":"not found"}]}`))
	}))
	defer srv.Close()

	for name, origin := range map[string]adapter.Origin{
		"no token":      adapter.NewOrigin(t.TempDir(), "o", "n", func() string { return "" }, adapter.WithOriginEndpoint(srv.URL)),
		"no repository": adapter.NewOrigin(t.TempDir(), "", "", func() string { return originToken }, adapter.WithOriginEndpoint(srv.URL)),
		"refused":       adapter.NewOrigin(t.TempDir(), "o", "n", func() string { return originToken }, adapter.WithOriginEndpoint(srv.URL+"/refused")),
		"unresolved":    adapter.NewOrigin(t.TempDir(), "o", "n", func() string { return originToken }, adapter.WithOriginEndpoint(srv.URL)),
	} {
		if _, err := origin.OpenPullRequests(context.Background()); err == nil {
			t.Errorf("%s: no error; that reads as no pull request open", name)
		}
	}
	if calls != 2 {
		t.Errorf("GitHub asked %d times, want 2: no token and no repository send nothing", calls)
	}
}

func TestNoOriginTokenReachesAnErrorOrALog(t *testing.T) {
	var logged bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logged, nil))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"bad credentials: ` + originToken + `"}`))
	}))
	defer srv.Close()

	origin := adapter.NewOrigin(t.TempDir(), "o", "n", func() string { return originToken }, adapter.WithOriginEndpoint(srv.URL))
	_, err := origin.OpenPullRequests(context.Background())
	if err == nil {
		t.Fatal("a 401 was not reported as a failure")
	}
	logger.Error("count failed", "err", err, "origin", origin)

	for what, text := range map[string]string{"the error": err.Error(), "the log": logged.String()} {
		if strings.Contains(text, originToken) {
			t.Errorf("%s carries the token: %s", what, text)
		}
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("the error does not name the status: %v", err)
	}
}
