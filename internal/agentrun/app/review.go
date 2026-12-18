package app

import (
	"context"
	"fmt"
	"strings"
)

// DefaultReviewAgent is the agent a review runs under when the caller names
// none. It is a constant rather than a configuration key because there is one
// coding agent cappy launches by default and nobody has asked for a second
// choice here; a caller that wants one sets PullRequestReview.Agent, which is
// the whole of what a configured choice would need.
const DefaultReviewAgent = "claude"

// PullRequestReview is one launch whose work is reading somebody's pull
// request and saying what it found.
//
// It names the pull request by its coordinates rather than by its diff: the
// bytes are GitHub's and the agent fetches them itself, so cappy takes custody
// of nothing here and a review started twice reads the same pull request
// rather than two snapshots of it.
//
// RepoPath is the checkout the agent runs in. It is a repository the pull
// request belongs to and not the branch's own worktree: the review reads the
// pull request from the remote, so what the local tree is on does not decide
// what is reviewed, and a dirty worktree is not a reason a review cannot run.
type PullRequestReview struct {
	// Agent is which agent reviews; empty is DefaultReviewAgent.
	Agent string

	RepoPath string
	// Repo is what a person calls the repository — the board's own slug — and
	// is what the prompt names it as. Optional: a review of "#221" with no
	// repository named is still unambiguous to an agent standing in one.
	Repo   string
	Number int
	Title  string
	URL    string

	// OnDone, when non-nil, is called exactly once after this launch's run has
	// been recorded. A caller that can end the process the review runs in —
	// a board the operator quits — needs it: it is the only signal that the
	// one run this launch owes has actually reached the log.
	OnDone func(error)
	// Member is SessionRequest's: who asked for the review.
	Member string
}

// ReviewPullRequest launches a session that reviews req and reports what it
// found on the pull request itself.
//
// It is not a second run: nothing is composed, no queue task is claimed, and
// the operator types no prompt.
//
// The prompt lives here rather than at the surface that pressed a key, for the
// reason every other rule in this package does: a second surface asking for a
// review must get this review and not a second opinion about what one is. What
// it asks for is bounded on purpose — read, review, report — because the
// caller is a dashboard whose whole claim is that it prunes nothing, pushes
// nothing and merges nothing, and an agent is the one thing it starts that
// could do all three.
//
// Nothing is passed for the agent's own output: the caller holds the terminal,
// so there is nowhere to draw it. That costs the operator the agent's chatter
// and costs the rotation nothing — Launch watches the tail whatever the caller
// passed — and the launch's outcome lands in the run log, which is where a
// launch nobody was watching is read from anyway.
func (s Service) ReviewPullRequest(ctx context.Context, req PullRequestReview) error {
	if req.Number <= 0 {
		return fmt.Errorf("agentrun: refusing to review a pull request with no number")
	}
	if req.RepoPath == "" {
		return fmt.Errorf("agentrun: refusing to review #%d with no checkout to read it from", req.Number)
	}

	agent := req.Agent
	if agent == "" {
		agent = DefaultReviewAgent
	}
	return s.Launch(ctx, SessionRequest{
		Agent:   agent,
		Prompt:  req.Prompt(),
		WorkDir: req.RepoPath,
		OnDone:  req.OnDone,
		Member:  req.Member,
	})
}

// Prompt is what the agent is handed. Exported because it is the review's own
// words and a caller confirming a review before starting one is entitled to
// see exactly what it will ask for.
func (req PullRequestReview) Prompt() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Review pull request #%d", req.Number)
	if req.Repo != "" {
		fmt.Fprintf(&b, " in %s", req.Repo)
	}
	if req.Title != "" {
		fmt.Fprintf(&b, " — %q", req.Title)
	}
	if req.URL != "" {
		fmt.Fprintf(&b, "\n%s", req.URL)
	}
	b.WriteString("\n\nRead the pull request and its diff, review it against this repository's " +
		"own contract and conventions, and post what you found as a pull request review. " +
		"Do not merge it, do not push to its branch, and change no file in this checkout.")
	return b.String()
}
