package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// GitHubWebhookPath is the one route on this listener no identifier answers.
//
// Every other request is identified before any route, because each acts with
// cappy-worker's credentials. GitHub can carry neither an IAP assertion nor an
// Entra bearer, so this route is public by the operator's 2026-10-31
// decision, and it is safe to be because it acts on nothing a caller names:
// a delivery is believed only once its X-Hub-Signature-256 verifies against
// the webhook's shared secret, and a verified one only marks its one
// repository's pull-request reading stale. It reads, writes and answers no
// corpus, task or board data; a forged delivery that somehow verified could
// do no more than make the worker ask GitHub about a repository it already
// reads. Rejected: a GitHub App's own webhook, which is the same HMAC with a
// second App's lifecycle to keep, and polling alone, a minute behind every
// review.
const GitHubWebhookPath = "/github/webhook"

// maxDelivery bounds a delivery's body: GitHub caps a payload at 25 MB.
const maxDelivery = 25 << 20

// webhookEvents is every event a delivery may mark a repository stale for:
// each changes what the board draws of a pull request — its state, its
// review, or its head commit's checks.
var webhookEvents = map[string]bool{
	"pull_request": true, "pull_request_review": true, "check_suite": true, "check_run": true, "status": true,
}

// PullRequestsStale is the board's pull-request reading as the webhook
// moves it: one repository, "owner/name", read again behind the reading
// held, false where the reading holds no such repository.
type PullRequestsStale interface {
	MarkStale(ctx context.Context, repo string) bool
}

// GitHubWebhook answers GitHubWebhookPath.
type GitHubWebhook struct {
	secret []byte
	stale  PullRequestsStale
	logger *slog.Logger
}

// NewGitHubWebhook verifies every delivery against secret, which, empty,
// refuses each one: no secret is no webhook, never an unsigned one.
func NewGitHubWebhook(secret string, stale PullRequestsStale, logger *slog.Logger) *GitHubWebhook {
	if logger == nil {
		logger = slog.Default()
	}
	return &GitHubWebhook{secret: []byte(strings.TrimSpace(secret)), stale: stale, logger: logger}
}

// ServeHTTP refuses before reading anything but the body it verifies: an
// unset secret is 503, a missing or wrong signature 401, and neither names
// why beyond that. A verified delivery of an event the board does not draw
// is 204, and of one it does 202, its repository marked.
func (h *GitHubWebhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	event := r.Header.Get("X-GitHub-Event")
	status, repo := h.deliver(w, r, event)
	h.logger.InfoContext(r.Context(), "api surface: github webhook",
		"event", event, "delivery", r.Header.Get("X-GitHub-Delivery"), "repository", repo,
		"status", status, "ms", time.Since(started).Milliseconds())
}

func (h *GitHubWebhook) deliver(w http.ResponseWriter, r *http.Request, event string) (int, string) {
	if len(h.secret) == 0 {
		return writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no webhook secret is configured"}), ""
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxDelivery))
	if err != nil || !h.signed(body, r.Header.Get("X-Hub-Signature-256")) {
		return writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unverified"}), ""
	}
	if !webhookEvents[event] {
		w.WriteHeader(http.StatusNoContent)
		return http.StatusNoContent, ""
	}
	var payload struct {
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Repository.FullName == "" {
		return writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a delivery names no repository"}), ""
	}
	repo := payload.Repository.FullName
	if !h.stale.MarkStale(r.Context(), repo) {
		w.WriteHeader(http.StatusNoContent)
		return http.StatusNoContent, repo
	}
	w.WriteHeader(http.StatusAccepted)
	return http.StatusAccepted, repo
}

// signed reports whether header is body's HMAC-SHA256 under the secret, as
// GitHub sends it ("sha256=" and lower-case hex), compared in constant time.
func (h *GitHubWebhook) signed(body []byte, header string) bool {
	hexSum, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(hexSum)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, h.secret)
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}
