package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/app"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// denylist is the Deny port over the file's text.
type denylist string

func (d denylist) Denylist(context.Context) (domain.Denylist, error) {
	return domain.ParseDenylist(string(d))
}

type unreadableDenylist struct{}

func (unreadableDenylist) Denylist(context.Context) (domain.Denylist, error) {
	return domain.Denylist{}, errors.New("permission denied")
}

func TestAPassInADeniedRepositoryIsRefusedWithTheReason(t *testing.T) {
	started := &agents{}
	err := app.Service{
		Project: "/srv/ada-example/vault", Root: "/srv", Agents: started, Definitions: onDisk{},
		Deny: denylist("ada-example/vault\n"),
	}.RunPass(context.Background(), "contract-drift", "full")
	if !errors.Is(err, domain.ErrDenied) {
		t.Fatalf("RunPass() error = %v, want ErrDenied", err)
	}
	if len(started.ran) != 0 {
		t.Errorf("started %d agents, want none", len(started.ran))
	}
}

func TestAnUnreadableOrUnboundDenylistRefusesRatherThanReadingAsEmpty(t *testing.T) {
	for name, deny := range map[string]app.Deny{"unreadable": unreadableDenylist{}, "unbound": nil} {
		ag := &agents{}
		_, err := app.Service{
			Plan: plan{item("a")}, Worktrees: &trees{}, Agents: ag, Root: "/w", Deny: deny,
			Lanes: lanes{{ID: "A", Repos: []string{project.Name}}}, Members: members{project},
		}.Run(context.Background(), false)
		if !errors.Is(err, app.ErrDenylistUnread) {
			t.Errorf("%s: Run() error = %v, want ErrDenylistUnread", name, err)
		}
		if len(ag.ran) != 0 {
			t.Errorf("%s: started %d agents, want none", name, len(ag.ran))
		}
	}
}

// branches is the Branches port over a fixed answer per repository.
type branches map[string]string

func (b branches) DefaultBranch(_ context.Context, repo domain.Repository) (string, error) {
	return b[repo.Name], nil
}

func TestTheOrchestratorIsToldTheLaunchableMembersAndNoDeniedOne(t *testing.T) {
	started := &agents{}
	err := app.Service{
		Project: "/w/morris-frank/cappy", Root: "/w", Agents: started, Definitions: onDisk{},
		Deny: denylist("ada-example/vault\n"),
		Members: members{
			project,
			{Name: "acme/loam", Checkout: "/w/acme/loam"},
			{Name: "ada-example/vault", Checkout: "/w/ada-example/vault"},
		},
		Branches: branches{"morris-frank/cappy": "origin/main", "acme/loam": "origin/trunk"},
	}.RunPass(context.Background(), domain.PassOrchestrator, "")
	if err != nil {
		t.Fatalf("RunPass() error = %v", err)
	}
	prompt := started.ran[0].Prompt
	for _, want := range []string{"morris-frank/cappy (origin/main)", "acme/loam (origin/trunk)"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt = %q, want it to name %q", prompt, want)
		}
	}
	if strings.Contains(prompt, "ada-example/vault") {
		t.Errorf("prompt names the denied repository: %q", prompt)
	}
}

// unreadableMembers is a workspace walk that could not run.
type unreadableMembers struct{}

func (unreadableMembers) Members(context.Context) ([]domain.Repository, error) {
	return nil, errors.New("permission denied")
}

func TestTheDriftPassIsToldTheLaunchableMembersAndNoDeniedOne(t *testing.T) {
	started := &agents{}
	err := app.Service{
		Project: "/w/morris-frank/cappy", Root: "/w", Agents: started, Definitions: onDisk{},
		Deny: denylist("ada-example/vault\n"),
		Members: members{
			project,
			{Name: "acme/loam", Checkout: "/w/acme/loam"},
			{Name: "ada-example/vault", Checkout: "/w/ada-example/vault"},
		},
		Branches: branches{"morris-frank/cappy": "origin/main", "acme/loam": "origin/trunk"},
	}.RunPass(context.Background(), "contract-drift", "incremental")
	if err != nil {
		t.Fatalf("RunPass() error = %v", err)
	}
	prompt := started.ran[0].Prompt
	for _, want := range []string{"morris-frank/cappy (origin/main)", "acme/loam (origin/trunk)"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt = %q, want it to name %q", prompt, want)
		}
	}
	if strings.Contains(prompt, "ada-example/vault") {
		t.Errorf("prompt names the denied repository: %q", prompt)
	}
}

func TestTheDriftPassIsToldAWalkThatCouldNotRunRatherThanAnEmptyWorkspace(t *testing.T) {
	started := &agents{}
	err := app.Service{
		Project: "/w/morris-frank/cappy", Root: "/w", Agents: started, Definitions: onDisk{},
		Deny: denylist(""), Members: unreadableMembers{},
	}.RunPass(context.Background(), "contract-drift", "incremental")
	if err != nil {
		t.Fatalf("RunPass() error = %v", err)
	}
	prompt := started.ran[0].Prompt
	if !strings.Contains(prompt, "could not be listed (permission denied)") {
		t.Errorf("prompt = %q, want it to say the walk could not run and why", prompt)
	}
	if strings.Contains(prompt, "holds no launchable repository") {
		t.Errorf("prompt draws an unread walk as an empty workspace: %q", prompt)
	}
}
