package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

var now = time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return now.Add(-d) }

// branch builds a branch that is deliberately boring — committed an hour ago,
// checked out clean, no upstream — so each test can change exactly the one
// fact it is about.
func branch(mutate ...func(*domain.Branch)) domain.Branch {
	b := domain.Branch{
		Name:     "feat/x",
		Head:     domain.Commit{Subject: "work", At: ago(time.Hour)},
		Worktree: &domain.Worktree{Path: "/w"},
	}
	for _, m := range mutate {
		m(&b)
	}
	return b
}

func firstSignal(t *testing.T, b domain.Branch) domain.Signal {
	t.Helper()
	signals := b.Signals(now, domain.DefaultPolicy())
	if len(signals) == 0 {
		t.Fatalf("Signals() = none, want at least one")
	}
	return signals[0]
}

func TestSignals(t *testing.T) {
	tests := []struct {
		name string
		b    domain.Branch
		want domain.SignalKind
		band domain.Band
	}{
		{
			name: "an agent writing moments ago is live",
			b: branch(func(b *domain.Branch) {
				b.Agents = []domain.AgentSession{{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode}, LastWrite: ago(time.Minute)}}
			}),
			want: domain.SignalAgentLive,
			band: domain.BandLive,
		},
		{
			name: "an agent that wrote this morning is only recent",
			b: branch(func(b *domain.Branch) {
				b.Agents = []domain.AgentSession{{Identity: agentlog.Identity{Harness: agentlog.HarnessCodex}, LastWrite: ago(3 * time.Hour)}}
			}),
			want: domain.SignalAgentRecent,
			band: domain.BandQuiet,
		},
		{
			name: "an uncommitted working tree is the operator's move",
			b: branch(func(b *domain.Branch) {
				b.Worktree.Dirty, b.Worktree.DirtyKnown = 7, true
			}),
			want: domain.SignalDirty,
			band: domain.BandAct,
		},
		{
			name: "commits that never left the machine are the operator's move",
			b:    branch(func(b *domain.Branch) { b.Upstream = &domain.Upstream{Ahead: 2} }),
			want: domain.SignalUnpushed,
			band: domain.BandAct,
		},
		{
			name: "an upstream that disappeared blocks",
			b:    branch(func(b *domain.Branch) { b.Upstream = &domain.Upstream{Gone: true} }),
			want: domain.SignalUpstreamGone,
			band: domain.BandBlocked,
		},
		{
			name: "failing checks block",
			b: branch(func(b *domain.Branch) {
				b.PR = &domain.PullRequest{Number: 12, State: domain.PROpen, Checks: domain.CheckFailing}
			}),
			want: domain.SignalChecksFailing,
			band: domain.BandBlocked,
		},
		{
			name: "requested changes block",
			b: branch(func(b *domain.Branch) {
				b.PR = &domain.PullRequest{Number: 12, State: domain.PROpen, Review: domain.ReviewChangesRequired}
			}),
			want: domain.SignalChangesRequested,
			band: domain.BandBlocked,
		},
		{
			name: "approved and green is the operator's move, not a reviewer's",
			b: branch(func(b *domain.Branch) {
				b.PR = &domain.PullRequest{
					Number: 12, State: domain.PROpen,
					Review: domain.ReviewApproved, Checks: domain.CheckPassing,
				}
			}),
			want: domain.SignalReadyToMerge,
			band: domain.BandAct,
		},
		{
			name: "an open pull request nobody has reviewed is waiting on someone else",
			b: branch(func(b *domain.Branch) {
				b.PR = &domain.PullRequest{Number: 12, State: domain.PROpen, Review: domain.ReviewRequired}
			}),
			want: domain.SignalAwaitingReview,
			band: domain.BandWaiting,
		},
		{
			name: "a draft is waiting on its author, not on review",
			b: branch(func(b *domain.Branch) {
				b.PR = &domain.PullRequest{Number: 12, State: domain.PROpen, Draft: true}
			}),
			want: domain.SignalDraft,
			band: domain.BandWaiting,
		},
		{
			name: "a branch already in the default branch is only housekeeping",
			b:    branch(func(b *domain.Branch) { b.Merged = true }),
			want: domain.SignalMerged,
			band: domain.BandTidy,
		},
		{
			name: "a merged branch's deleted upstream is expected, not blocked",
			b: branch(func(b *domain.Branch) {
				b.Merged = true
				b.Upstream = &domain.Upstream{Gone: true}
			}),
			want: domain.SignalMerged,
			band: domain.BandTidy,
		},
		{
			name: "pushed, in sync, and no pull request yet is not silent",
			b:    branch(func(b *domain.Branch) { b.Upstream = &domain.Upstream{} }),
			want: domain.SignalNoPR,
			band: domain.BandQuiet,
		},
		{
			name: "a long-quiet branch with nothing else to say is stale",
			b: branch(func(b *domain.Branch) {
				b.Head.At = ago(90 * 24 * time.Hour)
			}),
			want: domain.SignalStale,
			band: domain.BandTidy,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := firstSignal(t, tt.b)
			if got.Kind != tt.want {
				t.Errorf("first signal kind = %v, want %v", got.Kind, tt.want)
			}
			if band := tt.b.Band(now, domain.DefaultPolicy()); band != tt.band {
				t.Errorf("Band() = %v, want %v", band.Label(), tt.band.Label())
			}
			if got.Text == "" {
				t.Error("signal text is empty; every signal must reach the operator as words, not colour alone")
			}
		})
	}
}

