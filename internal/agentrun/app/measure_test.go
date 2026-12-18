package app_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// usage measures per subscription name, so a test states what each account
// has left rather than how the endpoint spells it. Every reading is fresh at clock.
type usage struct {
	clock *frozen
	says  map[string]domain.Quota
	err   error
}

func (u *usage) Usage(context.Context) ([]app.AccountUsage, error) {
	if u.err != nil {
		return nil, u.err
	}
	var out []app.AccountUsage
	for name, q := range u.says {
		q.ReadAt = u.clock.at
		out = append(out, app.AccountUsage{Account: name + "@example.org", Status: "ok", Quota: q})
	}
	return out, nil
}

func spent(until time.Time) domain.Quota {
	return domain.Quota{Windows: []domain.QuotaWindow{
		{Name: "five_hour", Kind: domain.QuotaSession, Utilization: 1, ResetsAt: until},
	}}
}

func half() domain.Quota {
	return domain.Quota{Windows: []domain.QuotaWindow{
		{Name: "five_hour", Kind: domain.QuotaSession, Utilization: 0.5},
	}}
}

// The whole point of the reading: the FIRST launch already goes to the second
// subscription, where the phrase match needed a launch to fail first.
func TestTheFirstLaunchSkipsASubscriptionAReadingSaysIsSpent(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 9, 18, 9, 0, 0, 0, time.UTC)}
	reader := &usage{clock: clock, says: map[string]domain.Quota{
		"personal": spent(clock.at.Add(3 * time.Hour)),
		"business": half(),
	}}
	starter := &fakeStarter{}
	runs := &fakeRuns{}
	svc := app.Service{
		Starter:     starter,
		Runs:        runs,
		Now:         clock.now,
		Credentials: app.NewCredentials(claude("personal"), claude("business")),
		Usage:       reader,
	}

	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/business"}; !slices.Equal(starter.env, want) {
		t.Fatalf("env = %q, want %q — the spent subscription was spent on anyway", starter.env, want)
	}
	if len(runs.runs) != 1 || runs.runs[0].Quota != "session 50%" {
		t.Fatalf("run = %+v, want one carrying the reading the choice was made on", runs.runs)
	}
}

// A reading states when the window refills, which is the half a phrase in an
// agent's output can never carry: the rest ends then, not an hour from now.
func TestASpentSubscriptionRestsUntilTheStatedReset(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 9, 18, 9, 0, 0, 0, time.UTC)}
	reset := clock.at.Add(4 * time.Hour)
	reader := &usage{clock: clock, says: map[string]domain.Quota{"personal": spent(reset), "business": half()}}
	starter := &fakeStarter{}
	svc := app.Service{
		Starter:     starter,
		Runs:        &fakeRuns{},
		Now:         clock.now,
		Credentials: app.NewCredentials(claude("personal"), claude("business")),
		Usage:       reader,
	}
	req := app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}

	// An hour on — where the guessed rest would have ended — the reading still
	// says nothing is back, and it now says so without being re-read.
	clock.at = clock.at.Add(time.Hour + time.Minute)
	reader.says["personal"] = half()
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("second Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/business"}; !slices.Equal(starter.env, want) {
		t.Fatalf("env = %q, want %q — the rest ended at the guessed hour rather than the stated reset", starter.env, want)
	}

	// Past the stated reset it comes back, in preference order.
	clock.at = reset.Add(time.Minute)
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("third Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/personal"}; !slices.Equal(starter.env, want) {
		t.Fatalf("env = %q, want %q — the subscription never came back after its window refilled", starter.env, want)
	}
}

// An unreadable quota is not a spent one. This is the case the phrase match is
// deliberately kept for, so the launch must happen and the guess must still
// work afterwards.
func TestAnUnreadableQuotaLeavesTheSubscriptionUsableAndTheGuessInPlace(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 9, 18, 9, 0, 0, 0, time.UTC)}
	reader := &usage{clock: clock, err: errors.New("the usage source failed")}
	starter := &fakeStarter{says: "Claude usage limit reached.\n"}
	runs := &fakeRuns{}
	svc := app.Service{
		Starter:     starter,
		Runs:        runs,
		Now:         clock.now,
		Credentials: app.NewCredentials(claude("personal"), claude("business")),
		Usage:       reader,
	}
	req := app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}

	// The measurement failed: both are usable, and preference order still
	// decides.
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/personal"}; !slices.Equal(starter.env, want) {
		t.Fatalf("env = %q, want %q — a subscription with no reading was parked", starter.env, want)
	}
	if runs.runs[0].Quota != "" {
		t.Errorf("run quota = %q, want empty — no reading must not render as a fresh subscription", runs.runs[0].Quota)
	}

	// And the phrase the agent printed on its way out still parks it.
	starter.says = ""
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("second Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/business"}; !slices.Equal(starter.env, want) {
		t.Fatalf("env = %q, want %q — the phrase match stopped working once readings existed", starter.env, want)
	}
}

