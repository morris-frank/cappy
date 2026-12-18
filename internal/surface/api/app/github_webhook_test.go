package app_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/surface/api/app"
)

const webhookSecret = "a-webhook-secret"

// staleMarks records every repository marked stale, holding only known.
type staleMarks struct {
	known  map[string]bool
	marked []string
}

func (s *staleMarks) MarkStale(_ context.Context, repo string) bool {
	if !s.known[strings.ToLower(repo)] {
		return false
	}
	s.marked = append(s.marked, repo)
	return true
}

// webhookServer is the endpoint with its webhook bound, behind an identifier
// refusing everybody, so a delivery that arrives anywhere arrived around it.
func webhookServer(t *testing.T, secret string, stale *staleMarks) http.Handler {
	t.Helper()
	p := ports(&fake{})
	p.GitHub = app.NewGitHubWebhook(secret, stale, slog.New(slog.DiscardHandler))
	endpoint, err := app.New(console.Default(), p, refuseAll{}, operatorRoster(t), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return endpoint.Handler()
}

func signature(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func deliver(h http.Handler, event, sig, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "http://worker"+app.GitHubWebhookPath, strings.NewReader(body))
	req.Header.Set("X-GitHub-Event", event)
	if sig != "" {
		req.Header.Set("X-Hub-Signature-256", sig)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const prDelivery = `{"action":"synchronize","repository":{"full_name":"morris-frank/cappy"}}`

// The route is public, so its signature is the whole of its protection: no
// signature, a wrong one, one under another secret, and any at all with no
// secret configured are each refused before anything is marked.
func TestAWebhookDeliveryNotSignedWithTheSecretChangesNothing(t *testing.T) {
	for _, tc := range []struct {
		name, secret, sig string
		want              int
	}{
		{"unsigned", webhookSecret, "", http.StatusUnauthorized},
		{"not hex", webhookSecret, "sha256=zz", http.StatusUnauthorized},
		{"sha1", webhookSecret, "sha1=" + strings.TrimPrefix(signature(webhookSecret, prDelivery), "sha256="), http.StatusUnauthorized},
		{"another secret", webhookSecret, signature("another", prDelivery), http.StatusUnauthorized},
		{"another body", webhookSecret, signature(webhookSecret, prDelivery+" "), http.StatusUnauthorized},
		{"no secret configured", "", signature("", prDelivery), http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stale := &staleMarks{known: map[string]bool{"morris-frank/cappy": true}}
			rec := deliver(webhookServer(t, tc.secret, stale), "pull_request", tc.sig, prDelivery)
			if rec.Code != tc.want {
				t.Errorf("status = %d, want %d", rec.Code, tc.want)
			}
			if len(stale.marked) != 0 {
				t.Errorf("marked %v from a delivery nobody verified", stale.marked)
			}
		})
	}
}

// A verified delivery of each event the board draws marks exactly its own
// repository, around an identifier that refuses everybody else; one the
// board does not draw, or a repository it does not hold, marks nothing.
func TestAVerifiedWebhookDeliveryMarksExactlyItsRepositoryStale(t *testing.T) {
	for _, event := range []string{"pull_request", "pull_request_review", "check_suite", "check_run", "status"} {
		stale := &staleMarks{known: map[string]bool{"morris-frank/cappy": true, "acme/platform": true}}
		rec := deliver(webhookServer(t, webhookSecret, stale), event, signature(webhookSecret, prDelivery), prDelivery)
		if rec.Code != http.StatusAccepted || len(stale.marked) != 1 || stale.marked[0] != "morris-frank/cappy" {
			t.Errorf("%s: status %d, marked %v; want 202 and morris-frank/cappy alone", event, rec.Code, stale.marked)
		}
	}

	stale := &staleMarks{known: map[string]bool{"morris-frank/cappy": true}}
	h := webhookServer(t, webhookSecret, stale)
	if rec := deliver(h, "push", signature(webhookSecret, prDelivery), prDelivery); rec.Code != http.StatusNoContent {
		t.Errorf("push = %d, want 204", rec.Code)
	}
	elsewhere := `{"repository":{"full_name":"someone/else"}}`
	if rec := deliver(h, "pull_request", signature(webhookSecret, elsewhere), elsewhere); rec.Code != http.StatusNoContent {
		t.Errorf("a repository the board does not hold = %d, want 204", rec.Code)
	}
	if len(stale.marked) != 0 {
		t.Errorf("marked %v, want nothing", stale.marked)
	}
}

// The webhook opens its one route and no other: every row is identified as
// before, even a signed request to one.
func TestTheWebhookOpensNoOtherRoute(t *testing.T) {
	h := webhookServer(t, webhookSecret, &staleMarks{})
	for _, path := range []string{"/v1/tasks", "/", app.GitHubWebhookPath} {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "http://worker"+path, nil)
		req.Header.Set("X-Hub-Signature-256", signature(webhookSecret, ""))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s = %d, want 401", path, rec.Code)
		}
	}
}