// The default branch is trivially contained in itself, so a naive "merged"
// check would mark main prunable in every repository on the board, forever.
func TestSignals_DefaultBranchIsNeverMergedOrStale(t *testing.T) {
	main := branch(func(b *domain.Branch) {
		b.Name = "main"
		b.IsDefault = true
		b.Merged = true
		b.Head.At = ago(365 * 24 * time.Hour)
	})

	for _, s := range main.Signals(now, domain.DefaultPolicy()) {
		if s.Kind == domain.SignalMerged || s.Kind == domain.SignalStale {
			t.Errorf("default branch reported %q; a quiet main is a finished project, not a leftover", s.Text)
		}
	}
}

// Stale is the residual signal: it means "nothing else to say and nothing has
// happened in a long time". A branch with an open pull request has plenty to
// say, however old its last commit is.
func TestSignals_StaleYieldsToEveryOtherSignal(t *testing.T) {
	old := branch(func(b *domain.Branch) {
		b.Head.At = ago(200 * 24 * time.Hour)
		b.PR = &domain.PullRequest{Number: 3, State: domain.PROpen, Review: domain.ReviewRequired}
	})

	for _, s := range old.Signals(now, domain.DefaultPolicy()) {
		if s.Kind == domain.SignalStale {
			t.Error("a branch with an open pull request was reported stale")
		}
	}
	if band := old.Band(now, domain.DefaultPolicy()); band != domain.BandWaiting {
		t.Errorf("Band() = %v, want wait", band.Label())
	}
}

// The first signal is what the row leads with, so it must be the one that set
// the band — not whichever rule happened to run first.
func TestSignals_LeadWithTheSignalThatSetTheBand(t *testing.T) {
	b := branch(func(b *domain.Branch) {
		b.Worktree.Dirty, b.Worktree.DirtyKnown = 2, true
		b.Upstream = &domain.Upstream{Ahead: 1}
		b.PR = &domain.PullRequest{Number: 9, State: domain.PROpen, Checks: domain.CheckFailing}
	})

	if got := firstSignal(t, b); got.Kind != domain.SignalChecksFailing {
		t.Errorf("first signal = %v, want the blocking one", got.Kind)
	}
	if n := len(b.Signals(now, domain.DefaultPolicy())); n != 3 {
		t.Errorf("Signals() returned %d signals, want all 3 reasons kept", n)
	}
}

// A merged or closed pull request says nothing on its own: what is actionable
// then is that the local branch survived it, which Merged already reports.
func TestSignals_ClosedPullRequestIsSilent(t *testing.T) {
	b := branch(func(b *domain.Branch) {
		b.PR = &domain.PullRequest{Number: 4, State: domain.PRMerged, Checks: domain.CheckFailing}
	})

	if band := b.Band(now, domain.DefaultPolicy()); band != domain.BandQuiet {
		t.Errorf("Band() = %v, want quiet for a branch whose pull request is already merged", band.Label())
	}
}

