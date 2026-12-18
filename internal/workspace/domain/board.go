// Package domain holds the workspace board's vocabulary and its invariants.
//
// The board answers one question — "what in my workspace wants me?" — about a
// unit of work that is not the repository. A repository is a container; the
// thing that goes stale, carries a pull request, and has an agent writing to it
// is a *branch*, wherever it happens to be checked out. So a branch is the row,
// a repository is the group, and everything a source can learn hangs off the
// branch.
//
// There is a second kind of row and it is the exception that keeps the rule
// honest: an open pull request no local branch mirrors. The workspace is not
// only what is checked out here — a review somebody is waiting on is work that
// wants the operator with nothing on this machine to hang off — so those hang
// off the repository instead. Everything that has a branch still hangs off it.
//
// Nothing here reads a filesystem, a network, or a clock: a Board is assembled
// by internal/workspace/app from adapter-supplied facts and then classified by
// the pure rules in signal.go against an explicit now.
package domain

import (
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// Board is the whole picture at one moment, plus what cappy knows about how it
// came to know it. Sources is not decoration: a board assembled while GitHub
// was unreachable is a different claim from one assembled with it answering,
// and collapsing the two would let a missing pull request read as "no pull
// request".
type Board struct {
	Repos   []Repo
	Sources []SourceState
}

// SourceName identifies one independently-refreshed origin of board facts.
// They refresh on separate cadences because they cost separate amounts: the
// local git walk is seconds, agent session files are milliseconds, and GitHub
// is a rate-limited network round trip.
type SourceName string

const (
	SourceGit    SourceName = "git"
	SourceGitHub SourceName = "github"
	SourceAgents SourceName = "agents"
)

// SourceState records what happened the last time one source was consulted.
// Err and Skipped are distinct: "asked and it failed" is a problem to show,
// "not asked" is a configuration the operator chose. RefreshedAt is when the
// reading drawn was taken, which for GitHub, read behind the board, may be
// minutes ago; zero on a source neither skipped nor failed is one not yet
// read, which is not one that found nothing.
type SourceState struct {
	Name        SourceName
	RefreshedAt time.Time
	Skipped     bool
	Err         error
}

// SetSource records the outcome of consulting one source, replacing whatever
// that source last reported. Sources refresh on independent cadences, so a
// board is amended one source at a time rather than rebuilt.
func (b *Board) SetSource(state SourceState) {
	for i := range b.Sources {
		if b.Sources[i].Name == state.Name {
			b.Sources[i] = state
			return
		}
	}
	b.Sources = append(b.Sources, state)
}

// Repo is one local repository and every branch cappy found in it. Err is set,
// and Branches left empty, when this specific repository could not be read —
// one awkward repository is routine in a workspace of any size and must not
// hide the rest.
type Repo struct {
	// Name is the repository's path relative to the workspace root, slash
	// separated: "acme/mario" where the root holds a level of owners,
	// "tasks-tg-18" where it is flat. It is one field rather than an owner and
	// a name because there is one workspace and it enumerates no members —
	// where a repository sits is observed, and a layout with exactly one level
	// above the repository is a convention of some roots, not of all of them.
	Name string
	Path string

	// Remote is the origin's owner/name, parsed from the remote URL. It is nil
	// for a repository with no usable origin, which is exactly the set of
	// repositories the GitHub source cannot say anything about.
	Remote *Remote

	// DefaultBranch is the branch other branches are measured against for
	// "merged" and "stale". Empty when it could not be determined, in which
	// case no branch is ever reported merged — a wrong prune suggestion is
	// worse than a missing one.
	DefaultBranch string

	Branches []Branch

	// PullRequests are the repository's open pull requests that no local
	// branch mirrors — a colleague's work, or the operator's own opened from
	// another machine. They are rows of their own because the board's question
	// is "what in my workspace wants me", and a review somebody is waiting on
	// wants the operator whether or not the branch is checked out here.
	//
	// Empty is not "there are none": with the GitHub source off or failing no
	// pull request is read at all, which the board reports through
	// SourceState rather than by drawing an empty remote.
	PullRequests []PullRequest

	Activity Activity

	Err error
}

// Slug is the name the board displays and groups rows by. It is no longer
// assembled from parts — a repository's name already is its place in the
// workspace — but it stays a method because every row, sort and filter in the
// board asks for it, and none of them should have to know that.
func (r Repo) Slug() string { return r.Name }

// Checkout is the branch in the repository's own working tree, or nil for a
// repository that has none: a bare one, or one with no commits yet.
//
// It is the branch a per-repository line is about, as opposed to the branches
// that merely exist as refs or live in linked worktrees. A detached HEAD
// counts — it is still what is checked out there — which is why this looks for
// the main worktree rather than for a named branch.
func (r Repo) Checkout() *Branch {
	for i := range r.Branches {
		if wt := r.Branches[i].Worktree; wt != nil && wt.Main {
			return &r.Branches[i]
		}
	}
	return nil
}

// Remote is a GitHub repository coordinate parsed off a git remote URL.
type Remote struct {
	Owner string
	Name  string
}

// Activity is a repository's recent commit history, one bucket per day, index
// 0 being the board's reference day and increasing into the past.
//
// The board renders this as a sparkline on a scale shared by every repository
// rather than one normalised per row. A per-row scale would make a repository
// with one commit a day look identical to one with forty, which is the whole
// question the column exists to answer.
type Activity struct {
	Commits []int
	Last    time.Time
}

// Total is the number of commits across the whole window.
func (a Activity) Total() int {
	total := 0
	for _, n := range a.Commits {
		total += n
	}
	return total
}

// Peak is the busiest single day in the window, used to derive the shared
// sparkline scale across every repository on the board.
func (a Activity) Peak() int {
	peak := 0
	for _, n := range a.Commits {
		if n > peak {
			peak = n
		}
	}
	return peak
}

// Branch is one line of work: a local ref, wherever it is checked out,
// whatever pull request it has, and whoever is currently writing to it.
type Branch struct {
	Name      string
	IsDefault bool

	// Head is the branch's tip. Zero for an unborn branch in a repository with
	// no commits yet, which is ordinary and not an error.
	Head Commit

	// Upstream is nil when the branch has no upstream configured at all, which
	// is a different fact from "configured but the remote ref is gone" — that
	// one is a non-nil Upstream with Gone set.
	Upstream *Upstream

	// Worktree is nil for a branch that exists as a ref but is not checked out
	// anywhere, so it has no working tree that could be dirty.
	Worktree *Worktree

	// Merged reports that this branch's work has already landed, so the local
	// ref is a leftover.
	//
	// It is set from either of two independent facts, because neither alone is
	// enough. Local containment — the tip being an ancestor of the default
	// branch — catches an ordinary merge but never a squashed one, since a
	// squash rewrites the commits and the branch shares nothing with the
	// default branch afterwards. A merged pull request catches the squash, but
	// only for a branch that ever had one.
	Merged bool

	PR     *PullRequest
	Agents []AgentSession
}

// Commit is the little of a commit the board shows.
type Commit struct {
	Subject string
	At      time.Time
}

// Upstream is how a branch compares to its configured tracking ref.
type Upstream struct {
	Ref    string
	Ahead  int
	Behind int
	// Gone reports an upstream that is configured but whose remote-tracking
	// ref no longer resolves — most often a branch deleted on merge, which
	// makes the local ref a leftover even when nothing else flags it.
	Gone bool
}

// Worktree is where a branch is checked out and what state that tree is in.
type Worktree struct {
	Path string
	// Main distinguishes the repository's own working tree from a linked
	// worktree added with `git worktree add`.
	Main bool
	// Dirty is the number of paths differing from HEAD, staged or not. A count
	// rather than a bool because "3 files" and "300 files" are different
	// invitations.
	//
	// DirtyKnown says whether that number was measured at all. Zero-and-known
	// is a clean tree; zero-and-unknown is a tree cappy could not read, and
	// the board must not draw the second as the first.
	Dirty      int
	DirtyKnown bool

	Locked bool
}

// PRState is where a pull request stands on the remote.
type PRState string

const (
	PROpen   PRState = "open"
	PRMerged PRState = "merged"
	PRClosed PRState = "closed"
)

// ReviewState is the aggregate review decision on an open pull request.
type ReviewState string

const (
	ReviewNone            ReviewState = ""
	ReviewRequired        ReviewState = "review required"
	ReviewApproved        ReviewState = "approved"
	ReviewChangesRequired ReviewState = "changes requested"
)

// CheckState is the aggregate status of a pull request's checks.
type CheckState string

const (
	CheckUnknown CheckState = ""
	CheckPending CheckState = "pending"
	CheckPassing CheckState = "passing"
	CheckFailing CheckState = "failing"
)

// PullRequest is the pull request whose head ref is this branch.
type PullRequest struct {
	Number int
	Title  string
	URL    string
	// HeadRef is the branch name on the remote, which is what attaches a pull
	// request to a local branch.
	HeadRef   string
	State     PRState
	Draft     bool
	Review    ReviewState
	Checks    CheckState
	UpdatedAt time.Time

	// Author is the login of whoever opened it, empty for an account GitHub
	// no longer resolves. It is what distinguishes the operator's own work
	// from a colleague's on a row that has no local branch to recognise.
	Author string

	// ReviewRequested reports that the authenticated user's own review is
	// requested. It counts a request addressed to the user directly and never
	// one addressed to a team: team membership is a second question cappy
	// does not ask, and inferring it would put a row in the operator's
	// "act" band on a guess.
	ReviewRequested bool
}

// Agent is the name a session's harness is launched and drawn by — "claude"
// for Claude Code — or the harness itself where no agent is named for it.
func (s AgentSession) Agent() string {
	if s.Harness == agentlog.HarnessClaudeCode {
		return "claude"
	}
	return string(s.Harness)
}

// Liveness is what cappy was able to learn about the process behind a
// session, and it is a tri-state for the same reason Worktree.DirtyKnown is a
// second field: a source that was not consulted is not a source that found
// nothing. A session cappy could not measure is reported unknown and drawn as
// such — never as a dead one, and never left off the row as if there were no
// session at all.
//
// A transcript's clock alone cannot tell a session thinking for ten minutes
// from one that exited nine minutes ago, so a measured session outranks the
// clock in both directions. The three states reach the operator as three
// words and three inks.
type Liveness int

const (
	// LivenessUnknown is a session nothing could be measured about: no
	// registry of running sessions to read, or one that is silent about this
	// agent. It is the zero value, so a source that says nothing says exactly
	// this.
	LivenessUnknown Liveness = iota
	// LivenessRunning is a session a live process is holding.
	LivenessRunning
	// LivenessDead is a session whose process is gone. The transcript stays on
	// disk, so this is the difference between a row still being worked and a
	// row whose agent exited and left its words behind.
	LivenessDead
)

// Label is the state's one word, which is also what the board prints. Liveness
// reaches the operator as a word and colour only reinforces it.
func (l Liveness) Label() string {
	switch l {
	case LivenessRunning:
		return "running"
	case LivenessDead:
		return "dead"
	default:
		return "unknown"
	}
}

// AgentSession is one local coding-agent session rooted at a working
// directory, when it last wrote to its transcript, and what cappy could learn
// about whether anything is still behind it.
//
// LastWrite is the only evidence available from the transcript alone, and it
// stays what the board falls back to: a session whose Live is LivenessUnknown
// is reported by when it last wrote, never as working or finished.
type AgentSession struct {
	// Identity is the kernel's: which harness wrote the session, and the id
	// it gave it.
	agentlog.Identity
	Path      string
	LastWrite time.Time

	// Live is what cappy measured about the process behind this session.
	Live Liveness

	// Dir is the working directory the session was started in, which may sit
	// below Path: an agent launched in a subdirectory of a checkout is still
	// that checkout's, but it is that subdirectory the operator wants to be in
	// to look at what it did. Empty when the session's own store does not say,
	// in which case Path is all cappy knows.
	Dir string

	// ConfigDir is the CLAUDE_CONFIG_DIR whose registry and transcripts hold
	// this session, so a resume line can reopen it under the same profile.
	// Empty for Codex and for the vendor default nobody configured.
	ConfigDir string

	// ContextTokens is how much context the session's last recorded turn
	// carried: prompt plus cache plus completion, as the transcript reports it.
	// Zero means "not known", which covers a session whose transcript records
	// no usage at all as well as one whose format cappy does not read.
	//
	// It is a count and never a proportion, because the number it would be a
	// proportion OF is not in the transcript. The context limit depends on the
	// model variant, and the transcript names a model family rather than a
	// variant, so anything that wants a percentage has to be told the limit by
	// whoever configured the agent. Storing a fraction here would be inventing
	// the denominator.
	ContextTokens int
}
