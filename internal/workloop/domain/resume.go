package domain

import "strings"

// Occupancy is what was measured about the agent sessions in one fenced tree.
// Its zero value is unmeasured, so a reading that says nothing says exactly
// that and never "nobody is there".
type Occupancy int

const (
	// Unmeasured is a tree whose sessions nothing could establish as ended.
	Unmeasured Occupancy = iota
	// Vacant is a tree every session of which was measured as ended, or
	// which has none.
	Vacant
	// Occupied is a tree a live agent session is holding.
	Occupied
)

// Standing is what one repository of a lane's set holds for the lane's branch
// when a wave comes to cut it: whether the branch exists, the tree an earlier
// wave fenced for it, and — for a tree — whether a pull request is open from
// it and whether anybody is still working in it.
type Standing struct {
	Repo   Repository
	Branch bool
	// Tree is the fenced worktree on the branch, nil where there is none.
	Tree *Tree
	// PullRequest is an open pull request's address, empty for none.
	PullRequest string
	// Merged is a merged pull request's address from the branch, empty for
	// none; read whether or not the branch still exists here.
	Merged  string
	Session Occupancy
}

// Verdict is what a wave does with an item whose branch it was about to cut.
type Verdict int

const (
	// Cut is a branch no repository in the set holds: cut it fresh.
	Cut Verdict = iota
	// Resume is a lane an earlier wave cut and nobody finished: launch in the
	// trees it left.
	Resume
	// Skip is a branch that exists and cannot be resumed; the reason says why.
	Skip
	// Landed is a branch whose pull request has merged: the lane's work is
	// on main, and neither a cut nor a resume would do anything but redo it.
	Landed
)

// Resumable decides an item whose branch may already exist.
//
// A stalled lane — its trees fenced, nothing open, nobody in them — is
// resumed rather than skipped, because a skip there is permanent: the plan
// keeps naming the branch, the branch keeps existing, and the uncommitted work
// in the tree is never finished by anyone. Everything else that holds the
// branch is still a skip with its reason, and each refusal is its own:
//
//   - no fenced tree: the branch was made somewhere cappy did not cut it, or
//     its tree was removed, and resuming would mean recutting over a branch
//     somebody else may own;
//   - an open pull request: the lane's work is done and waiting for the
//     integrator, and a second agent on it would push under a review;
//   - a live session: two agents in one tree is the thing a claim prevents;
//   - an unmeasured session: resuming on no evidence that the last agent has
//     ended is the same risk taken blind.
//
// A lane is one branch across its set, so every repository in it must hold
// the branch and its tree for the lane to resume; half a set is refused, as
// half a cut is rolled back.
//
// A merged pull request outranks all of it: the integrator deletes a merged
// branch and its tree, so a plan still naming it reads as a fresh cut, and
// was relaunched until the fault ceiling tripped (2026-10-16).
func Resumable(branch string, standings []Standing) (Verdict, string) {
	for _, s := range standings {
		if s.Merged != "" {
			return Landed, s.Repo.Name + "'s pull request from " + branch + " has merged (" + s.Merged + "); the plan is behind main"
		}
	}
	var held, missing []string
	for _, s := range standings {
		if s.Branch {
			held = append(held, s.Repo.Name)
		} else {
			missing = append(missing, s.Repo.Name)
		}
	}
	if len(held) == 0 {
		return Cut, ""
	}
	if len(missing) > 0 {
		return Skip, "the branch exists in " + strings.Join(held, ", ") + " and not in " +
			strings.Join(missing, ", ") + "; half a lane is not resumed"
	}
	for _, s := range standings {
		switch {
		case s.Tree == nil:
			return Skip, "the branch already exists in " + s.Repo.Name +
				" with no fenced worktree to resume; the plan is behind the tree"
		case s.PullRequest != "":
			return Skip, s.Repo.Name + " has an open pull request (" + s.PullRequest + "); it waits for the integrator"
		case s.Session == Occupied:
			return Skip, "an agent session is live in " + s.Tree.Dir
		case s.Session != Vacant:
			return Skip, "no session in " + s.Tree.Dir + " could be measured as ended; it is not resumed blind"
		}
	}
	return Resume, ""
}

// Finished is the pull request an integrated lane finished its task by: the
// first merged one of its set, and only when none is still open, since one
// merged and one open is half done and marks nothing. Empty says why not.
func Finished(branch string, standings []Standing) (pullRequest, why string) {
	for _, s := range standings {
		if s.PullRequest != "" {
			return "", s.Repo.Name + " still has a pull request open from " + branch + " (" + s.PullRequest + "); half done marks nothing"
		}
	}
	for _, s := range standings {
		if s.Merged != "" {
			return s.Merged, ""
		}
	}
	return "", "no pull request from " + branch + " has merged"
}

// ResumePrompt is what an agent resuming a stalled lane is handed. It is
// Prompt with one paragraph more, and that paragraph is the whole difference:
// the tree is not fresh, what is uncommitted in it is this lane's own work
// from an agent that stopped, and the default branch has moved since it was
// cut — so the agent keeps the work, rebases onto From, and finishes.
func (i Item) ResumePrompt(workDir string, trees []Tree) string {
	var onto strings.Builder
	for n, t := range trees {
		if n > 0 {
			onto.WriteString(", ")
		}
		onto.WriteString(t.Repo.Name + " onto " + t.From)
	}
	return i.Prompt(workDir, trees) + "\n\n" +
		"This lane was started by an earlier agent that stopped before it finished." +
		" The worktrees already exist and are not fresh: whatever is uncommitted or" +
		" unpushed in them is this lane's own work, and yours to keep — never reset," +
		" stash away or discard it. Read what is there first, commit it, rebase each" +
		" repository onto its default branch on origin (" + onto.String() + ") after" +
		" fetching, and finish the item from where it stands."
}
