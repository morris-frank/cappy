package domain_test

import (
	"slices"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func claudeSlot(name string) domain.Slot {
	return domain.Slot{Agent: "claude", Credential: domain.Credential{Name: name, Env: []string{"CLAUDE_CONFIG_DIR=/x/" + name}}}
}

var codexSlot = domain.Slot{Agent: "codex", Credential: domain.Credential{Name: "work", Env: []string{"CODEX_HOME=/x/codex"}}}

func names(slots []domain.Slot) []string {
	out := make([]string, 0, len(slots))
	for _, s := range slots {
		out = append(out, s.Credential.Name)
	}
	return out
}

func TestAvailableFollowsTheOrderItWasGivenAndSkipsWhatIsResting(t *testing.T) {
	now := time.Now()
	r := domain.NewRotation(claudeSlot("one"), claudeSlot("two"), claudeSlot("three"))

	if got, want := names(r.Available("claude", now)), []string{"one", "two", "three"}; !slices.Equal(got, want) {
		t.Fatalf("available = %q, want %q — the first configured subscription is the one spent first", got, want)
	}

	r = r.Rest(claudeSlot("one"), now.Add(time.Hour))
	if got, want := names(r.Available("claude", now)), []string{"two", "three"}; !slices.Equal(got, want) {
		t.Fatalf("available = %q, want %q — a subscription that said it was out must not be picked again", got, want)
	}
	if got, want := names(r.Available("claude", now.Add(2*time.Hour))), []string{"one", "two", "three"}; !slices.Equal(got, want) {
		t.Fatalf("available = %q, want %q — a rest ends", got, want)
	}
}

// Rest returns a rotation rather than mutating one, so a caller holding the
// earlier value still sees what it saw. That is what lets app.Credentials own
// the lock and this package own nothing but the rule.
func TestRestLeavesTheRotationItWasCalledOnAlone(t *testing.T) {
	now := time.Now()
	before := domain.NewRotation(claudeSlot("one"), claudeSlot("two"))
	after := before.Rest(claudeSlot("one"), now.Add(time.Hour))

	if got := names(before.Available("claude", now)); !slices.Equal(got, []string{"one", "two"}) {
		t.Fatalf("the original rotation changed: %q", got)
	}
	if got := names(after.Available("claude", now)); !slices.Equal(got, []string{"two"}) {
		t.Fatalf("the returned rotation did not rest the slot: %q", got)
	}
}

// The optional codex credential is a fallback and never a peer: it is never in
// Available for claude, however many Claude subscriptions are parked, because
// a caller has to be able to decline it.
func TestFallbackIsTheOtherAgentAndNeverMixedIntoAvailable(t *testing.T) {
	now := time.Now()
	r := domain.NewRotation(claudeSlot("one"), codexSlot).Rest(claudeSlot("one"), now.Add(time.Hour))

	if got := r.Available("claude", now); len(got) != 0 {
		t.Fatalf("available = %q, want none — codex is not a Claude subscription", names(got))
	}
	if got := names(r.Fallback("claude", now)); !slices.Equal(got, []string{"work"}) {
		t.Fatalf("fallback = %q, want the codex credential", got)
	}
	if got := r.Fallback("claude", now.Add(2*time.Hour)); len(got) != 1 {
		t.Fatalf("fallback = %q, want codex still there once the Claude rest ended — Fallback answers about other agents only", names(got))
	}
}

func TestExhaustedRecognisesALimitAndNotAnOrdinaryFailure(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"Claude usage limit reached. Your limit will reset at 3pm.", true},
		{"API Error: 429 rate_limit_error", true},
		{"429 Too Many Requests", true},
		{"error: quota exceeded for this organization", true},
		{`{"error":{"code":"insufficient_quota"}}`, true},
		// A busy vendor is not this subscription being out, and switching
		// account would park a healthy one over somebody else's afternoon.
		{"API Error: 529 overloaded_error", false},
		{"exit status 1", false},
		{"error: no such file or directory", false},
		{"", false},
	} {
		if got := domain.Exhausted(tc.text); got != tc.want {
			t.Errorf("Exhausted(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

// The credential is what ends up in the child's environment, so the binding has
// to carry it through to the invocation — an argv built without it runs under
// whoever the operator last logged in as, which is the failure the rotation
// exists to prevent and which nothing about the argv would show.
func TestSessionArgsCarriesTheCredentialsEnvironment(t *testing.T) {
	inv, err := domain.DefaultRegistry().Lookup("claude").SessionArgs("fix it", "", claudeSlot("two").Credential)
	if err != nil {
		t.Fatalf("SessionArgs: %v", err)
	}
	if !slices.Equal(inv.Argv, []string{"claude", "-p", "--settings", `{"fastMode":false,"env":{"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS":"1","BASH_MAX_TIMEOUT_MS":"3600000"}}`}) || inv.Input != "fix it" {
		t.Fatalf("argv = %q — a credential must not change how the agent is invoked", inv.Argv)
	}
	if !slices.Equal(inv.Env, []string{"CLAUDE_CONFIG_DIR=/x/two"}) {
		t.Fatalf("env = %q, want the subscription selector", inv.Env)
	}
}
