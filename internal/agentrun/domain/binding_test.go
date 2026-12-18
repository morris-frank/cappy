package domain_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// claude's prompt is its stdin, never an argument Linux would refuse past
// 128 KiB, and so never anything a shell could read either.
func TestClaudesPromptIsItsStdinAndNoArgument(t *testing.T) {
	prompt := "rm -rf / ; echo $HOME" + strings.Repeat("x", 200<<10)
	inv, err := domain.DefaultRegistry().Lookup("claude").SessionArgs(prompt, "", domain.Credential{})
	if err != nil {
		t.Fatalf("SessionArgs: %v", err)
	}
	want := []string{"claude", "-p", "--settings", `{"fastMode":false,"env":{"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS":"1","BASH_MAX_TIMEOUT_MS":"3600000"}}`}
	if !slices.Equal(inv.Argv, want) || inv.Input != prompt {
		t.Fatalf("argv = %q, input %d bytes, want %q and the prompt on stdin", inv.Argv, len(inv.Input), want)
	}
}

// A binding that does not read its prompt from stdin keeps it one trailing
// argument, shell metacharacters inside it.
func TestAPassthroughPromptIsOneTrailingArgument(t *testing.T) {
	inv, err := domain.DefaultRegistry().Lookup("some-agent").SessionArgs("rm -rf / ; echo $HOME", "", domain.Credential{})
	if err != nil {
		t.Fatalf("SessionArgs: %v", err)
	}
	if want := []string{"some-agent", "rm -rf / ; echo $HOME"}; !slices.Equal(inv.Argv, want) || inv.Input != "" {
		t.Fatalf("argv = %q, want %q", inv.Argv, want)
	}
}

func TestCodexGetsItsNonInteractiveSubcommand(t *testing.T) {
	inv, err := domain.DefaultRegistry().Lookup("codex").SessionArgs("fix the bug", "", domain.Credential{})
	if err != nil {
		t.Fatalf("SessionArgs: %v", err)
	}
	want := []string{"codex", "exec", "--json", "fix the bug"}
	if !slices.Equal(inv.Argv, want) {
		t.Fatalf("argv = %q, want %q", inv.Argv, want)
	}
}

func TestAnUnregisteredAgentFallsBackToPassthrough(t *testing.T) {
	inv, err := domain.DefaultRegistry().Lookup("some-future-agent").SessionArgs("do it", "", domain.Credential{})
	if err != nil {
		t.Fatalf("SessionArgs: %v", err)
	}
	want := []string{"some-future-agent", "do it"}
	if !slices.Equal(inv.Argv, want) {
		t.Fatalf("argv = %q, want %q — an unknown harness name must keep working", inv.Argv, want)
	}
}

func TestCompletionArgsCarriesSchemaAndModel(t *testing.T) {
	inv, err := domain.DefaultRegistry().Lookup("llm").CompletionArgs("pick one", "gpt-5", "project string", domain.Credential{})
	if err != nil {
		t.Fatalf("CompletionArgs: %v", err)
	}
	want := []string{"llm", "--schema", "project string", "-m", "gpt-5", "pick one"}
	if !slices.Equal(inv.Argv, want) {
		t.Fatalf("argv = %q, want %q", inv.Argv, want)
	}
}

// codex rather than claude, which is a deliberate edit and not a weakening.
// claude was the example here while its binding carried no model flag at all;
// it has one now, because the work loop asks for opus by name and an agent
// launched on whatever the default happens to be is a launch nobody can
// reproduce. The invariant is unchanged and still has a subject.
func TestAModelIsRefusedRatherThanSilentlyDropped(t *testing.T) {
	if _, err := domain.DefaultRegistry().Lookup("codex").SessionArgs("do it", "opus", domain.Credential{}); err == nil {
		t.Fatal("expected an error: codex has no model flag, so honouring the request is impossible and dropping it would be a lie")
	}
}

func TestAToolAllowlistIsRefusedRatherThanSilentlyDropped(t *testing.T) {
	_, err := domain.DefaultRegistry().Lookup("codex").Session(
		domain.SessionInvocation{Prompt: "do it", Tools: "Read,Write"}, domain.Credential{})
	if err == nil {
		t.Fatal("expected an error: an agent with no allowlist flag would run with more than it was asked for, and nothing would say so")
	}
}

func TestClaudeCarriesItsModelAndAllowlistAheadOfThePrompt(t *testing.T) {
	inv, err := domain.DefaultRegistry().Lookup("claude").Session(
		domain.SessionInvocation{Prompt: "fix it", Model: "opus", Tools: "Bash,Read"}, domain.Credential{})
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	want := []string{"claude", "-p", "--settings", `{"fastMode":false,"env":{"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS":"1","BASH_MAX_TIMEOUT_MS":"3600000"}}`, "--allowedTools=Bash,Read", "--model", "opus"}
	if !slices.Equal(inv.Argv, want) || inv.Input != "fix it" {
		t.Fatalf("argv = %q, want %q", inv.Argv, want)
	}
}

