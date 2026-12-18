package domain_test

import (
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

var (
	mario    = domain.Repository{Name: "morris-frank/cappy", Checkout: "/w/morris-frank/cappy"}
	platform = domain.Repository{Name: "acme/platform", Checkout: "/w/acme/platform"}
)

// stalled is a repository an earlier wave cut and nobody finished: the branch,
// its fenced tree, nothing open and nobody in it.
func stalled(repo domain.Repository) domain.Standing {
	return domain.Standing{
		Repo: repo, Branch: true, Session: domain.Vacant,
		Tree: &domain.Tree{Repo: repo, Dir: "/w/fences/feat-x/" + repo.Name, From: "origin/main"},
	}
}

func TestABranchNobodyHoldsIsCut(t *testing.T) {
	verdict, reason := domain.Resumable("feat/x", []domain.Standing{{Repo: mario}, {Repo: platform}})
	if verdict != domain.Cut || reason != "" {
		t.Errorf("Resumable = %v, %q; want a fresh cut", verdict, reason)
	}
}

// A skip here was permanent: the plan kept naming the branch, the branch kept
// existing, and the work in its tree was finished by nobody.
func TestAStalledLaneIsResumedInEveryRepositoryOfItsSet(t *testing.T) {
	verdict, reason := domain.Resumable("feat/x", []domain.Standing{stalled(mario), stalled(platform)})
	if verdict != domain.Resume {
		t.Errorf("Resumable = %v, %q; want the stalled lane resumed", verdict, reason)
	}
}

func TestAnOpenPullRequestIsSkippedAndSaid(t *testing.T) {
	open := stalled(platform)
	open.PullRequest = "https://github.com/acme/platform/pull/7"
	verdict, reason := domain.Resumable("feat/x", []domain.Standing{stalled(mario), open})
	if verdict != domain.Skip || !strings.Contains(reason, "open pull request") || !strings.Contains(reason, "pull/7") {
		t.Errorf("Resumable = %v, %q; want a skip naming the open pull request", verdict, reason)
	}
}

// Two agents in one tree is what a claim exists to prevent, and a session
// nothing could measure as ended is the same risk taken blind.
func TestALiveOrUnmeasuredSessionIsSkippedAndSaid(t *testing.T) {
	live := stalled(mario)
	live.Session = domain.Occupied
	verdict, reason := domain.Resumable("feat/x", []domain.Standing{live})
	if verdict != domain.Skip || !strings.Contains(reason, "live in "+live.Tree.Dir) {
		t.Errorf("live: Resumable = %v, %q; want a skip naming the tree", verdict, reason)
	}

	unmeasured := stalled(mario)
	unmeasured.Session = domain.Unmeasured
	verdict, reason = domain.Resumable("feat/x", []domain.Standing{unmeasured})
	if verdict != domain.Skip || !strings.Contains(reason, "could be measured") {
		t.Errorf("unmeasured: Resumable = %v, %q; want a skip, never a resume on no evidence", verdict, reason)
	}
}

func TestABranchWithNoFencedTreeIsStillSkipped(t *testing.T) {
	bare := domain.Standing{Repo: mario, Branch: true, Session: domain.Vacant}
	verdict, reason := domain.Resumable("feat/x", []domain.Standing{bare})
	if verdict != domain.Skip || !strings.Contains(reason, "no fenced worktree") {
		t.Errorf("Resumable = %v, %q; want the old skip with its reason", verdict, reason)
	}
}

// A lane is one branch across its set, so half a set holding it is refused as
// half a cut is rolled back.
func TestHalfALaneIsNotResumed(t *testing.T) {
	verdict, reason := domain.Resumable("feat/x", []domain.Standing{stalled(mario), {Repo: platform}})
	if verdict != domain.Skip || !strings.Contains(reason, "not in acme/platform") {
		t.Errorf("Resumable = %v, %q; want a skip naming the repository without it", verdict, reason)
	}
}

func TestTheResumePromptKeepsTheWorkAndRebasesOntoTheDefaultBranch(t *testing.T) {
	s := stalled(mario)
	prompt := domain.Item{Branch: "feat/x", Lane: "J", Request: "finish it"}.ResumePrompt(s.Tree.Dir, []domain.Tree{*s.Tree})
	for _, want := range []string{"finish it", "yours to keep", "rebase", "morris-frank/cappy onto origin/main", "Do not merge"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
}
