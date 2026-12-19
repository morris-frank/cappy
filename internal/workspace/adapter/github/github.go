// Package github reports the pull requests attached to a workspace's
// repositories, by asking GitHub's GraphQL API one aliased question for all of
// them.
//
// # Why a token of its own, and not gh
//
// It asked the gh CLI until 2026-09-25, because gh held the credential in the
// keyring. That made a GitHub column a property of whether one binary was on
// PATH and logged in, and a shell-out AGENTS.md had to carry. The call is one
// read-only POST, so it is made on internal/platform/httpx like every other
// outbound adapter, authenticated by a token the composition root resolves —
// read-only is the whole of what it needs. No token is the source being off,
// never an empty workspace, and the token reaches no error or log. The POST
// is never retried. workloop's Origin counts pull requests the same way, so
// cappy runs gh nowhere; the agents' own gh is theirs.
//
// # Why one document
//
// A workspace of forty repositories is forty round trips under the REST API
// and one under GraphQL aliases, one point of the hourly budget however many
// repositories it names. It was small documents asked at once until
// 2026-10-31 (#857), because GitHub resolves aliases one after another, about
// a second each with every pull request's checks and reviews, and a document
// of thirteen took thirteen seconds. Two things now keep one document inside
// GitHub's ten-second limit: only an open pull request is asked for its
// checks, reviews and reviewers, a settled one for what pruning reads; and a
// webhook delivery refreshes its one repository between reads (cmd/cappy-worker's
// github_webhook.go), so this read is the safety net under missed
// deliveries, not the board's only news. DefaultTimeout stops it short of the
// limit, a timed-out read failing whole.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// DefaultEndpoint is GitHub's GraphQL API.
const DefaultEndpoint = "https://api.github.com/graphql"

const (
	// DefaultPullRequests is how many open pull requests, and separately how
	// many settled ones, are read per repository, most recently updated
	// first.
	//
	// Settled ones are read deliberately: a squash-merged branch shares no
	// commit with the default branch, so local containment cannot see that
	// its work has landed. The merged pull request is the only evidence that
	// the leftover local branch is safe to prune.
	DefaultPullRequests = 30

	// reviewRequestsPerPR is how many pending reviewers are read per pull
	// request. A request the operator is not in the first few of is one this
	// board will not show, which is the ordinary cost of a bounded page and
	// far cheaper than a second query per pull request.
	reviewRequestsPerPR = 20

	// DefaultTimeout bounds the one document, under the ten seconds GitHub
	// gives a query before it stops resolving it.
	DefaultTimeout = 9 * time.Second
)

// ErrUnavailable reports that GitHub could not be consulted at all — no
// token, a refused one, or the network is down. It is distinct from a
// repository the query could not resolve, which contributes no pull requests
// and is not an error.
var ErrUnavailable = errors.New("github: unavailable")

// Source reads pull requests from GitHub's GraphQL API.
type Source struct {
	token      string
	endpoint   string
	httpClient *http.Client
	perRepo    int
	timeout    time.Duration
}

// Option configures a Source.
type Option func(*Source)

// WithEndpoint redirects the API to an httptest.Server; cmd/cappy-worker's
// wave_test needs it, so it cannot move to export_test.go.
func WithEndpoint(endpoint string) Option {
	return func(s *Source) { s.endpoint = endpoint }
}

// WithHTTPClient replaces the client the adapter calls with.
func WithHTTPClient(client *http.Client) Option {
	return func(s *Source) { s.httpClient = client }
}

// New builds a Source authenticated with token; an empty one reads nothing
// and answers ErrUnavailable. httpx never replays the POST.
func New(token string, opts ...Option) Source {
	s := Source{
		token:      token,
		endpoint:   DefaultEndpoint,
		httpClient: httpx.New(),
		perRepo:    DefaultPullRequests,
		timeout:    DefaultTimeout,
	}
	for _, opt := range opts {
		opt(&s)
	}
	return s
}

// String names the source and never its token, so a Source logged whole
// leaks nothing.
func (s Source) String() string { return "github.Source{" + s.endpoint + "}" }

