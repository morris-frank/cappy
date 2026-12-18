package app_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

func subscription(agent, variable, name string) domain.Slot {
	return domain.Slot{
		Agent:      agent,
		Credential: domain.Credential{Name: name, Account: name + "@example.org", Env: []string{variable + "=/home/op/" + name}},
	}
}

func claude(name string) domain.Slot { return subscription("claude", "CLAUDE_CONFIG_DIR", name) }

// frozen is a clock that only moves when a test moves it, so a rest's end is
// something these tests state rather than wait for.
type frozen struct{ at time.Time }

func (f *frozen) now() time.Time { return f.at }

// A session that hit a limit does not get re-run — the agent has already been
// editing a working tree — so what the limit buys is the NEXT launch. This is
// the whole rotation, observed from outside: two launches, two subscriptions,
// because the first one said it was out.
func TestTheNextLaunchUsesTheNextSubscriptionAfterALimit(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 9, 17, 9, 0, 0, 0, time.UTC)}
	starter := &fakeStarter{says: "Claude usage limit reached. Your limit will reset at 3pm.\n"}
	svc := app.Service{
		Starter:     starter,
		Runs:        &fakeRuns{},
		Now:         clock.now,
		Credentials: app.NewCredentials(claude("personal"), claude("business")),
	}
	req := app.SessionRequest{Agent: "claude", Prompt: "fix the bug", WorkDir: "/tmp/wt"}

	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("first Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/personal"}; !slices.Equal(starter.env, want) {
		t.Fatalf("first launch env = %q, want %q — the first subscription is spent first", starter.env, want)
	}

	starter.says = ""
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("second Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/business"}; !slices.Equal(starter.env, want) {
		t.Fatalf("second launch env = %q, want %q — a subscription that reported a limit must not be picked again", starter.env, want)
	}
}

// A run that ended in a limit and a run that ended in a bug are the same record
// unless the record says which subscription paid.
func TestALaunchRecordsTheSubscriptionItRanUnder(t *testing.T) {
	runs := &fakeRuns{}
	svc := app.Service{
		Starter:     &fakeStarter{},
		Runs:        runs,
		Credentials: app.NewCredentials(claude("personal"), claude("business")),
	}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(runs.runs) != 1 {
		t.Fatalf("recorded %d runs, want exactly one — a switch is still one launch", len(runs.runs))
	}
	if runs.runs[0].Credential != "personal" {
		t.Fatalf("credential = %q, want the subscription that actually ran", runs.runs[0].Credential)
	}
}

// The optional codex credential is what every Claude subscription being parked
// drops to. A named model blocks it: a model names one agent's models.
func TestCodexTakesOverOnlyWhenEveryClaudeSubscriptionIsParked(t *testing.T) {
	for _, tc := range []struct {
		name      string
		model     string
		wantAgent string
	}{
		{"with no model named, codex takes the work", "", "codex"},
		{"with a model named, the work stays on claude", "opus", "claude"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			creds := app.NewCredentials(claude("personal"), subscription("codex", "CODEX_HOME", "work"))
			creds.Exhausted(claude("personal"), time.Now())

			starter := &fakeStarter{}
			// claude takes a model flag nowhere in DefaultRegistry, so a model
			// would be refused; the registry here gives it one so the test is
			// about the fallthrough and not about flags.
			registry := domain.Registry{
				"claude": {Name: "claude", ModelFlag: "--model"},
				"codex":  {Name: "codex", Command: []string{"codex", "exec"}},
			}
			svc := app.Service{Starter: starter, Runs: &fakeRuns{}, Registry: registry, Credentials: creds}
			err := svc.Launch(context.Background(), app.SessionRequest{
				Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt", Model: tc.model,
			})
			if err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if starter.argv[0] != tc.wantAgent {
				t.Fatalf("launched %q, want %q", starter.argv[0], tc.wantAgent)
			}
		})
	}
}