// With no flag after it, a variadic --allowedTools took the prompt as a tool.
func TestClaudeKeepsThePromptOutOfTheAllowlistWithNoModel(t *testing.T) {
	inv, err := domain.DefaultRegistry().Lookup("claude").Session(
		domain.SessionInvocation{Prompt: "look", Tools: "Read"}, domain.Credential{})
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if n := len(inv.Argv); inv.Argv[n-1] != "--allowedTools=Read" || inv.Input != "look" {
		t.Fatalf("argv = %q, want the allowlist one argument and the prompt on stdin", inv.Argv)
	}
}

func TestClaudeCarriesAPermissionModeOnlyWhenAsked(t *testing.T) {
	claude := domain.DefaultRegistry().Lookup("claude")
	inv, err := claude.Session(domain.SessionInvocation{Prompt: "merge", Tools: "Bash", PermissionMode: "default"}, domain.Credential{})
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if i := slices.Index(inv.Argv, "--permission-mode"); i < 0 || inv.Argv[i+1] != "default" || inv.Input != "merge" {
		t.Fatalf("argv = %q, want --permission-mode default ahead of the prompt", inv.Argv)
	}
	bare, err := claude.Session(domain.SessionInvocation{Prompt: "merge", Tools: "Bash"}, domain.Credential{})
	if err != nil || slices.Contains(bare.Argv, "--permission-mode") {
		t.Fatalf("argv = %q (%v): a launch that asked for no mode was given one", bare.Argv, err)
	}
}

func TestAPermissionModeTheAgentCannotTakeIsRefused(t *testing.T) {
	if _, err := domain.DefaultRegistry().Lookup("codex").Session(domain.SessionInvocation{Prompt: "x", PermissionMode: "default"}, domain.Credential{}); err == nil {
		t.Fatal("expected a refusal: a mode the agent has no flag for would be silently dropped")
	}
}

func TestSessionAndCompletionAgentsAreNotInterchangeable(t *testing.T) {
	if _, err := domain.DefaultRegistry().Lookup("llm").SessionArgs("do it", "", domain.Credential{}); err == nil {
		t.Fatal("expected an error: a completion agent cannot run a working session")
	}
	if _, err := domain.DefaultRegistry().Lookup("claude").CompletionArgs("do it", "", "", domain.Credential{}); err == nil {
		t.Fatal("expected an error: a session agent cannot answer a one-shot completion")
	}
}

func TestASessionIDReachesClaudeAndIsTheIdItResumesBy(t *testing.T) {
	claude := domain.DefaultRegistry().Lookup("claude")
	inv, err := claude.Session(domain.SessionInvocation{Prompt: "do it", SessionID: "0199-id"}, domain.Credential{})
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if want := []string{"claude", "-p", "--settings", `{"fastMode":false,"env":{"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS":"1","BASH_MAX_TIMEOUT_MS":"3600000"}}`, "--session-id", "0199-id"}; !slices.Equal(inv.Argv, want) || inv.Input != "do it" {
		t.Fatalf("argv = %q, want %q", inv.Argv, want)
	}
	if inv.SessionID != "0199-id" {
		t.Errorf("SessionID = %q, want the id the argv carried", inv.SessionID)
	}
	if got, want := claude.ResumeArgv(inv.SessionID), []string{"claude", "-r", "0199-id"}; !slices.Equal(got, want) {
		t.Errorf("ResumeArgv = %q, want %q", got, want)
	}
}

func TestASessionIDTheAgentCannotCarryIsDroppedAndSaidToBe(t *testing.T) {
	for _, name := range []string{"codex", "some-future-agent"} {
		b := domain.DefaultRegistry().Lookup(name)
		inv, err := b.Session(domain.SessionInvocation{Prompt: "do it", SessionID: "0199-id"}, domain.Credential{})
		if err != nil {
			t.Fatalf("%s: Session: %v — an id changes nothing about the work, so it is never a refusal", name, err)
		}
		if slices.Contains(inv.Argv, "0199-id") || inv.SessionID != "" {
			t.Errorf("%s: argv = %q, SessionID = %q; an id the agent was never handed must not be claimed", name, inv.Argv, inv.SessionID)
		}
	}
	if domain.DefaultRegistry().Lookup("some-future-agent").ResumeArgv("0199-id") != nil {
		t.Error("a session nothing can resume must not offer a resume command")
	}
}

