package app_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/app"
)

func TestAQuestionIsTheLastMarkedBlockInTheOutput(t *testing.T) {
	out := "Looked at the store.\n" +
		"QUESTION: Should I keep the old column?\n1. Drop it\nEND QUESTION\n" +
		"Then again:\n" +
		"QUESTION: Which store should the sessions live in?\n" +
		"It changes the migration.\n" +
		"1. SQLite\n2) the bucket\nEND QUESTION\n"

	q, ok := app.ParseQuestion(out)
	if !ok {
		t.Fatalf("ParseQuestion(%q) found no question", out)
	}
	if q.Text != "Which store should the sessions live in?\nIt changes the migration." {
		t.Errorf("text = %q, want the last block's question", q.Text)
	}
	if !slices.Equal(q.Options, []string{"SQLite", "the bucket"}) {
		t.Errorf("options = %q, want the last block's numbered lines", q.Options)
	}
	if back, ok := app.ParseQuestion(q.String()); !ok || back.Text != q.Text || !slices.Equal(back.Options, q.Options) {
		t.Errorf("String() = %q does not read back as the same question: %+v", q.String(), back)
	}
}

func TestOutputWithNoMarkerOrAnUnclosedOneAsksNothing(t *testing.T) {
	for _, out := range []string{
		"",
		"done: the tests pass",
		"QUESTION: which one?\n1. this\n",  // never closed: the agent was cut off
		"QUESTION:\n1. this\nEND QUESTION", // no question to ask
	} {
		if q, ok := app.ParseQuestion(out); ok {
			t.Errorf("ParseQuestion(%q) = %+v, want no question", out, q)
		}
	}
}

func TestAQuestionWithNoOptionsIsAnsweredInWords(t *testing.T) {
	q, ok := app.ParseQuestion("QUESTION: What should the flag be called?\nEND QUESTION")
	if !ok || q.Text != "What should the flag be called?" || len(q.Options) != 0 {
		t.Fatalf("got %+v, %v; want a question with no options", q, ok)
	}
}

// An access question carries the step the operator runs, and with no options
// of its own is answered Done, which resumes the agent to retry. The words are
// 01a13fbb's, as that agent would now mark them.
func TestAnAccessQuestionCarriesItsStepAndIsAnsweredDone(t *testing.T) {
	out := "fetch failed: reauthentication required.\n" +
		"QUESTION: The application-default credentials need a browser reauthentication.\n" +
		"ACCESS: gcloud auth application-default login\n" +
		"END QUESTION\n"
	q, ok := app.ParseQuestion(out)
	if !ok || q.Text != "The application-default credentials need a browser reauthentication." ||
		q.Access != "gcloud auth application-default login" || !slices.Equal(q.Options, []string{"Done"}) {
		t.Fatalf("ParseQuestion = %+v, %v; want the text, its step and Done", q, ok)
	}
	if back, ok := app.ParseQuestion(q.String()); !ok || back.Text != q.Text || back.Access != q.Access || !slices.Equal(back.Options, q.Options) {
		t.Errorf("String() = %q does not read back as the same question: %+v", q.String(), back)
	}
	if !strings.Contains(app.AskInstruction, "ACCESS:") {
		t.Errorf("a launch that may ask is not told how to ask for access")
	}
}

func TestAFreshPromptQuotesTheQuestionAndTheAnswer(t *testing.T) {
	q := app.Question{Text: "Which store?", Options: []string{"SQLite", "the bucket"}}
	prompt := q.FreshPrompt("the bucket")
	for _, want := range []string{"Which store?", "the bucket", "could not be resumed"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("FreshPrompt = %q, want it to carry %q", prompt, want)
		}
	}
}

func TestALaunchThatMayAskIsToldTheMarker(t *testing.T) {
	starter := &fakeStarter{}
	req := app.SessionRequest{Agent: "claude", Prompt: "fix it", WorkDir: "/tmp/wt", MayAsk: true}
	svc := app.Service{Starter: starter, Runs: &fakeRuns{}, Credentials: app.NewCredentials(claude("personal"))}
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	prompt := starter.prompt
	if !strings.HasPrefix(prompt, "fix it") || !strings.Contains(prompt, "QUESTION:") || !strings.Contains(prompt, "END QUESTION") {
		t.Fatalf("prompt = %q, want the request followed by how to ask", prompt)
	}

	starter = &fakeStarter{}
	svc.Starter = starter
	req.MayAsk = false
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if prompt := starter.prompt; prompt != "fix it" {
		t.Fatalf("prompt = %q, want a launch nobody can answer told nothing", prompt)
	}
}

func TestTheFreshPromptIsSentOnlyWhereTheSessionIsNotReopened(t *testing.T) {
	for _, tc := range []struct {
		name, agent, session, credential, want string
	}{
		{"reopened", "claude", "0199-session", "business", "SQLite"},
		{"no session known", "claude", "", "", "fresh"},
		{"subscription gone", "claude", "0199-session", "retired", "fresh"},
		{"binding cannot resume", "some-future-agent", "0199-session", "", "fresh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			starter := &fakeStarter{}
			req := app.SessionRequest{
				Agent: tc.agent, Prompt: "SQLite", FreshPrompt: "fresh", WorkDir: "/tmp/wt",
				ResumeSession: tc.session, ResumeCredential: tc.credential,
			}
			svc := app.Service{Starter: starter, Runs: &fakeRuns{}, Credentials: app.NewCredentials(claude("business"))}
			if err := svc.Launch(context.Background(), req); err != nil {
				t.Fatalf("Launch: %v", err)
			}
			got := starter.prompt
			if tc.agent != "claude" {
				got = starter.argv[len(starter.argv)-1] // a passthrough binding's prompt is its argument
			}
			if got != tc.want {
				t.Fatalf("prompt = %q, want %q", got, tc.want)
			}
		})
	}
}