func TestSortBranches_BandThenRecency(t *testing.T) {
	branches := []domain.Branch{
		{Name: "quiet", Head: domain.Commit{At: ago(2 * time.Hour)}},
		{Name: "older-act", Head: domain.Commit{At: ago(9 * time.Hour)}, Upstream: &domain.Upstream{Ahead: 1}},
		{Name: "newer-act", Head: domain.Commit{At: ago(3 * time.Hour)}, Upstream: &domain.Upstream{Ahead: 1}},
		{
			Name: "live", Head: domain.Commit{At: ago(40 * 24 * time.Hour)},
			Agents: []domain.AgentSession{{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode}, LastWrite: ago(time.Minute)}},
		},
	}

	domain.SortBranches(branches, now, domain.DefaultPolicy())

	want := []string{"live", "newer-act", "older-act", "quiet"}
	for i, name := range want {
		if branches[i].Name != name {
			t.Fatalf("order = %v, want %v", names(branches), want)
		}
	}
}

// Equal rows must not swap places between refreshes, or a board that repaints
// every few seconds becomes unreadable.
func TestSortBranches_IsTotal(t *testing.T) {
	at := ago(time.Hour)
	branches := []domain.Branch{
		{Name: "c", Head: domain.Commit{At: at}},
		{Name: "a", Head: domain.Commit{At: at}},
		{Name: "b", Head: domain.Commit{At: at}},
	}

	domain.SortBranches(branches, now, domain.DefaultPolicy())

	for i, name := range []string{"a", "b", "c"} {
		if branches[i].Name != name {
			t.Fatalf("order = %v, want a,b,c for rows equal on every other key", names(branches))
		}
	}
}

// An agent writing to a branch that has not been committed to in weeks is
// still the most active thing on the board.
func TestBranchActivity_PrefersTheLaterOfCommitAndAgentWrite(t *testing.T) {
	b := branch(func(b *domain.Branch) {
		b.Head.At = ago(30 * 24 * time.Hour)
		b.Agents = []domain.AgentSession{
			{Identity: agentlog.Identity{Harness: agentlog.HarnessCodex}, LastWrite: ago(4 * time.Hour)},
			{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode}, LastWrite: ago(2 * time.Minute)},
		}
	})

	if got := b.Activity(); !got.Equal(ago(2 * time.Minute)) {
		t.Errorf("Activity() = %v, want the most recent agent write", got)
	}
	if agent, _ := b.LatestAgent(); agent.Harness != agentlog.HarnessClaudeCode {
		t.Errorf("LatestAgent() = %v, want the one that wrote last", agent.Harness)
	}
}

// A repository cappy cannot open is a real problem with the workspace. Ranking
// it quiet would sort it to the bottom, which is where an unreadable
// repository would then stay forever.
func TestRepoBand_UnreadableRepositoryIsBlocked(t *testing.T) {
	r := domain.Repo{Name: "o/n", Err: errFake}
	if band := r.Band(now, domain.DefaultPolicy()); band != domain.BandBlocked {
		t.Errorf("Band() = %v, want blocked", band.Label())
	}
}

var errFake = fakeErr{}

type fakeErr struct{}

func (fakeErr) Error() string { return "unreadable" }