// Every subscription reading as spent must not refuse the work: that is the
// same trade ownSlots already makes for a fully parked rotation.
func TestAFullySpentRotationLaunchesAnyway(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 9, 18, 9, 0, 0, 0, time.UTC)}
	reader := &usage{clock: clock, says: map[string]domain.Quota{
		"personal": spent(clock.at.Add(time.Hour)),
		"business": spent(clock.at.Add(time.Hour)),
	}}
	starter := &fakeStarter{}
	svc := app.Service{
		Starter:     starter,
		Runs:        &fakeRuns{},
		Now:         clock.now,
		Credentials: app.NewCredentials(claude("personal"), claude("business")),
		Usage:       reader,
	}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(starter.env) == 0 {
		t.Fatal("nothing launched; a reading that says everything is out must not refuse the work")
	}
}

// A completion is asked of a subscription with room before it is asked of one
// without, which is the completion half of the same reading.
func TestACompletionSkipsASpentSubscription(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 9, 18, 9, 0, 0, 0, time.UTC)}
	reader := &usage{clock: clock, says: map[string]domain.Quota{
		"personal": spent(clock.at.Add(time.Hour)),
		"business": half(),
	}}
	runner := &fakeRunner{out: []byte("answer")}
	svc := app.Service{
		Runner: runner,
		Now:    clock.now,
		Credentials: app.NewCredentials(
			subscription("llm", "LLM_CONFIG_DIR", "personal"),
			subscription("llm", "LLM_CONFIG_DIR", "business"),
		),
		Usage: reader,
	}
	if _, err := svc.Complete(context.Background(), app.CompletionRequest{Agent: "llm", Prompt: "hi"}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if want := []string{"LLM_CONFIG_DIR=/home/op/business"}; !slices.Equal(runner.env, want) {
		t.Fatalf("env = %q, want %q", runner.env, want)
	}
}

// Most headroom first: configured order is only the tie-break.
func TestTheLaunchTakesTheSubscriptionWithTheMostHeadroom(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)}
	reader := &usage{clock: clock, says: map[string]domain.Quota{
		"fraser": {Windows: []domain.QuotaWindow{{Kind: domain.QuotaWeekly, Utilization: 0.2}}, Spend: domain.Spend{Used: 10.87, Limit: 10}},
		"mara":   half(),
		"milo":   {Windows: []domain.QuotaWindow{{Kind: domain.QuotaSession, Utilization: 0.11}}},
	}}
	starter := &fakeStarter{}
	svc := app.Service{
		Starter:     starter,
		Runs:        &fakeRuns{},
		Now:         clock.now,
		Credentials: app.NewCredentials(claude("fraser"), claude("mara"), claude("unread"), claude("milo")),
		Usage:       reader,
	}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/milo"}; !slices.Equal(starter.env, want) {
		t.Fatalf("env = %q, want %q — milo has the most room", starter.env, want)
	}
}

// The operator's pin outranks headroom at launch as it does on the board:
// personal, kept for last, is passed over for business with the same room.
func TestAPinnedLastSubscriptionIsTakenLast(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)}
	starter := &fakeStarter{}
	svc := app.Service{
		Starter:     starter,
		Runs:        &fakeRuns{},
		Now:         clock.now,
		Credentials: app.NewCredentials(claude("personal"), claude("business")),
		Usage:       &usage{clock: clock, says: map[string]domain.Quota{"personal": half(), "business": half()}},
		Pins:        domain.Pins{Last: []string{"personal@example.org"}},
	}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if want := []string{"CLAUDE_CONFIG_DIR=/home/op/business"}; !slices.Equal(starter.env, want) {
		t.Fatalf("env = %q, want %q", starter.env, want)
	}
}

// A run says which entries the rotation passed over for a reason somebody has
// to fix — a seat — so the sessions tab can draw it. A spent window heals by
// itself and is not named, and a spend cap with room left skipped nothing.
func TestTheRunNamesTheSeatlessItSkipped(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)}
	capped := half()
	capped.Spend = domain.Spend{Used: 10.87, Limit: 10, Currency: "EUR"}
	creds := app.NewCredentials(claude("fraser"), claude("seatless"), claude("tired"), claude("milo"))
	creds.Refuse(claude("seatless"), domain.Unavailable{Reason: domain.ReasonNoSeat, Until: clock.at.Add(time.Hour)})
	runs := &fakeRuns{}
	svc := app.Service{
		Starter:     &fakeStarter{},
		Runs:        runs,
		Now:         clock.now,
		Credentials: creds,
		Usage: &usage{clock: clock, says: map[string]domain.Quota{
			"fraser": capped, "tired": spent(clock.at.Add(time.Hour)), "milo": half(),
		}},
	}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if got := runs.runs[0]; got.Skipped != "seatless seatless" {
		t.Fatalf("run = %+v, want only seatless named as skipped", got)
	}
}
