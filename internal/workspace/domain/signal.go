package domain

import (
	"fmt"
	"sort"
	"time"
)

// Band is how loudly a branch is asking for the operator, and it is the board's
// primary encoding: rows sort by band, so vertical position — the most
// accurately read visual encoding there is (Cleveland & McGill, "Graphical
// Perception", JASA 1984, rank 1: position along a common scale) — carries the
// thing that matters most. Colour sits at the bottom of that same hierarchy and
// has no small-to-large ordering at all, so on this board colour only ever
// reinforces a word that is already on the row. Remove every colour and the
// board still ranks correctly.
//
// The order is deliberate and the values are comparable: a higher Band sorts
// nearer the top.
type Band int

const (
	// BandQuiet is a branch with nothing to say.
	BandQuiet Band = iota
	// BandTidy is housekeeping the operator could do and nothing breaks if
	// they don't: a merged branch still sitting locally, a long-dead branch.
	BandTidy
	// BandWaiting is work that has left the operator's hands — a pull request
	// awaiting someone else's review, checks still running.
	BandWaiting
	// BandAct is work waiting on the operator specifically: uncommitted
	// changes, commits that never left the machine, an approved pull request
	// nobody has merged.
	BandAct
	// BandBlocked is work that has gone wrong and cannot proceed as it is:
	// failing checks, requested changes, an upstream that disappeared.
	BandBlocked
	// BandLive is a branch a coding agent wrote to moments ago. It sorts above
	// everything because it is the part of the board changing while the
	// operator reads it — not because it is the most urgent.
	BandLive
)

// Label is the band's one-word name, which is also what the board prints. A
// band always reaches the operator as a word, never as a colour alone.
func (b Band) Label() string {
	switch b {
	case BandLive:
		return "live"
	case BandBlocked:
		return "blocked"
	case BandAct:
		return "act"
	case BandWaiting:
		return "wait"
	case BandTidy:
		return "tidy"
	default:
		return "quiet"
	}
}

// SignalKind is one specific reason a branch is in the band it is in.
type SignalKind int

const (
	SignalAgentLive SignalKind = iota + 1
	SignalAgentRecent
	// SignalAgentDead is a session whose process is gone. It is a signal of its
	// own rather than a variant of SignalAgentRecent because the two are
	// different claims — "nothing has written for a while" against "there is
	// nothing left to write" — and the board must be able to give them
	// different ink.
	SignalAgentDead
	SignalChecksFailing
	SignalChangesRequested
	SignalUpstreamGone
	SignalDirty
	SignalUnpushed
	SignalReadyToMerge
	SignalBehind
	SignalAwaitingReview
	SignalChecksRunning
	SignalDraft
	SignalMerged
	SignalStale
	SignalNoPR
	// SignalReviewRequested and SignalPROpen belong to a pull request with no
	// local branch: the remote half of the board, where the only thing cappy
	// can say is what the pull request asks of the operator.
	SignalReviewRequested
	SignalPROpen
	SignalPRAuthor
)

// Band is the band this kind of signal puts a branch in.
func (k SignalKind) Band() Band {
	switch k {
	case SignalAgentLive:
		return BandLive
	case SignalChecksFailing, SignalChangesRequested, SignalUpstreamGone:
		return BandBlocked
	case SignalDirty, SignalUnpushed, SignalReadyToMerge, SignalBehind, SignalReviewRequested:
		return BandAct
	case SignalAwaitingReview, SignalChecksRunning, SignalDraft:
		return BandWaiting
	case SignalMerged, SignalStale:
		return BandTidy
	default:
		return BandQuiet
	}
}

// Signal is one reason, ready to render: a kind for the caller to colour by
// and a short text the operator reads.
type Signal struct {
	Kind SignalKind
	Text string
}

