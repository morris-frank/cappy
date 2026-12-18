package main

import (
	"context"
	"sync"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// reviewStarter is the board's v bound to the agent context, and the one thing
// it owns beyond that binding is the launch's LIFETIME.
//
// A review outlives the keystroke that asked for it — the board stays up, and
// the agent runs for minutes — but it must not outlive the command, and that
// second half is the whole reason this type exists rather than a closure. One
// launch writes one run, at the moment it ends; a cappy-worker that exited while
// an agent it started was still running would write none, which is exactly the
// defect `upgrade` refuses a mid-run handover to avoid. So Stop cancels every
// review still going and waits for each one's run to reach the log, and
// quitting the board is what calls it.
//
// The cost is stated rather than hidden: quitting the board ends a review in
// progress. That is the trade this makes deliberately — an unrecorded launch
// is a hole in the log nothing can fill afterwards, and a review the operator
// walked away from is one they can start again. What makes the trade payable
// is that agentrun records a launch under a context the cancellation does not
// reach, so an ended review still writes the one run it owes.
type reviewStarter struct {
	agents agentrun.Service
	ctx    context.Context
	cancel context.CancelFunc
	inWork sync.WaitGroup
}

func newReviewStarter(ctx context.Context) (*reviewStarter, error) {
	agents, err := agentService()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	return &reviewStarter{agents: agents, ctx: ctx, cancel: cancel}, nil
}

// Review starts one review and returns as soon as the agent is running. The
// board draws the rest of the workspace while it goes; what it cannot draw is
// the end of it, which is the run log's to report.
func (s *reviewStarter) Review(repoPath string, pr domain.PullRequest, member string) error {
	s.inWork.Add(1)
	// OnDone runs after this launch's run has been recorded, which is the only
	// thing Stop is actually waiting for.
	err := s.agents.ReviewPullRequest(s.ctx, agentrun.PullRequestReview{
		RepoPath: repoPath,
		Number:   pr.Number,
		Title:    pr.Title,
		URL:      pr.URL,
		OnDone:   func(error) { s.inWork.Done() },
		Member:   member,
	})
	if err != nil {
		// A launch that never started wrote its own run on the way out, and
		// OnDone is not called for one — Launch reports that outcome by
		// returning, so there is nothing left to wait for.
		s.inWork.Done()
		return err
	}
	return nil
}

// Stop ends every review still running and waits for the last of them. See the
// type's own comment for why waiting is the point.
func (s *reviewStarter) Stop() {
	s.cancel()
	s.inWork.Wait()
}

// Answer starts the session an answered question resumes, under a review's
// lifetime and for its reason: quitting the board waits for its run.
func (s *reviewStarter) Answer(_ context.Context, req agentrun.SessionRequest) error {
	s.inWork.Add(1)
	done := req.OnDone
	req.OnDone = func(err error) {
		if done != nil {
			done(err)
		}
		s.inWork.Done()
	}
	if err := s.agents.Launch(s.ctx, req); err != nil {
		s.inWork.Done()
		return err
	}
	return nil
}