func TestShortDuration(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{30 * time.Second, "now"},
		{5 * time.Minute, "5m"},
		{3 * time.Hour, "3h"},
		{50 * time.Hour, "2d"},
		{21 * 24 * time.Hour, "3w"},
		{800 * 24 * time.Hour, "2y"},
	}
	for _, tt := range tests {
		if got := domain.ShortDuration(tt.d); got != tt.want {
			t.Errorf("ShortDuration(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

func names(branches []domain.Branch) []string {
	out := make([]string, len(branches))
	for i, b := range branches {
		out[i] = b.Name
	}
	return out
}

// A pull request with nothing checked out locally reaches the operator's act
// band only when it is their review that is being waited on. Every other open
// pull request in the workspace is somebody else's move, and ranking a
// colleague's work as the operator's would make the band meaningless.
func TestRemotePullRequestBands(t *testing.T) {
	tests := []struct {
		name string
		pr   domain.PullRequest
		want domain.Band
	}{
		{
			"review requested of the operator",
			domain.PullRequest{Number: 1, State: domain.PROpen, ReviewRequested: true},
			domain.BandAct,
		},
		{
			"somebody else's open pull request",
			domain.PullRequest{Number: 2, State: domain.PROpen, Author: "ada"},
			domain.BandQuiet,
		},
		{
			"somebody else's failing checks are not the operator's move",
			domain.PullRequest{Number: 3, State: domain.PROpen, Checks: domain.CheckFailing},
			domain.BandQuiet,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.pr.Band(); got != tt.want {
				t.Errorf("Band = %v, want %v", got, tt.want)
			}
		})
	}
}

// A settled pull request says nothing: the work is over and this checkout
// never had it, so there is nothing for the operator to do about it.
func TestASettledRemotePullRequestHasNoSignals(t *testing.T) {
	pr := domain.PullRequest{Number: 4, State: domain.PRMerged, ReviewRequested: true}
	if got := pr.Signals(); len(got) != 0 {
		t.Errorf("Signals = %+v, want none", got)
	}
}

// The author is on the row because nothing else on it can say whose work it
// is — there is no worktree on this machine to recognise it by.
func TestARemotePullRequestNamesItsAuthor(t *testing.T) {
	pr := domain.PullRequest{Number: 5, State: domain.PROpen, Author: "ada"}

	var texts []string
	for _, s := range pr.Signals() {
		texts = append(texts, s.Text)
	}
	if got := strings.Join(texts, " "); !strings.Contains(got, "by ada") {
		t.Errorf("Signals = %q, want the author named", got)
	}
}

// A repository is as loud as the loudest thing in it, and a review waiting on
// the operator is one of those things whether or not a branch mirrors it.
func TestARepositoryIsAsLoudAsItsRemotePullRequests(t *testing.T) {
	repo := domain.Repo{
		Branches:     []domain.Branch{{Name: "main", IsDefault: true}},
		PullRequests: []domain.PullRequest{{Number: 6, State: domain.PROpen, ReviewRequested: true}},
	}
	if got := repo.Band(time.Now(), domain.DefaultPolicy()); got != domain.BandAct {
		t.Errorf("Band = %v, want act", got)
	}
}

// A measured session is the board's answer about liveness, and the
// transcript's clock is only what is left when nothing measured it. These
// three are the whole of that rule: the same LastWrite, three states, three
// different things said about the row.
func TestSignals_AMeasuredSessionOutranksTheTranscriptsClock(t *testing.T) {
	tests := []struct {
		name string
		live domain.Liveness
		want domain.SignalKind
		band domain.Band
		text string
	}{
		{
			name: "running",
			live: domain.LivenessRunning,
			want: domain.SignalAgentLive,
			band: domain.BandLive,
			text: "claude running",
		},
		{
			// The one that matters: a minute-old write with nothing behind it
			// used to reach the operator as "writing", at the top of the board.
			name: "dead",
			live: domain.LivenessDead,
			want: domain.SignalAgentDead,
			band: domain.BandQuiet,
			text: "claude dead 1m",
		},
		{
			name: "unknown",
			live: domain.LivenessUnknown,
			want: domain.SignalAgentLive,
			band: domain.BandLive,
			text: "claude writing",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := branch(func(b *domain.Branch) {
				b.Agents = []domain.AgentSession{
					{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode}, LastWrite: ago(time.Minute), Live: tc.live},
				}
			})

			got := firstSignal(t, b)
			if got.Kind != tc.want {
				t.Errorf("kind = %v, want %v", got.Kind, tc.want)
			}
			if got.Text != tc.text {
				t.Errorf("text = %q, want %q", got.Text, tc.text)
			}
			if band := b.Band(now, domain.DefaultPolicy()); band != tc.band {
				t.Errorf("band = %v, want %v", band.Label(), tc.band.Label())
			}
		})
	}
}

// A session that is running is live however long its model has been thinking,
// which is the other half of the rule above: the clock cannot demote it either.
func TestSignals_ARunningSessionIsLiveHoweverLongItHasBeenThinking(t *testing.T) {
	b := branch(func(b *domain.Branch) {
		b.Agents = []domain.AgentSession{
			{Identity: agentlog.Identity{Harness: agentlog.HarnessCodex}, LastWrite: ago(3 * time.Hour), Live: domain.LivenessRunning},
		}
	})

	if got := firstSignal(t, b); got.Kind != domain.SignalAgentLive {
		t.Errorf("kind = %v, want the live signal for a session a reading says is running", got.Kind)
	}
}