// Policy holds the thresholds that turn continuous facts — how long ago, how
// far behind — into the discrete signals the board shows. They live in one
// struct so the board's judgement is a value a test can vary, not a scatter of
// constants.
type Policy struct {
	// AgentLiveWithin is how recently an agent session must have written for
	// its branch to count as live.
	AgentLiveWithin time.Duration
	// AgentRecentWithin is how recently it must have written to be worth
	// mentioning at all.
	AgentRecentWithin time.Duration
	// StaleAfter is how long a branch with nothing else to say must have gone
	// without a commit before the board suggests it is finished with.
	StaleAfter time.Duration
}

// DefaultPolicy is the board's standing judgement.
//
// AgentLiveWithin is minutes rather than seconds because a session's file is
// written per turn, and a model thinking for two minutes has not stopped
// working. StaleAfter is deliberately long: a branch is not abandoned because
// it was quiet for a fortnight, and a board that cries stale is a board the
// operator learns to scroll past.
func DefaultPolicy() Policy {
	return Policy{
		AgentLiveWithin:   10 * time.Minute,
		AgentRecentWithin: 24 * time.Hour,
		StaleAfter:        30 * 24 * time.Hour,
	}
}

// Signals derives every reason branch wants attention, ordered by descending
// band so the first is always the one that set the branch's band.
//
// now is passed rather than read so the classification is a pure function of
// its inputs — the same board at the same instant always classifies the same
// way, in a test as in a live refresh.
func (b Branch) Signals(now time.Time, policy Policy) []Signal {
	var signals []Signal
	signals = append(signals, b.agentSignals(now, policy)...)
	signals = append(signals, b.worktreeSignals()...)
	signals = append(signals, b.upstreamSignals()...)
	signals = append(signals, b.pullRequestSignals()...)
	signals = append(signals, b.mergedSignals()...)
	signals = append(signals, b.staleSignals(signals, now, policy)...)

	sort.SliceStable(signals, func(i, j int) bool {
		return signals[i].Kind.Band() > signals[j].Kind.Band()
	})
	return signals
}

func signalf(kind SignalKind, format string, args ...any) []Signal {
	return []Signal{{Kind: kind, Text: fmt.Sprintf(format, args...)}}
}

// agentSignals reads the latest agent session on this branch.
//
// A measured session outranks the transcript's clock: a session that wrote
// a minute ago and then exited is not live, and one still running is live
// however long its model has been thinking. An unmeasured session falls
// back to what the transcript can support — when it last wrote — and says
// nothing about running or finished either way.
func (b Branch) agentSignals(now time.Time, policy Policy) []Signal {
	agent, ok := b.LatestAgent()
	if !ok {
		return nil
	}
	since := now.Sub(agent.LastWrite)
	switch {
	case agent.Live == LivenessRunning:
		return signalf(SignalAgentLive, "%s running", agent.Agent())
	case agent.Live == LivenessDead && since <= policy.AgentRecentWithin:
		return signalf(SignalAgentDead, "%s dead %s", agent.Agent(), ShortDuration(since))
	case agent.Live == LivenessDead:
		// Outside the window a dead session is history, not a signal.
		return nil
	case since <= policy.AgentLiveWithin:
		return signalf(SignalAgentLive, "%s writing", agent.Agent())
	case since <= policy.AgentRecentWithin:
		return signalf(SignalAgentRecent, "%s %s", agent.Agent(), ShortDuration(since))
	}
	return nil
}

// worktreeSignals reads the checked-out tree. An unmeasured tree says
// nothing. Reporting it clean would be a claim cappy has no evidence for, and
// the board's whole value is that its columns mean what they say.
func (b Branch) worktreeSignals() []Signal {
	if wt := b.Worktree; wt != nil && wt.DirtyKnown && wt.Dirty > 0 {
		return signalf(SignalDirty, "%d uncommitted", wt.Dirty)
	}
	return nil
}