// codex mints its own thread id and reports it on stdout, and reopens one by
// a subcommand rather than a flag, under the CODEX_HOME that holds it.
func TestCodexResumesByItsSubcommandUnderTheSessionsOwnHome(t *testing.T) {
	codex := domain.DefaultRegistry().Lookup("codex")
	home := domain.Credential{Name: "work", Env: []string{"CODEX_HOME=/home/op/work"}}
	inv, err := codex.Session(domain.SessionInvocation{Prompt: "and the docs", Resume: "019a-thread"}, home)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if want := []string{"codex", "exec", "resume", "--json", "019a-thread", "and the docs"}; !slices.Equal(inv.Argv, want) {
		t.Fatalf("argv = %q, want %q", inv.Argv, want)
	}
	if inv.SessionID != "019a-thread" || !slices.Equal(inv.Env, home.Env) {
		t.Errorf("invocation = %+v, want the reopened id under its own CODEX_HOME", inv)
	}
	if got, want := codex.ResumeArgv("019a-thread"), []string{"codex", "resume", "019a-thread"}; !slices.Equal(got, want) {
		t.Errorf("ResumeArgv = %q, want %q", got, want)
	}
}

func TestAThreadIsReadFromItsStartedLineAndTextFromAgentMessages(t *testing.T) {
	if id, ok := domain.ThreadStarted([]byte(`{"type":"thread.started","thread_id":"019a-thread"}`)); !ok || id != "019a-thread" {
		t.Errorf("ThreadStarted = %q, %v", id, ok)
	}
	if _, ok := domain.ThreadStarted([]byte(`{"type":"turn.started"}`)); ok {
		t.Error("a turn is not a thread")
	}
	if text, ok := domain.AgentMessage([]byte(`{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"done"}}`)); !ok || text != "done" {
		t.Errorf("AgentMessage = %q, %v", text, ok)
	}
	if _, ok := domain.AgentMessage([]byte(`{"type":"item.completed","item":{"id":"item_0","type":"reasoning","text":"hmm"}}`)); ok {
		t.Error("reasoning is not what the agent said")
	}
}

// Every claude session pins fast mode off and background tasks off, resumed
// and steered ones too: dropping the first lets an opt-in re-enable fast mode
// for every launch cappy makes, and dropping the second lets a headless
// session background its check and end its turn "waiting", which under `-p`
// ends the session with the work unfinished and the run recorded ok.
func TestEveryClaudeSessionPinsFastModeAndBackgroundTasksOff(t *testing.T) {
	claude := domain.DefaultRegistry().Lookup("claude")
	for name, req := range map[string]domain.SessionInvocation{
		"fresh":   {Prompt: "do it", Model: "opus"},
		"resumed": {Prompt: "do it", Resume: "0199-id"},
		"steered": {Prompt: "do it", SessionID: "0199-id", Steer: true},
	} {
		inv, err := claude.Session(req, domain.Credential{})
		if err != nil {
			t.Fatalf("%s: Session: %v", name, err)
		}
		i := slices.Index(inv.Argv, "--settings")
		if i < 0 || i+1 >= len(inv.Argv) {
			t.Fatalf("%s: argv = %q, want --settings", name, inv.Argv)
		}
		var settings struct {
			FastMode *bool             `json:"fastMode"`
			Env      map[string]string `json:"env"`
		}
		if err := json.Unmarshal([]byte(inv.Argv[i+1]), &settings); err != nil {
			t.Fatalf("%s: --settings %q: %v", name, inv.Argv[i+1], err)
		}
		if settings.FastMode == nil || *settings.FastMode {
			t.Errorf("%s: --settings %q, want fastMode false", name, inv.Argv[i+1])
		}
		if settings.Env["CLAUDE_CODE_DISABLE_BACKGROUND_TASKS"] != "1" {
			t.Errorf("%s: --settings %q, want background tasks disabled", name, inv.Argv[i+1])
		}
		if settings.Env["BASH_MAX_TIMEOUT_MS"] == "" {
			t.Errorf("%s: --settings %q, want a foreground timeout long enough for mise run check", name, inv.Argv[i+1])
		}
	}
}

// A session id is a session only beside the harness that minted it; a binding
// that names no harness — llm, or one config.toml names and this registry
// does not — identifies none, whatever id it was handed.
func TestABindingIdentifiesASessionOnlyUnderItsHarness(t *testing.T) {
	r := domain.DefaultRegistry()
	for agent, want := range map[string]agentlog.Identity{
		"claude":            {Harness: agentlog.HarnessClaudeCode, SessionID: "0199-id"},
		"codex":             {Harness: agentlog.HarnessCodex, SessionID: "0199-id"},
		"llm":               {},
		"some-future-agent": {},
	} {
		if got := r.Lookup(agent).Identity("0199-id"); got != want {
			t.Errorf("%s: Identity = %+v, want %+v", agent, got, want)
		}
	}
	if got := r.Lookup("claude").Identity(""); got != (agentlog.Identity{}) {
		t.Errorf("Identity(\"\") = %+v, want none", got)
	}
}
