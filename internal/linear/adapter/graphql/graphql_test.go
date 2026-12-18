package graphql_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/linear/adapter/graphql"
)

type request struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

// fakeLinear answers each document by what it asks for, and records every
// request so a test can assert what was sent rather than only what came back.
func fakeLinear(t *testing.T, seen *[]request, answers map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		var req request
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Errorf("decode body: %v", err)
			return
		}
		*seen = append(*seen, req)
		for marker, body := range answers {
			if strings.Contains(req.Query, marker) {
				_, _ = io.WriteString(w, body)
				return
			}
		}
		t.Errorf("unexpected document: %s", req.Query)
	}))
}

func TestFindAsksForTheMarkerAndNothingElse(t *testing.T) {
	var seen []request
	srv := fakeLinear(t, &seen, map[string]string{
		"issues(": `{"data":{"issues":{"nodes":[{"id":"abc","identifier":"ENG-1","url":"https://linear.app/x/ENG-1"}]}}}`,
	})
	defer srv.Close()

	issue, found, err := graphql.New("key", "ENG", graphql.WithBaseURL(srv.URL)).Find(context.Background(), "mario-task: a-slug")
	if err != nil || !found {
		t.Fatalf("Find: %v, found=%v", err, found)
	}
	if issue.ID != "abc" || issue.Identifier != "ENG-1" {
		t.Fatalf("issue = %+v", issue)
	}
	if got := seen[0].Variables["marker"]; got != "mario-task: a-slug" {
		t.Fatalf("marker sent = %v", got)
	}
}

func TestNothingCarryingTheMarkerIsNotAFailure(t *testing.T) {
	var seen []request
	srv := fakeLinear(t, &seen, map[string]string{"issues(": `{"data":{"issues":{"nodes":[]}}}`})
	defer srv.Close()

	_, found, err := graphql.New("key", "ENG", graphql.WithBaseURL(srv.URL)).Find(context.Background(), "mario-task: a-slug")
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if found {
		t.Fatal("an empty result reported as found")
	}
}

func TestCreateResolvesTheTeamKeyOnceAndSendsItsID(t *testing.T) {
	var seen []request
	srv := fakeLinear(t, &seen, map[string]string{
		"teams(":      `{"data":{"teams":{"nodes":[{"id":"team-uuid","key":"ENG"}]}}}`,
		"issueCreate": `{"data":{"issueCreate":{"success":true,"issue":{"id":"new","identifier":"ENG-2","url":"u"}}}}`,
	})
	defer srv.Close()

	client := graphql.New("key", "ENG", graphql.WithBaseURL(srv.URL))
	for range 2 {
		if _, err := client.Create(context.Background(), "a title", "a body"); err != nil {
			t.Fatalf("Create: %v", err)
		}
	}
	teamLookups := 0
	for _, req := range seen {
		if strings.Contains(req.Query, "teams(") {
			teamLookups++
		}
	}
	if teamLookups != 1 {
		t.Fatalf("the team was looked up %d times", teamLookups)
	}
	input, _ := seen[1].Variables["input"].(map[string]any)
	if input["teamId"] != "team-uuid" {
		t.Fatalf("input = %v", input)
	}
}

// An update rewrites the words and touches nothing a person decided.
func TestUpdateSendsTheTitleAndBodyAndNoState(t *testing.T) {
	var seen []request
	srv := fakeLinear(t, &seen, map[string]string{
		"issueUpdate": `{"data":{"issueUpdate":{"success":true,"issue":{"id":"abc","identifier":"ENG-1","url":"u"}}}}`,
	})
	defer srv.Close()

	if _, err := graphql.New("key", "ENG", graphql.WithBaseURL(srv.URL)).Update(context.Background(), "abc", "a title", "a body"); err != nil {
		t.Fatalf("Update: %v", err)
	}
	input, _ := seen[0].Variables["input"].(map[string]any)
	if len(input) != 2 || input["title"] != "a title" || input["description"] != "a body" {
		t.Fatalf("input = %v", input)
	}
}

// A GraphQL API reports a refusal inside a 200, so a body carrying errors is
// an error here or every failed projection reads as a successful one.
func TestARefusalInsideATwoHundredIsAFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"errors":[{"message":"Authentication required"}]}`)
	}))
	defer srv.Close()

	_, _, err := graphql.New("key", "ENG", graphql.WithBaseURL(srv.URL)).Find(context.Background(), "m")
	if err == nil || !strings.Contains(err.Error(), "Authentication required") {
		t.Fatalf("err = %v", err)
	}
}

func TestTheKeyTravelsInTheAuthorizationHeaderWithNoScheme(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"data":{"issues":{"nodes":[]}}}`)
	}))
	defer srv.Close()

	if _, _, err := graphql.New("a-key", "ENG", graphql.WithBaseURL(srv.URL)).Find(context.Background(), "m"); err != nil {
		t.Fatalf("Find: %v", err)
	}
	if auth != "a-key" {
		t.Fatalf("Authorization = %q", auth)
	}
}