// upstreamSignals reads the branch's remote tracking branch.
func (b Branch) upstreamSignals() []Signal {
	up := b.Upstream
	switch {
	case up == nil:
		return nil
	// A merged branch's upstream disappearing is expected — the remote
	// deleted it on squash-merge — not a problem, so Merged reports it
	// instead of the two colliding here in BandBlocked.
	case up.Gone && !b.Merged:
		return signalf(SignalUpstreamGone, "upstream gone")
	case up.Gone:
		return nil
	}
	var signals []Signal
	if up.Ahead > 0 {
		signals = append(signals, signalf(SignalUnpushed, "%d unpushed", up.Ahead)...)
	}
	if up.Behind > 0 {
		signals = append(signals, signalf(SignalBehind, "%d behind", up.Behind)...)
	}
	// Pushed, in sync, and no pull request yet is otherwise silent —
	// indistinguishable from a branch never pushed at all.
	if up.Ahead == 0 && up.Behind == 0 && b.PR == nil && !b.Merged && !b.IsDefault {
		signals = append(signals, signalf(SignalNoPR, "no PR yet")...)
	}
	return signals
}

// mergedSignals reports a branch whose work is already in the default
// branch, but never the default branch itself, which is trivially contained
// in itself and would otherwise be permanently prunable.
func (b Branch) mergedSignals() []Signal {
	if b.Merged && !b.IsDefault {
		return signalf(SignalMerged, "merged")
	}
	return nil
}

// staleSignals is the residual case, judged over every signal raised before
// it, and only ever says anything once nothing else has: a branch that is
// dirty, or has an open pull request, is not stale however old its last
// commit is. The default branch is never stale — a quiet main is a finished
// project, not an abandoned one.
func (b Branch) staleSignals(before []Signal, now time.Time, policy Policy) []Signal {
	if bandOf(before) != BandQuiet || b.IsDefault || b.Head.At.IsZero() {
		return nil
	}
	if age := now.Sub(b.Head.At); age >= policy.StaleAfter {
		return signalf(SignalStale, "stale %s", ShortDuration(age))
	}
	return nil
}

// pullRequestSignals reads the one pull request attached to this branch. A
// merged or closed pull request contributes nothing of its own: what matters
// then is that the local branch still exists, which Merged already says.
func (b Branch) pullRequestSignals() []Signal {
	pr := b.PR
	if pr == nil || pr.State != PROpen {
		return nil
	}

	signal := func(kind SignalKind, text string) Signal {
		return Signal{Kind: kind, Text: text}
	}

	switch pr.Checks {
	case CheckFailing:
		return []Signal{signal(SignalChecksFailing, fmt.Sprintf("#%d checks failing", pr.Number))}
	case CheckPending:
		return []Signal{signal(SignalChecksRunning, fmt.Sprintf("#%d checks running", pr.Number))}
	}

	if pr.Draft {
		return []Signal{signal(SignalDraft, fmt.Sprintf("#%d draft", pr.Number))}
	}

	switch pr.Review {
	case ReviewChangesRequired:
		return []Signal{signal(SignalChangesRequested, fmt.Sprintf("#%d changes requested", pr.Number))}
	case ReviewApproved:
		// Approved and not failing is the one pull-request state that is the
		// operator's move rather than a reviewer's, so it lands in BandAct
		// while every other open pull request waits.
		return []Signal{signal(SignalReadyToMerge, fmt.Sprintf("#%d ready to merge", pr.Number))}
	default:
		return []Signal{signal(SignalAwaitingReview, fmt.Sprintf("#%d in review", pr.Number))}
	}
}

// Signals is what an open pull request nothing mirrors locally asks of the
// operator. It is the whole of what a remote row can say: there is no working
// tree to be dirty, no upstream to be behind, and no commit of the operator's
// to be stale.
//
// Only a review requested of the operator personally reaches BandAct. Every
// other open pull request in the workspace is somebody else's move, and a
// board that ranked a colleague's failing checks as the operator's problem
// would be answering a question nobody asked.
func (p PullRequest) Signals() []Signal {
	if p.State != PROpen {
		return nil
	}

	var signals []Signal
	if p.ReviewRequested {
		signals = append(signals, Signal{
			Kind: SignalReviewRequested,
			Text: fmt.Sprintf("#%d review requested", p.Number),
		})
	} else {
		text := fmt.Sprintf("#%d open", p.Number)
		if p.Draft {
			text = fmt.Sprintf("#%d draft", p.Number)
		}
		signals = append(signals, Signal{Kind: SignalPROpen, Text: text})
	}

	// The author is the row's other half: on a branch row the operator knows
	// whose work it is because it is checked out on their machine, and on a
	// remote row nothing else says.
	if p.Author != "" {
		signals = append(signals, Signal{Kind: SignalPRAuthor, Text: "by " + p.Author})
	}
	return signals
}

