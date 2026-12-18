package domain_test

import (
	"errors"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func TestClaudeTokenSecretIDNeverJoinsTwoOwners(t *testing.T) {
	seen := map[string]string{}
	for _, owner := range []string{"a.b@x.com", "a-b@x.com", "a_b@x.com", "a_2eb@x.com", "ab@x.com"} {
		id, err := domain.ClaudeTokenSecretID(owner)
		if err != nil {
			t.Fatalf("ClaudeTokenSecretID(%q): %v", owner, err)
		}
		if other, ok := seen[id]; ok {
			t.Errorf("%q and %q share secret %s", owner, other, id)
		}
		seen[id] = owner
	}
	for _, owner := range []string{"", "nobody", "@x.com", "a@", "a@b@c"} {
		if _, err := domain.ClaudeTokenSecretID(owner); !errors.Is(err, domain.ErrNotAnOwner) {
			t.Errorf("ClaudeTokenSecretID(%q) = %v, want ErrNotAnOwner", owner, err)
		}
	}
}

func TestClaudeTokenOwnerReadsTheSecretIDBack(t *testing.T) {
	id, err := domain.ClaudeTokenSecretID("A.B_c@Acme.example")
	if err != nil {
		t.Fatal(err)
	}
	if owner, ok := domain.ClaudeTokenOwner(id); !ok || owner != "a.b_c@acme.example" {
		t.Errorf("ClaudeTokenOwner(%q) = %q, %v", id, owner, ok)
	}
	for _, id := range []string{"mario-worker-github-token", "mario-worker-claude-token-ab", "mario-worker-claude-token-a_4", "mario-worker-claude-token-a_zz_40x"} {
		if owner, ok := domain.ClaudeTokenOwner(id); ok {
			t.Errorf("ClaudeTokenOwner(%q) = %q, want none", id, owner)
		}
	}
}
