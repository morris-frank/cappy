// Package graphql implements internal/linear/app.Issues against Linear's
// GraphQL API.
//
// Why a Linear dependency at all (AGENTS.md rule 7): a saved task is work
// somebody decided to do later, and the place the rest of this company decides
// what happens to such work is Linear. Cappy's task library is the record and
// stays the record; the projection exists so a task dictated into cappy is
// visible to people who do not run cappy. Nothing is added to go.mod for it —
// no SDK, no generated client, one endpoint and three documents over
// net/http — because a vendor SDK here would buy nothing this file does not
// already do in a hundred lines, and would put a module in the graph that
// every binary linking this context then carries.
//
// This is cappy's outbound write path. It is narrow in what it can reach — it
// writes only issues carrying cappy's own marker, and it creates issues in one
// team — and wider in when it happens, since it is not a verb somebody types
// but a consequence of saving a task. What bounds it is that it never deletes,
// never reads Linear back into cappy. The two states it sets are started, when a
// task is claimed or launched, and completed, when that launch's run ended ok;
// what a person moves an issue to afterwards is theirs. TestBinaryLinks
// denies cmd/cappy-corpus this context, so the two write paths live in two artifacts.
package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	linearapp "github.com/morris-frank/cappy/internal/linear/app"
	"github.com/morris-frank/cappy/internal/platform/httpx"
)

const (
	defaultEndpoint = "https://api.linear.app/graphql"

	// snippetLen bounds how much of a raw response an error quotes, in the
	// shape the other vendor adapters here use.
	snippetLen = 500
)

// Client talks to Linear over HTTP.
type Client struct {
	apiKey     string
	teamKey    string
	endpoint   string
	httpClient *http.Client

	// teamID is resolved once from teamKey and kept for the process: an
	// operator knows their team by its key ("ENG"), and Linear's mutations
	// take a UUID. It is a cache and never state — a process that never
	// projects never asks.
	once    sync.Once
	teamID  string
	teamErr error

	// states holds the team's started and completed states, by type, resolved
	// the same way and for the same reason: a claim or a finished run names no
	// state, and Linear's mutations take one.
	statesMu sync.Mutex
	states   map[string]string
}

// The workflow state types a projection moves an issue into.
const (
	stateStarted   = "started"
	stateCompleted = "completed"
)

// Option customizes a Client, in the shape the other vendor adapters here use.
type Option func(*Client)

// WithBaseURL redirects the endpoint. Tests use it to point at an
// httptest.Server; production callers never do.
func WithBaseURL(endpoint string) Option {
	return func(c *Client) { c.endpoint = endpoint }
}