// Band is the loudest band this pull request's signals reach.
func (p PullRequest) Band() Band { return bandOf(p.Signals()) }

// Band is the loudest band any of branch's signals reaches.
func (b Branch) Band(now time.Time, policy Policy) Band {
	return bandOf(b.Signals(now, policy))
}

// LatestAgent is the most recently active session on this branch, if any.
func (b Branch) LatestAgent() (AgentSession, bool) {
	var latest AgentSession
	found := false
	for _, agent := range b.Agents {
		if !found || agent.LastWrite.After(latest.LastWrite) {
			latest = agent
			found = true
		}
	}
	return latest, found
}

// Activity is when this branch last did anything at all — the later of its tip
// commit and its most recent agent write. It is what rows sort by inside a
// band, and it is why a branch an agent just touched outranks one whose last
// commit is a week old even though neither has committed today.
func (b Branch) Activity() time.Time {
	at := b.Head.At
	if agent, ok := b.LatestAgent(); ok && agent.LastWrite.After(at) {
		at = agent.LastWrite
	}
	return at
}

func bandOf(signals []Signal) Band {
	band := BandQuiet
	for _, s := range signals {
		if b := s.Kind.Band(); b > band {
			band = b
		}
	}
	return band
}

// Band is the loudest band any branch in the repository reaches. A repository
// cappy could not read is BandBlocked: an unreadable repository is a real
// problem with the workspace, not a quiet one.
func (r Repo) Band(now time.Time, policy Policy) Band {
	if r.Err != nil {
		return BandBlocked
	}
	band := BandQuiet
	for _, b := range r.Branches {
		if got := b.Band(now, policy); got > band {
			band = got
		}
	}
	for _, pr := range r.PullRequests {
		if got := pr.Band(); got > band {
			band = got
		}
	}
	return band
}

// SortBranches orders a repository's branches the way the board shows them:
// loudest band first, then most recently active, then by name so the order is
// total and a refresh never reshuffles two equal rows.
func SortBranches(branches []Branch, now time.Time, policy Policy) {
	sort.SliceStable(branches, func(i, j int) bool {
		return lessBranch(branches[i], branches[j], now, policy)
	})
}

func lessBranch(a, b Branch, now time.Time, policy Policy) bool {
	if ab, bb := a.Band(now, policy), b.Band(now, policy); ab != bb {
		return ab > bb
	}
	if aa, ba := a.Activity(), b.Activity(); !aa.Equal(ba) {
		return aa.After(ba)
	}
	return a.Name < b.Name
}

// SortRepos orders repositories the same way, by their loudest branch, then by
// their most recent commit, then by slug.
func SortRepos(repos []Repo, now time.Time, policy Policy) {
	sort.SliceStable(repos, func(i, j int) bool {
		a, b := repos[i], repos[j]
		if ab, bb := a.Band(now, policy), b.Band(now, policy); ab != bb {
			return ab > bb
		}
		if aa, ba := a.Activity.Last, b.Activity.Last; !aa.Equal(ba) {
			return aa.After(ba)
		}
		return a.Slug() < b.Slug()
	})
}

// Sort orders the whole board, repositories and the branches inside them.
func (b *Board) Sort(now time.Time, policy Policy) {
	for i := range b.Repos {
		SortBranches(b.Repos[i].Branches, now, policy)
	}
	SortRepos(b.Repos, now, policy)
}

// ShortDuration renders an age in the two characters a dense row can spare:
// "4m", "3h", "2d", "6w". Anything under a minute is "now", because a board
// that refreshes every few seconds cannot honestly distinguish finer than that.
func ShortDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 14*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dw", int(d.Hours()/(24*7)))
	default:
		return fmt.Sprintf("%dy", int(d.Hours()/(24*365)))
	}
}