// A completion edits nothing and its whole output is the answer, so a failed
// one produced none and asking the next subscription costs a process and
// changes nothing else. This is the half a session deliberately does not get.
func TestACompletionIsAskedAgainOnTheNextSubscription(t *testing.T) {
	runner := &fakeRunner{answers: []runnerAnswer{
		{err: errors.New(`harness: run "llm": exit status 1: API Error: 429 rate_limit_error`)},
		{out: []byte(`{"project":"atlas"}`)},
	}}
	svc := app.Service{
		Runner:      runner,
		Credentials: app.NewCredentials(subscription("llm", "LLM_USER_PATH", "personal"), subscription("llm", "LLM_USER_PATH", "business")),
	}
	out, err := svc.Complete(context.Background(), app.CompletionRequest{Agent: "llm", Prompt: "pick"})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if string(out) != `{"project":"atlas"}` {
		t.Fatalf("answer = %q, want the second subscription's answer", out)
	}
	if runner.calls != 2 {
		t.Fatalf("ran %d times, want 2 — exactly one retry, on the next subscription", runner.calls)
	}
	if want := []string{"LLM_USER_PATH=/home/op/business"}; !slices.Equal(runner.env, want) {
		t.Fatalf("second call env = %q, want %q", runner.env, want)
	}
}

// Retrying a malformed prompt against every subscription is the same failure
// three times over, and it spends three accounts to report it.
func TestACompletionThatFailedForAnyOtherReasonIsNotRetried(t *testing.T) {
	runner := &fakeRunner{err: errors.New(`harness: run "llm": exec: "llm": executable file not found in $PATH`)}
	svc := app.Service{
		Runner:      runner,
		Credentials: app.NewCredentials(subscription("llm", "LLM_USER_PATH", "personal"), subscription("llm", "LLM_USER_PATH", "business")),
	}
	if _, err := svc.Complete(context.Background(), app.CompletionRequest{Agent: "llm", Prompt: "pick"}); err == nil {
		t.Fatal("expected the failure to be returned rather than retried away")
	}
	if runner.calls != 1 {
		t.Fatalf("ran %d times, want 1", runner.calls)
	}
}

// Every rest is inferred from one phrase in one process's output. Refusing to
// work on the strength of that guess is the worse failure of the two, so a
// rotation with nothing left still launches.
func TestAFullyParkedRotationStillLaunches(t *testing.T) {
	creds := app.NewCredentials(claude("personal"))
	creds.Exhausted(claude("personal"), time.Now())

	starter := &fakeStarter{}
	svc := app.Service{Starter: starter, Runs: &fakeRuns{}, Credentials: creds}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/personal"}; !slices.Equal(starter.env, want) {
		t.Fatalf("env = %q, want the parked subscription tried anyway rather than a refusal", starter.env)
	}
}

// Unconfigured is not a degraded mode: it is the ambient login, byte for byte
// what every launch did before a rotation existed.
func TestNoRotationLaunchesUnderTheAmbientEnvironment(t *testing.T) {
	starter := &fakeStarter{}
	svc := app.Service{Starter: starter, Runs: &fakeRuns{}}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if starter.env != nil {
		t.Fatalf("env = %q, want nothing added", starter.env)
	}
}

func TestCredentialsFromEnv(t *testing.T) {
	sep := string(filepath.ListSeparator)
	env := map[string]string{
		app.EnvClaudeCredentials: "/home/op/.claude-personal" + sep + "/home/op/.claude-business",
		app.EnvCodexCredential:   "/home/op/.codex",
	}
	creds := app.CredentialsFromEnv(context.Background(), func(k string) string { return env[k] }, nil, domain.Pins{})

	var got []string
	for _, slot := range creds.Slots() {
		got = append(got, slot.Agent+":"+slot.Credential.Name+":"+slot.Credential.Env[0])
	}
	want := []string{
		"claude:claude-personal:CLAUDE_CONFIG_DIR=/home/op/.claude-personal",
		"claude:claude-business:CLAUDE_CONFIG_DIR=/home/op/.claude-business",
		// Last, because it is the fallback the Claude ones drop to rather than
		// a peer interleaved among them.
		"codex:.codex:CODEX_HOME=/home/op/.codex",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("slots =\n%q\nwant\n%q", got, want)
	}

	if app.CredentialsFromEnv(context.Background(), func(string) string { return "" }, nil, domain.Pins{}) != nil {
		t.Fatal("an unset environment must produce no rotation, not an empty one")
	}
}