// A claim moves the issue to the team's first started state and sends no words:
// the words were projected when the task was saved.
func TestStartSendsTheFirstStartedStateAndNothingElse(t *testing.T) {
	var seen []request
	srv := fakeLinear(t, &seen, map[string]string{
		"teams(":          `{"data":{"teams":{"nodes":[{"id":"team-uuid","key":"ENG"}]}}}`,
		"workflowStates(": `{"data":{"workflowStates":{"nodes":[{"id":"in-review","position":3},{"id":"in-progress","position":1}]}}}`,
		"issueUpdate":     `{"data":{"issueUpdate":{"success":true,"issue":{"id":"abc","identifier":"ENG-1","url":"u"}}}}`,
	})
	defer srv.Close()

	if _, err := graphql.New("key", "ENG", graphql.WithBaseURL(srv.URL)).Start(context.Background(), "abc"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := seen[1].Variables["team"]; got != "team-uuid" {
		t.Fatalf("started state asked of team %v", got)
	}
	if got := seen[1].Variables["type"]; got != "started" {
		t.Fatalf("state type = %v", got)
	}
	input, _ := seen[2].Variables["input"].(map[string]any)
	if len(input) != 1 || input["stateId"] != "in-progress" {
		t.Fatalf("input = %v", input)
	}
}

func TestCreateStartedOpensTheIssueInTheStartedState(t *testing.T) {
	var seen []request
	srv := fakeLinear(t, &seen, map[string]string{
		"teams(":          `{"data":{"teams":{"nodes":[{"id":"team-uuid","key":"ENG"}]}}}`,
		"workflowStates(": `{"data":{"workflowStates":{"nodes":[{"id":"in-progress","position":1}]}}}`,
		"issueCreate":     `{"data":{"issueCreate":{"success":true,"issue":{"id":"new","identifier":"ENG-2","url":"u"}}}}`,
	})
	defer srv.Close()

	if _, err := graphql.New("key", "ENG", graphql.WithBaseURL(srv.URL)).CreateStarted(context.Background(), "a title", "a body"); err != nil {
		t.Fatalf("CreateStarted: %v", err)
	}
	input, _ := seen[2].Variables["input"].(map[string]any)
	if input["teamId"] != "team-uuid" || input["stateId"] != "in-progress" || input["description"] != "a body" {
		t.Fatalf("input = %v", input)
	}
}

func TestATeamWithNoStartedStateIsAFailureAndMovesNothing(t *testing.T) {
	var seen []request
	srv := fakeLinear(t, &seen, map[string]string{
		"teams(":          `{"data":{"teams":{"nodes":[{"id":"team-uuid","key":"ENG"}]}}}`,
		"workflowStates(": `{"data":{"workflowStates":{"nodes":[]}}}`,
	})
	defer srv.Close()

	if _, err := graphql.New("key", "ENG", graphql.WithBaseURL(srv.URL)).Start(context.Background(), "abc"); err == nil {
		t.Fatal("expected an error")
	}
	for _, req := range seen {
		if strings.Contains(req.Query, "issueUpdate") {
			t.Fatal("an issue was updated with no state to move it to")
		}
	}
}

// A finished run moves the issue to the team's first completed state and sends
// no words, for Start's reason.
func TestFinishSendsTheFirstCompletedStateAndNothingElse(t *testing.T) {
	var seen []request
	srv := fakeLinear(t, &seen, map[string]string{
		"teams(":          `{"data":{"teams":{"nodes":[{"id":"team-uuid","key":"ENG"}]}}}`,
		"workflowStates(": `{"data":{"workflowStates":{"nodes":[{"id":"shipped","position":4},{"id":"done","position":2}]}}}`,
		"issueUpdate":     `{"data":{"issueUpdate":{"success":true,"issue":{"id":"abc","identifier":"ENG-1","url":"u"}}}}`,
	})
	defer srv.Close()

	if _, err := graphql.New("key", "ENG", graphql.WithBaseURL(srv.URL)).Finish(context.Background(), "abc"); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if got := seen[1].Variables["type"]; got != "completed" {
		t.Fatalf("state type = %v", got)
	}
	input, _ := seen[2].Variables["input"].(map[string]any)
	if len(input) != 1 || input["stateId"] != "done" {
		t.Fatalf("input = %v", input)
	}
}

// One client asked for both states asks for each by its own type, rather than
// answering a finish with the started state it resolved first.
func TestStartedAndCompletedAreResolvedSeparately(t *testing.T) {
	var seen []request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &req)
		seen = append(seen, req)
		switch {
		case strings.Contains(req.Query, "teams("):
			_, _ = io.WriteString(w, `{"data":{"teams":{"nodes":[{"id":"team-uuid","key":"ENG"}]}}}`)
		case strings.Contains(req.Query, "workflowStates("):
			_, _ = io.WriteString(w, `{"data":{"workflowStates":{"nodes":[{"id":"state-`+req.Variables["type"].(string)+`","position":1}]}}}`)
		default:
			_, _ = io.WriteString(w, `{"data":{"issueUpdate":{"success":true,"issue":{"id":"abc"}}}}`)
		}
	}))
	defer srv.Close()

	client := graphql.New("key", "ENG", graphql.WithBaseURL(srv.URL))
	if _, err := client.Start(context.Background(), "abc"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := client.Finish(context.Background(), "abc"); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	var states []any
	for _, req := range seen {
		if strings.Contains(req.Query, "issueUpdate") {
			input, _ := req.Variables["input"].(map[string]any)
			states = append(states, input["stateId"])
		}
	}
	if len(states) != 2 || states[0] != "state-started" || states[1] != "state-completed" {
		t.Fatalf("states sent = %v", states)
	}
}