// New builds a Client authenticated with apiKey, creating issues in the team
// named by teamKey. Where either came from is the caller's concern — see
// internal/platform/secrets.
//
// The default client carries the platform's outbound policy, which is what
// matters for a write path: httpx never replays a POST, so a create that timed
// out is not silently made twice.
func New(apiKey, teamKey string, opts ...Option) *Client {
	c := &Client{apiKey: apiKey, teamKey: teamKey, endpoint: defaultEndpoint, httpClient: httpx.New()}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

const findQuery = `query($marker: String!) {
  issues(filter: { description: { contains: $marker } }, first: 2) {
    nodes { id identifier url }
  }
}`

// Find asks for the issues whose description contains marker. `contains` is a
// substring match on a string cappy wrote itself, so the match is exact in the
// sense that matters: nothing else in the workspace carries it.
func (c *Client) Find(ctx context.Context, marker string) (linearapp.Issue, bool, error) {
	var out struct {
		Issues struct{ Nodes []issue } `json:"issues"`
	}
	if err := c.do(ctx, findQuery, map[string]any{"marker": marker}, &out); err != nil {
		return linearapp.Issue{}, false, err
	}
	if len(out.Issues.Nodes) == 0 {
		return linearapp.Issue{}, false, nil
	}
	return out.Issues.Nodes[0].toApp(), true, nil
}

const createMutation = `mutation($input: IssueCreateInput!) {
  issueCreate(input: $input) {
    success
    issue { id identifier url }
  }
}`

// Create opens an issue in the configured team.
func (c *Client) Create(ctx context.Context, title, body string) (linearapp.Issue, error) {
	teamID, err := c.team(ctx)
	if err != nil {
		return linearapp.Issue{}, err
	}
	return c.create(ctx, map[string]any{"teamId": teamID, "title": title, "description": body})
}

// CreateStarted opens an issue in the configured team, already in its started
// state.
func (c *Client) CreateStarted(ctx context.Context, title, body string) (linearapp.Issue, error) {
	return c.createIn(ctx, title, body, stateStarted)
}

// CreateFinished opens an issue in the configured team, already in its
// completed state.
func (c *Client) CreateFinished(ctx context.Context, title, body string) (linearapp.Issue, error) {
	return c.createIn(ctx, title, body, stateCompleted)
}

func (c *Client) createIn(ctx context.Context, title, body, kind string) (linearapp.Issue, error) {
	teamID, stateID, err := c.teamState(ctx, kind)
	if err != nil {
		return linearapp.Issue{}, err
	}
	return c.create(ctx, map[string]any{"teamId": teamID, "title": title, "description": body, "stateId": stateID})
}

func (c *Client) create(ctx context.Context, input map[string]any) (linearapp.Issue, error) {
	return c.mutate(ctx, createMutation, "issueCreate", map[string]any{"input": input})
}

const updateMutation = `mutation($id: String!, $input: IssueUpdateInput!) {
  issueUpdate(id: $id, input: $input) {
    success
    issue { id identifier url }
  }
}`

// Update rewrites an issue's title and description and nothing else. There is
// deliberately no state, assignee or label in the input: cappy projects what
// somebody wrote down, and everything a person decides about the issue
// afterwards is theirs.
func (c *Client) Update(ctx context.Context, id, title, body string) (linearapp.Issue, error) {
	return c.update(ctx, id, map[string]any{"title": title, "description": body})
}

// Start moves an issue to the configured team's started state and changes
// nothing else — the words stay as the save projected them.
func (c *Client) Start(ctx context.Context, id string) (linearapp.Issue, error) {
	return c.move(ctx, id, stateStarted)
}

// Finish moves an issue to the configured team's completed state and changes
// nothing else.
func (c *Client) Finish(ctx context.Context, id string) (linearapp.Issue, error) {
	return c.move(ctx, id, stateCompleted)
}

func (c *Client) move(ctx context.Context, id, kind string) (linearapp.Issue, error) {
	_, stateID, err := c.teamState(ctx, kind)
	if err != nil {
		return linearapp.Issue{}, err
	}
	return c.update(ctx, id, map[string]any{"stateId": stateID})
}

func (c *Client) update(ctx context.Context, id string, input map[string]any) (linearapp.Issue, error) {
	return c.mutate(ctx, updateMutation, "issueUpdate", map[string]any{"id": id, "input": input})
}

// mutate sends one issue mutation and decodes the {success, issue} envelope
// Linear answers it under field, refusing a false success.
func (c *Client) mutate(ctx context.Context, mutation, field string, variables map[string]any) (linearapp.Issue, error) {
	var out map[string]struct {
		Success bool  `json:"success"`
		Issue   issue `json:"issue"`
	}
	if err := c.do(ctx, mutation, variables, &out); err != nil {
		return linearapp.Issue{}, err
	}
	if !out[field].Success {
		return linearapp.Issue{}, fmt.Errorf("linear: %s reported no success", field)
	}
	return out[field].Issue.toApp(), nil
}

// teamState resolves the configured team and its first state of kind.
func (c *Client) teamState(ctx context.Context, kind string) (teamID, stateID string, err error) {
	if teamID, err = c.team(ctx); err != nil {
		return "", "", err
	}
	if stateID, err = c.state(ctx, teamID, kind); err != nil {
		return "", "", err
	}
	return teamID, stateID, nil
}

const teamQuery = `query($key: String!) {
  teams(filter: { key: { eq: $key } }, first: 2) {
    nodes { id key }
  }
}`

func (c *Client) team(ctx context.Context) (string, error) {
	c.once.Do(func() {
		if strings.TrimSpace(c.teamKey) == "" {
			c.teamErr = fmt.Errorf("linear: no team configured to create an issue in")
			return
		}
		var out struct {
			Teams struct {
				Nodes []struct {
					ID string `json:"id"`
				} `json:"nodes"`
			} `json:"teams"`
		}
		if err := c.do(ctx, teamQuery, map[string]any{"key": c.teamKey}, &out); err != nil {
			c.teamErr = err
			return
		}
		if len(out.Teams.Nodes) == 0 {
			c.teamErr = fmt.Errorf("linear: no team with key %q", c.teamKey)
			return
		}
		c.teamID = out.Teams.Nodes[0].ID
	})
	return c.teamID, c.teamErr
}

const stateQuery = `query($team: ID!, $type: String!) {
  workflowStates(filter: { team: { id: { eq: $team } }, type: { eq: $type } }) {
    nodes { id position }
  }
}`

// state resolves the team's first state of one type. A team may have several —
// "In Progress", "In Review" — and the one a projection lands in is the first
// on the board, the lowest position, because that is where that stage begins.
// A failed lookup is not cached, so the next projection asks again.
func (c *Client) state(ctx context.Context, teamID, kind string) (string, error) {
	c.statesMu.Lock()
	defer c.statesMu.Unlock()
	if id, ok := c.states[kind]; ok {
		return id, nil
	}
	var out struct {
		WorkflowStates struct {
			Nodes []struct {
				ID       string  `json:"id"`
				Position float64 `json:"position"`
			} `json:"nodes"`
		} `json:"workflowStates"`
	}
	if err := c.do(ctx, stateQuery, map[string]any{"team": teamID, "type": kind}, &out); err != nil {
		return "", err
	}
	nodes := out.WorkflowStates.Nodes
	if len(nodes) == 0 {
		return "", fmt.Errorf("linear: team %q has no %s state", c.teamKey, kind)
	}
	first := nodes[0]
	for _, n := range nodes[1:] {
		if n.Position < first.Position {
			first = n
		}
	}
	if c.states == nil {
		c.states = map[string]string{}
	}
	c.states[kind] = first.ID
	return first.ID, nil
}

type issue struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier"`
	URL        string `json:"url"`
}

func (i issue) toApp() linearapp.Issue {
	return linearapp.Issue{ID: i.ID, Identifier: i.Identifier, URL: i.URL}
}

type response struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// do sends one GraphQL document and decodes data into out. A GraphQL API
// reports a refusal in the body of an otherwise successful response, so a 200
// carrying errors is a real shape rather than a defensive guess.
func (c *Client) do(ctx context.Context, query string, variables map[string]any, out any) error {
	payload, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return fmt.Errorf("linear: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("linear: build request: %w", err)
	}
	// Linear takes a personal API key raw in Authorization, without a scheme.
	req.Header.Set("Authorization", c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("linear: request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("linear: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("linear: %s: %s", resp.Status, snippet(raw))
	}
	var parsed response
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("linear: decode response: %w", err)
	}
	if len(parsed.Errors) > 0 {
		return fmt.Errorf("linear: %s", parsed.Errors[0].Message)
	}
	if err := json.Unmarshal(parsed.Data, out); err != nil {
		return fmt.Errorf("linear: decode data: %w", err)
	}
	return nil
}

func snippet(raw []byte) string {
	if len(raw) <= snippetLen {
		return string(raw)
	}
	return string(raw[:snippetLen]) + "..."
}
