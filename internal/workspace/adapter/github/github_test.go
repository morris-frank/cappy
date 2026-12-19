package github_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workspace/adapter/github"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

const token = "ghp_mario-test-token-do-not-leak"

// stubGitHub stands in for GitHub's GraphQL endpoint. It records every query
// it was sent and replays a fixed status and body.
func stubGitHub(t *testing.T, status int, body string) (*httptest.Server, *[]string) {
	t.Helper()
	var (
		mu      sync.Mutex
		queries []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if got := r.Header.Get("Authorization"); got != "bearer "+token {
			t.Errorf("Authorization = %q, want the token as a bearer", got)
		}
		var req struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("request body: %v", err)
		}
		mu.Lock()
		queries = append(queries, req.Query)
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &queries
}

func source(srv *httptest.Server, opts ...github.Option) github.Source {
	return github.New(token, append([]github.Option{github.WithEndpoint(srv.URL)}, opts...)...)
}

func remotes(pairs ...string) []domain.Remote {
	out := make([]domain.Remote, 0, len(pairs))
	for _, p := range pairs {
		owner, name, _ := strings.Cut(p, "/")
		out = append(out, domain.Remote{Owner: owner, Name: name})
	}
	return out
}

const oneOpenPR = `{"data":{"r0":{"pullRequests":{"nodes":[
  {"number":218,"title":"Map sample identifiers","url":"https://github.com/Acme/platform/pull/218",
   "state":"OPEN","isDraft":false,"headRefName":"feat/sample-map",
   "updatedAt":"2026-08-13T09:00:00Z","reviewDecision":"APPROVED",
   "commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"SUCCESS"}}}]}}
]}}}}`

func TestPullRequests_MapsOnePullRequest(t *testing.T) {
	srv, _ := stubGitHub(t, http.StatusOK, oneOpenPR)

	got, err := source(srv).
		PullRequests(context.Background(), remotes("acme/platform"))
	if err != nil {
		t.Fatalf("PullRequests: %v", err)
	}

	prs := got["acme/platform"]
	if len(prs) != 1 {
		t.Fatalf("got %d pull requests, want 1 (keys: %v)", len(prs), keys(got))
	}
	pr := prs[0]
	if pr.Number != 218 || pr.HeadRef != "feat/sample-map" {
		t.Errorf("pull request = #%d on %q, want #218 on feat/sample-map", pr.Number, pr.HeadRef)
	}
	if pr.State != domain.PROpen {
		t.Errorf("State = %q, want open", pr.State)
	}
	if pr.Review != domain.ReviewApproved {
		t.Errorf("Review = %q, want approved", pr.Review)
	}
	if pr.Checks != domain.CheckPassing {
		t.Errorf("Checks = %q, want passing", pr.Checks)
	}
}

// GitHub resolves an owner case-insensitively but answers with its own
// capitalisation. Keying on what GitHub echoed rather than what cappy asked
// for would leave "acme" looking up nothing forever.
func TestPullRequests_KeysAreFoldedToLowerCase(t *testing.T) {
	srv, _ := stubGitHub(t, http.StatusOK, oneOpenPR)

	got, err := source(srv).
		PullRequests(context.Background(), remotes("Acme/Platform"))
	if err != nil {
		t.Fatalf("PullRequests: %v", err)
	}
	if _, ok := got["acme/platform"]; !ok {
		t.Errorf("keys = %v, want the folded acme/platform", keys(got))
	}
}