// Three directories stating one account are one slot, named after the
// account and launched under the first directory; an excluded one is none.
func TestCredentialsFromEnvCollapseOneAccount(t *testing.T) {
	sep := string(filepath.ListSeparator)
	env := map[string]string{app.EnvClaudeCredentials: "/p/mara" + sep + "/p/fraser" + sep + "/p/team-default"}
	accounts := accountsOf{"/p/mara": "mara@acme.example", "/p/fraser": "fraser@acme.example", "/p/team-default": "mara@acme.example"}
	var got []string
	for _, slot := range app.CredentialsFromEnv(context.Background(), func(k string) string { return env[k] }, accounts, domain.Pins{Exclude: []string{"fraser"}}).Slots() {
		got = append(got, slot.Credential.Name+":"+slot.Credential.Account+":"+slot.Credential.Env[0])
	}
	// fraser is excluded in config.toml, so it is no slot at all.
	want := []string{"mara:mara@acme.example:CLAUDE_CONFIG_DIR=/p/mara"}
	if !slices.Equal(got, want) {
		t.Fatalf("slots = %q, want %q", got, want)
	}
}

// A profile holding a setup-token launches with it beside its directory, so
// claude spends the year-long token and not the login that expires.
func TestAProfilesSetupTokenRidesItsLaunch(t *testing.T) {
	env := map[string]string{app.EnvClaudeCredentials: "/p/mara"}
	accounts := accountsOf{"/p/mara": "mara@acme.example", "token:/p/mara": "sk-ant-oat01-x"}
	slots := app.CredentialsFromEnv(context.Background(), func(k string) string { return env[k] }, accounts, domain.Pins{}).Slots()
	want := []string{"CLAUDE_CONFIG_DIR=/p/mara", domain.ClaudeTokenEnv + "=sk-ant-oat01-x"}
	if len(slots) != 1 || !slices.Equal(slots[0].Credential.Env, want) {
		t.Fatalf("slots = %+v, want env %q", slots, want)
	}
}

type accountsOf map[string]string

func (a accountsOf) Account(_ context.Context, dir string) (string, error) { return a[dir], nil }

func (a accountsOf) Token(_ context.Context, dir string) (secrets.Value, error) {
	return secrets.Value(a["token:"+dir]), nil
}

// A session read off disk knows the directory it ran under and not the name
// the rotation calls it, and a resume asks by name.
func TestASessionsDirectoryNamesTheSubscriptionItRanUnder(t *testing.T) {
	work := domain.Slot{Agent: "claude", Credential: domain.Credential{Name: "work", Env: []string{"CLAUDE_CONFIG_DIR=/a/work"}}}
	own := domain.Slot{Agent: "claude", Credential: domain.Credential{Name: "own", Env: []string{"CLAUDE_CONFIG_DIR=/a/own"}}}
	creds := app.NewCredentials(work, own)

	if name, ok := creds.Holding("claude", "CLAUDE_CONFIG_DIR=/a/own"); !ok || name != "own" {
		t.Errorf("Holding = %q, %v; want own", name, ok)
	}
	if _, ok := creds.Holding("codex", "CLAUDE_CONFIG_DIR=/a/own"); ok {
		t.Error("another agent's subscription answered")
	}
	if _, ok := creds.Holding("claude", "CLAUDE_CONFIG_DIR=/a/gone"); ok {
		t.Error("a directory no longer in the rotation answered")
	}
}