// A dead session that last wrote a fortnight ago is history. Reporting it
// would fill the board with rows whose only news is that something ended.
func TestSignals_ADeadSessionOutsideTheWindowSaysNothing(t *testing.T) {
	b := branch(func(b *domain.Branch) {
		b.Head.At = ago(2 * time.Hour)
		b.Upstream = nil
		b.Worktree = nil
		b.Agents = []domain.AgentSession{
			{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode}, LastWrite: ago(40 * time.Hour), Live: domain.LivenessDead},
		}
	})

	for _, s := range b.Signals(now, domain.DefaultPolicy()) {
		if s.Kind == domain.SignalAgentDead {
			t.Errorf("Signals() = %q, want nothing about a session dead since yesterday", s.Text)
		}
	}
}

// Every signal a branch raises, in the exact order and words the row prints:
// the append order of each step survives the stable sort inside a band, so a
// change to either reaches the operator and must reach this table first.
func TestSignals_ExactTextsAndOrder(t *testing.T) {
	sig := func(kind domain.SignalKind, text string) domain.Signal {
		return domain.Signal{Kind: kind, Text: text}
	}
	tests := []struct {
		name string
		b    domain.Branch
		want []domain.Signal
	}{
		{
			name: "an unmeasured tree says nothing however dirty it is",
			b:    branch(func(b *domain.Branch) { b.Worktree.Dirty = 7 }),
			want: nil,
		},
		{
			name: "dirty, unpushed and behind keep their append order inside one band",
			b: branch(func(b *domain.Branch) {
				b.Worktree.Dirty, b.Worktree.DirtyKnown = 2, true
				b.Upstream = &domain.Upstream{Ahead: 1, Behind: 4}
			}),
			want: []domain.Signal{
				sig(domain.SignalDirty, "2 uncommitted"),
				sig(domain.SignalUnpushed, "1 unpushed"),
				sig(domain.SignalBehind, "4 behind"),
			},
		},
		{
			name: "a recent agent sorts below the act band it was appended before",
			b: branch(func(b *domain.Branch) {
				b.Agents = []domain.AgentSession{{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode}, LastWrite: ago(3 * time.Hour)}}
				b.Upstream = &domain.Upstream{Ahead: 1}
			}),
			want: []domain.Signal{
				sig(domain.SignalUnpushed, "1 unpushed"),
				sig(domain.SignalAgentRecent, "claude 3h"),
			},
		},
		{
			name: "upstream gone blocks above an open pull request",
			b: branch(func(b *domain.Branch) {
				b.Upstream = &domain.Upstream{Gone: true}
				b.PR = &domain.PullRequest{Number: 8, State: domain.PROpen}
			}),
			want: []domain.Signal{
				sig(domain.SignalUpstreamGone, "upstream gone"),
				sig(domain.SignalAwaitingReview, "#8 in review"),
			},
		},
		{
			name: "merged and in sync is not waiting for a pull request",
			b: branch(func(b *domain.Branch) {
				b.Merged = true
				b.Upstream = &domain.Upstream{}
			}),
			want: []domain.Signal{sig(domain.SignalMerged, "merged")},
		},
		{
			name: "the default branch in sync is not waiting for a pull request",
			b: branch(func(b *domain.Branch) {
				b.IsDefault = true
				b.Upstream = &domain.Upstream{}
			}),
			want: nil,
		},
		{
			name: "no PR yet is quiet, so an old in-sync branch is also stale",
			b: branch(func(b *domain.Branch) {
				b.Head.At = ago(60 * 24 * time.Hour)
				b.Upstream = &domain.Upstream{}
			}),
			want: []domain.Signal{
				sig(domain.SignalStale, "stale 8w"),
				sig(domain.SignalNoPR, "no PR yet"),
			},
		},
		{
			name: "a branch quiet for less than the threshold is not stale",
			b:    branch(func(b *domain.Branch) { b.Head.At = ago(29 * 24 * time.Hour) }),
			want: nil,
		},
		{
			name: "a branch with no commit time is never stale",
			b:    branch(func(b *domain.Branch) { b.Head.At = time.Time{} }),
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.b.Signals(now, domain.DefaultPolicy())
			if len(got) != len(tt.want) {
				t.Fatalf("Signals() = %+v, want %+v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("Signals() = %+v, want %+v", got, tt.want)
				}
			}
		})
	}
}