// GitHub answers a batch with one alias it cannot resolve as 200, data for
// the ones it could and an error for the rest. A repository cappy cannot see
// is an ordinary fact about a workspace — it must not cost the operator every
// other repository's data.
func TestPullRequests_PartialBatchKeepsWhatResolved(t *testing.T) {
	body := `{"data":{"r0":{"pullRequests":{"nodes":[
  {"number":7,"title":"t","url":"u","state":"OPEN","isDraft":false,"headRefName":"topic",
   "updatedAt":"2026-08-13T09:00:00Z","reviewDecision":null,"commits":{"nodes":[]}}
]}},"r1":null},"errors":[{"type":"NOT_FOUND","path":["r1"],"message":"nope"}]}`
	srv, _ := stubGitHub(t, http.StatusOK, body)

	got, err := source(srv).
		PullRequests(context.Background(), remotes("ada-example/mario", "ada-example/gone"))
	if err != nil {
		t.Fatalf("PullRequests: %v, want the resolvable half of the batch", err)
	}
	if len(got["ada-example/mario"]) != 1 {
		t.Errorf("resolvable repository contributed %d pull requests, want 1", len(got["ada-example/mario"]))
	}
	if len(got["ada-example/gone"]) != 0 {
		t.Errorf("unresolvable repository contributed %d pull requests, want 0", len(got["ada-example/gone"]))
	}
}

// No token is the source being off, and it asks nothing: the board has to be
// able to say "off" rather than draw every branch as having no pull request.
func TestPullRequests_NoTokenIsUnavailableAndSendsNothing(t *testing.T) {
	srv, queries := stubGitHub(t, http.StatusOK, oneOpenPR)

	_, err := github.New("", github.WithEndpoint(srv.URL)).
		PullRequests(context.Background(), remotes("ada-example/mario"))
	if !errors.Is(err, github.ErrUnavailable) {
		t.Fatalf("PullRequests() error = %v with no token, want ErrUnavailable; nil reads as 'no pull requests exist'", err)
	}
	if len(*queries) != 0 {
		t.Errorf("%d queries sent with no token, want none", len(*queries))
	}
}

// No network: the same unknown, never an empty result.
func TestPullRequests_AnUnreachableEndpointIsUnavailable(t *testing.T) {
	srv, _ := stubGitHub(t, http.StatusOK, oneOpenPR)
	srv.Close()

	_, err := source(srv).PullRequests(context.Background(), remotes("ada-example/mario"))
	if !errors.Is(err, github.ErrUnavailable) {
		t.Fatalf("PullRequests() error = %v with no network, want ErrUnavailable", err)
	}
}

func TestPullRequests_AuthFailureIsUnavailable(t *testing.T) {
	srv, _ := stubGitHub(t, http.StatusUnauthorized, `{"message":"Bad credentials"}`)

	_, err := source(srv).PullRequests(context.Background(), remotes("ada-example/mario"))
	if !errors.Is(err, github.ErrUnavailable) {
		t.Fatalf("PullRequests() error = %v on a 401, want ErrUnavailable", err)
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("the error does not name the status: %v", err)
	}
}

// A query GitHub refused whole — a 200 carrying errors and no data — is not a
// workspace with no pull requests.
func TestPullRequests_ARefusedQueryIsUnavailable(t *testing.T) {
	srv, _ := stubGitHub(t, http.StatusOK, `{"errors":[{"message":"rate limited"}]}`)

	if _, err := source(srv).PullRequests(context.Background(), remotes("o/n")); !errors.Is(err, github.ErrUnavailable) {
		t.Fatalf("PullRequests() error = %v, want ErrUnavailable", err)
	}
}

