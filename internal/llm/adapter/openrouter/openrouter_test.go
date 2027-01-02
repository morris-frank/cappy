// Package-internal test file: it asserts what New() builds, including the
// unexported client field, which is the whole of the "never http.DefaultClient"
// convention.
package openrouter

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompleteSendsAnOpenAIShapedChatCompletion(t *testing.T) {
	var got completionRequest
	var auth, contentType string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		contentType = r.Header.Get("Content-Type")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		writeChoice(w, "one line - done")
	}))
	t.Cleanup(server.Close)

	client := New("secret", WithBaseURL(server.URL), WithHTTPClient(server.Client()))
	answer, err := client.Complete(t.Context(), "the format", "the agent's message")
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	if answer != "one line - done" {
		t.Errorf("answer = %q, want the choice's content", answer)
	}
	if auth != "Bearer secret" {
		t.Errorf("Authorization = %q, want a bearer token", auth)
	}
	if contentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", contentType)
	}
	if got.Model != model {
		t.Errorf("model = %q, want the one hardcoded model %q", got.Model, model)
	}
	// What a caller keeps beside an answer is what was sent, not a second copy.
	if client.Model() != got.Model {
		t.Errorf("Model() = %q, want the model the request named, %q", client.Model(), got.Model)
	}
	if len(got.Messages) != 2 {
		t.Fatalf("sent %d messages, want the instruction and the message", len(got.Messages))
	}
	if got.Messages[0].Role != "system" || got.Messages[0].Content != "the format" {
		t.Errorf("first message = %+v, want the instruction as the system message", got.Messages[0])
	}
	if got.Messages[1].Role != "user" || got.Messages[1].Content != "the agent's message" {
		t.Errorf("second message = %+v, want the message as the user message", got.Messages[1])
	}
}

// A pass that judges rather than reshapes asks a larger model, and says so.
func TestWithModelAsksAndNamesThatModel(t *testing.T) {
	var got completionRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		writeChoice(w, "ok")
	}))
	t.Cleanup(server.Close)

	client := New("secret", WithBaseURL(server.URL), WithHTTPClient(server.Client()), WithModel("vendor/larger"))
	if _, err := client.Complete(t.Context(), "i", "m"); err != nil {
		t.Fatal(err)
	}
	if got.Model != "vendor/larger" || client.Model() != "vendor/larger" {
		t.Errorf("sent %q, Model() %q, want vendor/larger for both", got.Model, client.Model())
	}
}

func TestCompleteReportsANonOKStatusWithTheBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"no credits"}}`)
	}))
	t.Cleanup(server.Close)

	_, err := New("key", WithBaseURL(server.URL), WithHTTPClient(server.Client())).Complete(t.Context(), "x", "y")
	if err == nil {
		t.Fatal("Complete() error = nil, want the provider's refusal")
	}
	if !strings.Contains(err.Error(), "no credits") {
		t.Errorf("error = %v, want it to quote the body", err)
	}
}

func TestCompleteReportsAnErrorCarriedByAnOKResponse(t *testing.T) {
	// OpenRouter answers 200 with an error object when the upstream model
	// refuses, so a status check alone would return an empty brief as a
	// success.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"error":{"message":"upstream is down"}}`)
	}))
	t.Cleanup(server.Close)

	_, err := New("key", WithBaseURL(server.URL), WithHTTPClient(server.Client())).Complete(t.Context(), "x", "y")
	if err == nil || !strings.Contains(err.Error(), "upstream is down") {
		t.Errorf("error = %v, want the error the 200 carried", err)
	}
}

func TestCompleteRefusesAResponseWithNoContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	t.Cleanup(server.Close)

	_, err := New("key", WithBaseURL(server.URL), WithHTTPClient(server.Client())).Complete(t.Context(), "x", "y")
	if err == nil {
		t.Error("Complete() error = nil; an answerless response is not an empty answer")
	}
}