// PullRequests returns every read pull request keyed by "owner/name", folded
// to lower case.
//
// The fold is not cosmetic: GitHub resolves an owner case-insensitively but
// echoes back its own capitalisation, so a remote pointing at "acme"
// answers as "Acme" and an exact-match lookup would silently find nothing.
func (s Source) PullRequests(ctx context.Context, remotes []domain.Remote) (map[string][]domain.PullRequest, error) {
	out := map[string][]domain.PullRequest{}
	if len(remotes) == 0 {
		return out, nil
	}
	if s.token == "" {
		return nil, fmt.Errorf("%w: no token", ErrUnavailable)
	}

	if err := s.read(ctx, remotes, out); err != nil {
		// A failed read fails whole: half a board's pull requests presented
		// as the whole is worse than none, because a branch with no pull
		// request and a branch cappy never asked about look identical on the
		// row.
		return nil, err
	}
	return out, nil
}

// read fetches the one document and collects every repository's pull
// requests from it into out.
func (s Source) read(ctx context.Context, remotes []domain.Remote, out map[string][]domain.PullRequest) error {
	response, err := s.fetch(ctx, remotes)
	if err != nil {
		return err
	}
	collect(response, remotes, out)
	return nil
}

// fetch asks GitHub the one document for remotes and returns its decoded
// envelope, or ErrUnavailable when GitHub could not be consulted at all.
func (s Source) fetch(ctx context.Context, remotes []domain.Remote) (documentResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	body, err := json.Marshal(map[string]string{"query": s.query(remotes)})
	if err != nil {
		return documentResponse{}, fmt.Errorf("github: encode query: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return documentResponse{}, fmt.Errorf("github: build request: %w", err)
	}
	req.Header.Set("Authorization", "bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		// A transport error names the URL and never a header, so it carries
		// no token.
		return documentResponse{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		// The status alone: a body is the vendor's, and one may echo the
		// credential back.
		return documentResponse{}, fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	}

	// A document with an alias GitHub could not resolve is still 200, with data
	// for the repositories that resolved and errors for the ones that did not.
	// A repository cappy cannot see is an ordinary fact about a workspace, so
	// only a response with no data at all is a failure.
	var response documentResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&response); err != nil {
		return documentResponse{}, fmt.Errorf("github: parse response: %w", err)
	}
	if len(response.Data) == 0 && len(response.Errors) > 0 {
		return documentResponse{}, fmt.Errorf("%w: the query was refused", ErrUnavailable)
	}
	return response, nil
}

// collect appends each resolved repository's open and settled pull requests
// to out under its lower-cased "owner/name".
func collect(response documentResponse, remotes []domain.Remote, out map[string][]domain.PullRequest) {
	// The viewer travels in the same document as the repositories, so who
	// cappy is authenticated as costs no second round trip — and the answer is
	// the token's own, which is the only login a review request can be
	// measured against.
	viewer := response.viewer()

	for i, remote := range remotes {
		var node repositoryNode
		raw, ok := response.Data[alias(i)]
		if !ok || len(raw) == 0 || string(raw) == "null" {
			continue
		}
		if err := json.Unmarshal(raw, &node); err != nil {
			// One malformed repository is the same kind of fact as one cappy
			// cannot see: it contributes nothing and costs the rest nothing.
			continue
		}
		key := strings.ToLower(remote.Owner + "/" + remote.Name)
		for _, pr := range append(node.PullRequests.Nodes, node.Settled.Nodes...) {
			out[key] = append(out[key], pr.toDomain(viewer))
		}
	}
}

// query builds one GraphQL document aliasing every repository asked about.
// The open pull requests keep the field name pullRequests, so a response
// shaped before settled ones were asked apart still reads.
func (s Source) query(remotes []domain.Remote) string {
	var b strings.Builder
	b.WriteString("query {\n")
	for i, remote := range remotes {
		fmt.Fprintf(&b, "  %s: repository(owner: %s, name: %s) {\n",
			alias(i), strconv.Quote(remote.Owner), strconv.Quote(remote.Name))
		fmt.Fprintf(&b, `    pullRequests(states: OPEN, first: %d, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes {
        number title url state isDraft headRefName updatedAt reviewDecision
        author { login }
        reviewRequests(first: %d) { nodes { requestedReviewer { ... on User { login } } } }
        commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
      }
    }
    settled: pullRequests(states: [MERGED, CLOSED], first: %d, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes { number title url state isDraft headRefName updatedAt author { login } }
    }
  }
`, s.perRepo, reviewRequestsPerPR, s.perRepo)
	}
	// The viewer is asked for once per document rather than per repository: a
	// review request only means something measured against the login the token
	// belongs to, and nothing else in cappy knows what that is.
	b.WriteString("  viewer { login }\n")
	b.WriteString("}\n")
	return b.String()
}

func alias(i int) string { return "r" + strconv.Itoa(i) }

// documentResponse is the subset of the GraphQL envelope cappy reads. The errors
// are only counted: a per-alias error means that repository contributes
// nothing, which the missing data node already says.
type documentResponse struct {
	Data   map[string]json.RawMessage `json:"data"`
	Errors []json.RawMessage          `json:"errors"`
}

// viewer is the login the token authenticates as, or "" when the document
// carried none. An unknown viewer means no review request is attributed to the
// operator — a board that guessed would put somebody else's review in the
// operator's "act" band.
func (r documentResponse) viewer() string {
	raw, ok := r.Data["viewer"]
	if !ok {
		return ""
	}
	var node struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(raw, &node); err != nil {
		return ""
	}
	return node.Login
}

type repositoryNode struct {
	PullRequests struct {
		Nodes []pullRequestNode `json:"nodes"`
	} `json:"pullRequests"`
	Settled struct {
		Nodes []pullRequestNode `json:"nodes"`
	} `json:"settled"`
}

type pullRequestNode struct {
	Number         int       `json:"number"`
	Title          string    `json:"title"`
	URL            string    `json:"url"`
	State          string    `json:"state"`
	IsDraft        bool      `json:"isDraft"`
	HeadRefName    string    `json:"headRefName"`
	UpdatedAt      time.Time `json:"updatedAt"`
	ReviewDecision string    `json:"reviewDecision"`
	Author         *struct {
		Login string `json:"login"`
	} `json:"author"`
	ReviewRequests struct {
		Nodes []struct {
			RequestedReviewer *struct {
				Login string `json:"login"`
			} `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State string `json:"state"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

func (n pullRequestNode) toDomain(viewer string) domain.PullRequest {
	return domain.PullRequest{
		Author:          n.author(),
		ReviewRequested: n.reviewRequestedBy(viewer),
		Number:          n.Number,
		Title:           n.Title,
		URL:             n.URL,
		HeadRef:         n.HeadRefName,
		State:           prState(n.State),
		Draft:           n.IsDraft,
		Review:          reviewState(n.ReviewDecision),
		Checks:          n.checkState(),
		UpdatedAt:       n.UpdatedAt,
	}
}

func (n pullRequestNode) author() string {
	if n.Author == nil {
		return ""
	}
	return n.Author.Login
}

// reviewRequestedBy reports whether viewer's own review is requested.
//
// A team request has no login on its requestedReviewer — the selection asks
// only for a User — so it reads as no request here. That is deliberate: cappy
// does not know who is in a team, and a board that assumed the operator was
// would rank somebody else's pull request as their move.
func (n pullRequestNode) reviewRequestedBy(viewer string) bool {
	if viewer == "" {
		return false
	}
	for _, request := range n.ReviewRequests.Nodes {
		if request.RequestedReviewer == nil {
			continue
		}
		if strings.EqualFold(request.RequestedReviewer.Login, viewer) {
			return true
		}
	}
	return false
}

func prState(state string) domain.PRState {
	switch state {
	case "OPEN":
		return domain.PROpen
	case "MERGED":
		return domain.PRMerged
	default:
		return domain.PRClosed
	}
}

func reviewState(decision string) domain.ReviewState {
	switch decision {
	case "APPROVED":
		return domain.ReviewApproved
	case "CHANGES_REQUESTED":
		return domain.ReviewChangesRequired
	case "REVIEW_REQUIRED":
		return domain.ReviewRequired
	default:
		// Null is the common case on a repository with no review rules. It
		// means "nobody has decided", not "approved".
		return domain.ReviewNone
	}
}

// checkState folds the head commit's rollup. A repository with no CI has no
// rollup at all, which is CheckUnknown — distinct from pending, and the reason
// a branch in a repository without CI never waits on checks that will never
// run.
func (n pullRequestNode) checkState() domain.CheckState {
	if len(n.Commits.Nodes) == 0 {
		return domain.CheckUnknown
	}
	rollup := n.Commits.Nodes[0].Commit.StatusCheckRollup
	if rollup == nil {
		return domain.CheckUnknown
	}
	switch rollup.State {
	case "SUCCESS":
		return domain.CheckPassing
	case "FAILURE", "ERROR":
		return domain.CheckFailing
	case "PENDING", "EXPECTED":
		return domain.CheckPending
	default:
		return domain.CheckUnknown
	}
}