// The POST is never replayed: httpx retries GET alone, and the adapter's own
// client must be the one a caller handed it rather than http.DefaultClient.
func TestPullRequests_UsesTheClientItIsHandedAndSendsOnePost(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	var used bool
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		used = true
		return http.DefaultTransport.RoundTrip(r)
	})}
	_, err := github.New(token, github.WithEndpoint(srv.URL), github.WithHTTPClient(client)).
		PullRequests(context.Background(), remotes("o/n"))
	if err == nil {
		t.Fatal("a 502 was not reported as a failure")
	}
	if !used {
		t.Error("the adapter did not call through the client it was handed")
	}
	if calls != 1 {
		t.Errorf("GitHub was asked %d times, want 1: a POST is never retried", calls)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A credential that leaks through a failure path is leaked exactly as
// thoroughly as one printed on purpose.
func TestNoTokenReachesAnErrorOrALog(t *testing.T) {
	var logged bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logged, nil))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"bad credentials: ` + token + `"}`))
	}))
	defer srv.Close()

	s := source(srv, github.WithTimeout(time.Second))
	_, err := s.PullRequests(context.Background(), remotes("o/n"))
	if err == nil {
		t.Fatal("a 401 was not reported as a failure")
	}
	logger.Error("read failed", "err", err, "source", s)

	for what, text := range map[string]string{"the error": err.Error(), "the log": logged.String()} {
		if strings.Contains(text, token) {
			t.Errorf("%s carries the token: %s", what, text)
		}
	}
}

func TestPullRequests_NoRemotesAsksNothing(t *testing.T) {
	srv, queries := stubGitHub(t, http.StatusOK, oneOpenPR)

	got, err := source(srv).PullRequests(context.Background(), nil)
	if err != nil {
		t.Fatalf("PullRequests: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("got %d entries, want none", len(got))
	}
	if len(*queries) != 0 {
		t.Error("GitHub was asked about an empty workspace")
	}
}

// Every repository is one document, one request, however many there are:
// the board's refresh replaced a request per pair of repositories.
func TestPullRequests_AsksForEveryRepositoryInOneRequest(t *testing.T) {
	srv, queries := stubGitHub(t, http.StatusOK, `{"data":{}}`)

	_, err := source(srv).PullRequests(context.Background(), remotes(
		"o/a", "o/b", "o/c", "o/d", "o/e", "o/f", "o/g", "o/h", "o/i", "o/j", "o/k", "o/l", "o/m"))
	if err != nil {
		t.Fatalf("PullRequests: %v", err)
	}

	if len(*queries) != 1 {
		t.Fatalf("%d requests sent for 13 repositories, want 1", len(*queries))
	}
	query := (*queries)[0]
	for _, want := range []string{"r0: repository", "r12: repository", `name: "m"`, "states: OPEN", "settled: pullRequests(states: [MERGED, CLOSED]"} {
		if !strings.Contains(query, want) {
			t.Errorf("query does not contain %q; got:\n%s", want, query)
		}
	}
}

// A settled pull request is read beside the open ones, the evidence pruning
// a squash-merged branch rests on, and asked for no checks.
func TestPullRequests_ReadsSettledPullRequestsBesideOpenOnes(t *testing.T) {
	srv, _ := stubGitHub(t, http.StatusOK, `{"data":{"r0":{
  "pullRequests":{"nodes":[{"number":2,"url":"u2","state":"OPEN","headRefName":"b","updatedAt":"2026-10-31T09:00:00Z"}]},
  "settled":{"nodes":[{"number":1,"url":"u1","state":"MERGED","headRefName":"a","updatedAt":"2026-10-30T09:00:00Z"}]}}}}`)

	got, err := source(srv).PullRequests(context.Background(), remotes("o/n"))
	if err != nil {
		t.Fatalf("PullRequests: %v", err)
	}
	prs := got["o/n"]
	if len(prs) != 2 || prs[0].State != domain.PROpen || prs[1].State != domain.PRMerged {
		t.Fatalf("pull requests = %+v, want the open one and the merged one", prs)
	}
	if prs[1].Checks != domain.CheckUnknown {
		t.Errorf("a settled pull request's checks = %v, want unknown: they were never asked", prs[1].Checks)
	}
}

// The one document is stopped short of GitHub's own ten-second limit, and a
// read that runs out fails whole.
func TestPullRequests_StopsShortOfGitHubsLimit(t *testing.T) {
	if github.DefaultTimeout >= 10*time.Second {
		t.Errorf("DefaultTimeout = %v, want under GitHub's 10s", github.DefaultTimeout)
	}
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)

	if _, err := source(srv, github.WithTimeout(50*time.Millisecond)).PullRequests(context.Background(), remotes("o/a", "o/b")); !errors.Is(err, github.ErrUnavailable) {
		t.Errorf("err = %v, want a timed-out read unavailable", err)
	}
}

func TestCheckAndReviewStates(t *testing.T) {
	tests := []struct {
		rollup string
		review string
		checks domain.CheckState
		want   domain.ReviewState
	}{
		{"SUCCESS", "APPROVED", domain.CheckPassing, domain.ReviewApproved},
		{"FAILURE", "CHANGES_REQUESTED", domain.CheckFailing, domain.ReviewChangesRequired},
		{"ERROR", "REVIEW_REQUIRED", domain.CheckFailing, domain.ReviewRequired},
		{"PENDING", "", domain.CheckPending, domain.ReviewNone},
	}

	for _, tt := range tests {
		t.Run(tt.rollup+"/"+tt.review, func(t *testing.T) {
			review := "null"
			if tt.review != "" {
				review = `"` + tt.review + `"`
			}
			body := `{"data":{"r0":{"pullRequests":{"nodes":[
  {"number":1,"title":"t","url":"u","state":"OPEN","isDraft":false,"headRefName":"b",
   "updatedAt":"2026-08-13T09:00:00Z","reviewDecision":` + review + `,
   "commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"` + tt.rollup + `"}}}]}}
]}}}}`
			srv, _ := stubGitHub(t, http.StatusOK, body)

			got, err := source(srv).
				PullRequests(context.Background(), remotes("o/n"))
			if err != nil {
				t.Fatalf("PullRequests: %v", err)
			}
			pr := got["o/n"][0]
			if pr.Checks != tt.checks {
				t.Errorf("Checks = %q, want %q", pr.Checks, tt.checks)
			}
			if pr.Review != tt.want {
				t.Errorf("Review = %q, want %q", pr.Review, tt.want)
			}
		})
	}
}

// A repository with no CI has no rollup at all. Reading that as "pending"
// would leave every such branch waiting forever on checks that never run.
func TestPullRequests_NoCIIsUnknownNotPending(t *testing.T) {
	body := `{"data":{"r0":{"pullRequests":{"nodes":[
  {"number":1,"title":"t","url":"u","state":"OPEN","isDraft":false,"headRefName":"b",
   "updatedAt":"2026-08-13T09:00:00Z","reviewDecision":null,
   "commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}
]}}}}`
	srv, _ := stubGitHub(t, http.StatusOK, body)

	got, err := source(srv).
		PullRequests(context.Background(), remotes("o/n"))
	if err != nil {
		t.Fatalf("PullRequests: %v", err)
	}
	if checks := got["o/n"][0].Checks; checks != domain.CheckUnknown {
		t.Errorf("Checks = %q, want unknown", checks)
	}
}

func keys(m map[string][]domain.PullRequest) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// The board covers remote GitHub as well as this checkout, which needs two
// facts no branch can supply: whose pull request it is, and whether the
// operator's own review is being waited on. Both travel in the one batched
// document — the viewer beside the repositories, the author and the requested
// reviewers beside each pull request.
func TestPullRequests_ReadsTheAuthorAndTheViewersReviewRequest(t *testing.T) {
	body := `{"data":{"r0":{"pullRequests":{"nodes":[
  {"number":31,"title":"mine to review","url":"u","state":"OPEN","isDraft":false,"headRefName":"theirs",
   "updatedAt":"2026-08-13T09:00:00Z","reviewDecision":"REVIEW_REQUIRED",
   "author":{"login":"ada"},
   "reviewRequests":{"nodes":[{"requestedReviewer":{"login":"Ada-Example"}}]},
   "commits":{"nodes":[]}},
  {"number":32,"title":"a team's to review","url":"u","state":"OPEN","isDraft":false,"headRefName":"team",
   "updatedAt":"2026-08-13T09:00:00Z","reviewDecision":"REVIEW_REQUIRED",
   "author":null,
   "reviewRequests":{"nodes":[{"requestedReviewer":{}}]},
   "commits":{"nodes":[]}}
]}},"viewer":{"login":"ada-example"}}}`
	srv, queries := stubGitHub(t, http.StatusOK, body)

	got, err := source(srv).
		PullRequests(context.Background(), remotes("o/n"))
	if err != nil {
		t.Fatalf("PullRequests: %v", err)
	}

	mine, team := got["o/n"][0], got["o/n"][1]
	if mine.Author != "ada" {
		t.Errorf("Author = %q, want ada", mine.Author)
	}
	// GitHub echoes its own capitalisation of a login exactly as it does of an
	// owner, so an exact-match comparison would attribute nothing.
	if !mine.ReviewRequested {
		t.Error("ReviewRequested = false for the viewer's own request; the row would never reach the act band")
	}
	if team.ReviewRequested {
		t.Error("ReviewRequested = true for a request carrying no login; cappy does not know who is in a team")
	}
	if team.Author != "" {
		t.Errorf("Author = %q for a pull request GitHub resolved no author for, want empty", team.Author)
	}

	if query := strings.Join(*queries, "\n"); !strings.Contains(query, "viewer { login }") {
		t.Errorf("the batch asks for no viewer, so no request can be attributed:\n%s", query)
	}
}

// With no viewer in the response there is no login to measure a request
// against. Attributing one anyway would put somebody else's pull request in
// the operator's act band on a guess.
func TestPullRequests_NoViewerAttributesNoReviewRequest(t *testing.T) {
	body := `{"data":{"r0":{"pullRequests":{"nodes":[
  {"number":31,"title":"t","url":"u","state":"OPEN","isDraft":false,"headRefName":"b",
   "updatedAt":"2026-08-13T09:00:00Z","reviewDecision":null,
   "reviewRequests":{"nodes":[{"requestedReviewer":{"login":"somebody"}}]},
   "commits":{"nodes":[]}}
]}}}}`
	srv, _ := stubGitHub(t, http.StatusOK, body)

	got, err := source(srv).
		PullRequests(context.Background(), remotes("o/n"))
	if err != nil {
		t.Fatalf("PullRequests: %v", err)
	}
	if got["o/n"][0].ReviewRequested {
		t.Error("ReviewRequested = true with no viewer in the response")
	}
}

// TestCollect_SkipsMissingNullAndMalformedNodes pins the unpacking alone: a
// repository with no alias, a null one and a malformed one each contribute
// nothing, the others still land, and the viewer reaches every pull request.
func TestCollect_SkipsMissingNullAndMalformedNodes(t *testing.T) {
	const document = `{"data":{
  "r0":{"pullRequests":{"nodes":[{"number":1,"state":"OPEN",
    "reviewRequests":{"nodes":[{"requestedReviewer":{"login":"Operator"}}]}}]},
    "settled":{"nodes":[{"number":2,"state":"MERGED"}]}},
  "r2":null,
  "r3":{"pullRequests":"not a connection"},
  "r4":{"pullRequests":{"nodes":[{"number":5,"state":"OPEN"}]}},
  "viewer":{"login":"operator"}}}`

	got, err := github.Collect(document,
		remotes("Acme/One", "acme/missing", "acme/null", "acme/malformed", "acme/five"))
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	k := keys(got)
	slices.Sort(k)
	if strings.Join(k, ",") != "acme/five,acme/one" {
		t.Fatalf("keys = %v, want only acme/five and acme/one", k)
	}
	one := got["acme/one"]
	if len(one) != 2 || one[0].Number != 1 || one[1].Number != 2 {
		t.Fatalf("acme/one = %+v, want open #1 then settled #2", one)
	}
	if !one[0].ReviewRequested {
		t.Error("the viewer's review request on #1 was not attributed: the viewer did not reach toDomain")
	}
	if one[1].State != domain.PRMerged {
		t.Errorf("#2 state = %v, want merged", one[1].State)
	}
	if five := got["acme/five"]; len(five) != 1 || five[0].ReviewRequested {
		t.Errorf("acme/five = %+v, want #5 with no review request", five)
	}
}
