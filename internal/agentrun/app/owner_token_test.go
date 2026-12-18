package app_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

const (
	adaToken = "sk-ant-oat01-ada-aaaaaaaaaaaaaaaaaaaaaaaa"
	boToken  = "sk-ant-oat01-bo-bbbbbbbbbbbbbbbbbbbbbbbbb"
)

// ownerTokens is the token store as the rotation reads it, deletable.
type ownerTokens struct{ held []app.OwnerToken }

func (o *ownerTokens) OwnerTokens(context.Context) ([]app.OwnerToken, error) {
	return append([]app.OwnerToken{}, o.held...), nil
}

func twoOwners() *ownerTokens {
	return &ownerTokens{held: []app.OwnerToken{
		{Owner: "ada@example.org", Token: adaToken, ConfigDir: "/data/claude-owners/ada"},
		{Owner: "bo@example.org", Token: boToken, ConfigDir: "/data/claude-owners/bo"},
	}}
}

func TestTwoOwnersTokensAreTwoOwnerSlotsAndNoStringSpellsOne(t *testing.T) {
	slots, err := app.OwnerSlots(t.Context(), twoOwners())
	if err != nil || len(slots) != 2 {
		t.Fatalf("OwnerSlots = %v, %v, want two", slots, err)
	}
	for i, owner := range []string{"ada@example.org", "bo@example.org"} {
		c := slots[i].Credential
		if slots[i].Agent != "claude" || c.Name != owner || c.Account != owner || c.Owner != owner {
			t.Errorf("slot %d = %v, want %s's", i, slots[i], owner)
		}
		if !slices.Contains(c.Env, "CLAUDE_CONFIG_DIR=/data/claude-owners/"+strings.TrimSuffix(owner, "@example.org")) {
			t.Errorf("slot %d env lacks its own config directory: %v", i, c)
		}
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		for _, s := range []string{fmt.Sprintf(verb, slots), fmt.Sprintf(verb, slots[0].Credential)} {
			if strings.Contains(s, "sk-ant-oat01") {
				t.Errorf("%s spells a token: %s", verb, s)
			}
		}
	}
}

// A person's token pays for their own attributed launches and nothing else:
// not another owner's, not one attributed to nobody, not a resume naming it,
// and once deleted, not theirs either.
func TestALaunchNeverTakesAnotherOwnersSlot(t *testing.T) {
	tokens := twoOwners()
	creds := app.NewCredentials()
	launch := func(req app.SessionRequest) (*fakeStarter, error) {
		starter := &fakeStarter{}
		svc := app.Service{Starter: starter, Runs: &fakeRuns{}, Credentials: creds, Owners: tokens}
		req.Agent, req.Prompt, req.WorkDir = "claude", "x", "/tmp/wt"
		return starter, svc.Launch(context.Background(), req)
	}
	tokenOf := func(env []string) string {
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, domain.ClaudeTokenEnv+"="); ok {
				return v
			}
		}
		return ""
	}

	if s, err := launch(app.SessionRequest{Owner: "Ada@example.org"}); err != nil || tokenOf(s.env) != adaToken {
		t.Errorf("ada's launch: err %v, token %q, want ada's", err, tokenOf(s.env))
	}
	if s, err := launch(app.SessionRequest{}); err != nil || tokenOf(s.env) != "" {
		t.Errorf("an unattributed launch: err %v, spent a stored token", err)
	}
	var waiting app.OwnerWaiting
	if s, err := launch(app.SessionRequest{Owner: "cy@example.org"}); !errors.As(err, &waiting) || s.argv != nil {
		t.Errorf("cy, with no token: err %v, argv %q, want waiting and no launch", err, s.argv)
	}
	if s, _ := launch(app.SessionRequest{Owner: "ada@example.org", ResumeSession: "s1", ResumeCredential: "bo@example.org"}); tokenOf(s.env) == boToken {
		t.Error("ada resumed under bo's token")
	}
	tokens.held = tokens.held[1:]
	if s, err := launch(app.SessionRequest{Owner: "ada@example.org"}); !errors.As(err, &waiting) || tokenOf(s.env) != "" {
		t.Errorf("ada's deleted token: err %v, still spent", err)
	}
}

// A stored token the usage endpoint will not answer for is unmeasured in its
// words, never read as zero left, and stays usable by its owner.
func TestAStoredTokenTheEndpointRefusesIsUnmeasuredInWords(t *testing.T) {
	now := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	words := "stored token: usage refused: HTTP 403"
	got := app.ReadRotation(context.Background(), func(string) string { return "" }, nil, twoOwners(),
		usageSays{{Account: "ada@example.org", Status: words}}, nil, nil, domain.Pins{}, now)
	if len(got) != 2 || got[0].Owner != "ada@example.org" || got[1].Owner != "bo@example.org" {
		t.Fatalf("rotation = %+v, want one entry per owner", got)
	}
	if got[0].Measured() || got[0].Unmeasured != words || got[0].Quota.Remaining() != 0 {
		t.Errorf("ada = %+v, want unmeasured in the endpoint's words", got[0])
	}
	if _, out := got[0].Unavailability(now); out {
		t.Error("an unmeasured stored token read as spent")
	}
}

type usageSays []app.AccountUsage

func (u usageSays) Usage(context.Context) ([]app.AccountUsage, error) { return u, nil }