func TestNewDoesNotUseTheUnboundedDefaultClient(t *testing.T) {
	// http.DefaultClient has no timeout of any kind: a provider that accepted
	// the connection and then went quiet would hold the work loop's notify step
	// open forever.
	if New("key").httpClient == http.DefaultClient {
		t.Error("New() uses http.DefaultClient; it must carry the httpx policy")
	}
}

func writeChoice(w http.ResponseWriter, content string) {
	_ = json.NewEncoder(w).Encode(completionResponse{
		Choices: []struct {
			Message message `json:"message"`
		}{{Message: message{Role: "assistant", Content: content}}},
	})
}

// measuredDecision is the body the decisions endpoint answered on 2026-09-25,
// copied verbatim with only the question key renamed to the one Decide asks.
const measuredDecision = `{"model":"typesafe/jev-1.13-20260917","answers":{"answer":{"type":"choice","choice":"TASK","probabilities":{"TASK":0.66,"UNSURE":0.13,"DISPATCH":0.21},"confidence":0.48}},"usage":{"input_tokens":355,"output_tokens":42,"cost":0.00001491},"id":"gen-dec-1790294724-EpebFPFnvdfnJIApBxjJ","provider":"TypeSafe"}`

var offered = map[string]string{"DISPATCH": "start it", "TASK": "write it down", "UNSURE": "cannot tell"}

func TestDecideSendsOneChoiceQuestionAndReadsTheMeasuredAnswer(t *testing.T) {
	var got decisionRequest
	var auth, path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		_, _ = io.WriteString(w, measuredDecision)
	}))
	t.Cleanup(server.Close)

	client := New("secret", WithDecisionsURL(server.URL+"/decisions"), WithHTTPClient(server.Client()))
	choice, confidence, err := client.Decide(t.Context(), "which is it?", "rebuild the index", offered)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}

	if choice != "TASK" || confidence != 0.48 {
		t.Errorf("Decide() = %q, %v, want the measured TASK at 0.48", choice, confidence)
	}
	if auth != "Bearer secret" || path != "/decisions" {
		t.Errorf("Authorization = %q at %q, want a bearer token at the decisions endpoint", auth, path)
	}
	if got.Model != decisionModel {
		t.Errorf("model = %q, want %q", got.Model, decisionModel)
	}
	if got.State[decisionState] != "rebuild the index" {
		t.Errorf("state = %v, want the words under %q", got.State, decisionState)
	}
	q := got.Questions[decisionQuestion]
	if len(got.Questions) != 1 || q.Type != "choice" || q.Instructions != "which is it?" || len(q.Criteria) != 3 {
		t.Errorf("questions = %+v, want the one choice question with every offered criterion", got.Questions)
	}
}

func TestDecideRefusesWhatItCannotStandBehind(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       string
	}{
		// The shape the endpoint answered an empty question set with.
		{"a refusal", `{"error":{"message":"At least one question is required","code":400}}`, http.StatusBadRequest, "At least one question"},
		{"an error in a 200", `{"error":{"message":"upstream is down"}}`, http.StatusOK, "upstream is down"},
		{"no answer", `{"answers":{}}`, http.StatusOK, "no decision"},
		{"no confidence", `{"answers":{"answer":{"choice":"TASK"}}}`, http.StatusOK, "no decision"},
		{"a choice nobody offered", `{"answers":{"answer":{"choice":"DELETE","confidence":0.99}}}`, http.StatusOK, "not offered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(server.Close)

			_, _, err := New("key", WithDecisionsURL(server.URL), WithHTTPClient(server.Client())).Decide(t.Context(), "q", "w", offered)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Decide() error = %v, want it to name %q", err, tc.want)
			}
		})
	}
}

func TestDecideIsNeverRetried(t *testing.T) {
	// A decision is paid for; a 503 answered once is one purchase, not three.
	// The default client is the one under test, since it is httpx's policy
	// that must not replay the POST.
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)

	if _, _, err := New("key", WithDecisionsURL(server.URL)).Decide(t.Context(), "q", "w", offered); err == nil {
		t.Fatal("Decide() error = nil, want the 503")
	}
	if hits != 1 {
		t.Errorf("the endpoint was asked %d times, want once", hits)
	}
}
