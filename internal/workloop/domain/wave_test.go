package domain_test

import (
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// The cap was the literal 2 in a shell script, then one agent per subscription
// with room, and is now the burn. The table is the whole of that decision:
// every row is a state the desk and the rotation can actually be in, and the
// rows that changed are the ones where an account count used to answer.
func TestTheCapIsTheBurnAndTheRotationOnlyFloorsIt(t *testing.T) {
	spent := func(names ...string) []domain.Subscription {
		subs := make([]domain.Subscription, 0, len(names))
		for _, n := range names {
			subs = append(subs, domain.Subscription{Name: n, Spent: true})
		}
		return subs
	}
	room := func(names ...string) []domain.Subscription {
		subs := make([]domain.Subscription, 0, len(names))
		for _, n := range names {
			subs = append(subs, domain.Subscription{Name: n})
		}
		return subs
	}
	burn := func(ratio float64) domain.Burn { return domain.Burn{Known: true, Ratio: ratio} }

	for _, tc := range []struct {
		name string
		subs []domain.Subscription
		burn domain.Burn
		want int
	}{
		{"nothing read at all is the workstation default", nil, domain.Burn{}, domain.DefaultCap},
		{"a burn nobody could read is not an idle desk", room("a"), domain.Burn{Ratio: 0.01}, domain.DefaultCap},
		{"spending at the median is the default", room("a"), burn(1), domain.DefaultCap},
		{"half the median pays for twice as many", room("a"), burn(0.5), 4},
		{"half again as much as the median is one agent", room("a"), burn(1.5), 1},
		{"running hot is still one agent", room("a"), burn(4), 1},
		{"an idle five hours is as wide as the machine goes", room("a"), burn(0), domain.MaxCap},
		{"a cold desk is clamped rather than unbounded", room("a"), burn(0.01), domain.MaxCap},
		// The rule this replaced answered 1, 3 and 2 to these three: the number
		// of accounts, which measured nothing about what any of them could
		// afford and counted a premium subscription as one agent.
		{"one account does not mean one agent", room("a"), burn(0.5), 4},
		{"three accounts do not mean three agents", room("a", "b", "c"), burn(1), domain.DefaultCap},
		{"one of three spent leaves the burn deciding", append(room("a", "b"), spent("c")...), burn(0.5), 4},
		{"every account spent still launches one", spent("a", "b"), burn(0.1), 1},
		{"every account spent outranks an idle desk", spent("a"), burn(0), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := domain.CapOf(tc.subs, tc.burn)
			if got.Agents != tc.want {
				t.Fatalf("agents = %d, want %d (%s)", got.Agents, tc.want, got.Reason)
			}
			if strings.TrimSpace(got.Reason) == "" {
				t.Fatal("a capacity with no reason leaves an operator unable to tell a spent rotation from a busy machine")
			}
		})
	}
}

// A tier is not a field anywhere in this package, and this is the test that
// says so on purpose rather than by omission: the same reading answers the
// same way whatever plan the accounts are on, because what a premium window
// buys shows up in the median the burn is measured against. A row for it would
// be state nothing produces — no reading cappy can take today reports a tier
// to the cap — which is the rule against modelling what nothing can emit.
func TestTheCapReadsNoSubscriptionTier(t *testing.T) {
	premium := []domain.Subscription{{Name: "team_max_20x"}}
	standard := []domain.Subscription{{Name: "pro"}}
	reading := domain.Burn{Known: true, Ratio: 0.5}

	if a, b := domain.CapOf(premium, reading), domain.CapOf(standard, reading); a.Agents != b.Agents {
		t.Fatalf("a name decided the cap: %d vs %d", a.Agents, b.Agents)
	}
}

// The prompt is the whole of what an implementing agent is told, so the two
// bounds in it are the test: a lane that touched the shared checkout would
// have every other lane's work in its diff, and a lane that merged itself
// would decide its own position in a sequence somebody else owns.
func TestThePromptBoundsTheAgentToItsWorktreeAndStopsAtTheRequest(t *testing.T) {
	item := domain.Item{Branch: "feat/thing", Lane: "C", Request: "do the thing"}
	prompt := item.Prompt("/w/fences/feat-thing", []domain.Tree{
		{Repo: domain.Repository{Name: "morris-frank/cappy", Checkout: "/w/morris-frank/cappy"}, Dir: "/w/fences/feat-thing/morris-frank/cappy", From: "origin/main"},
		{Repo: domain.Repository{Name: "acme/platform", Checkout: "/w/acme/platform"}, Dir: "/w/fences/feat-thing/acme/platform", From: "origin/trunk"},
	})

	for _, want := range []string{
		"/w/fences/feat-thing/morris-frank/cappy", "/w/fences/feat-thing/acme/platform", "origin/trunk",
		"feat/thing", "lane C", "do the thing", "AGENTS.md", "/w/morris-frank/cappy", "/w/acme/platform",
		"one pull request per repository",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt does not name %q:\n%s", want, prompt)
		}
	}
	if !strings.Contains(prompt, "Never touch the main checkout") {
		t.Error("an agent not told to stay in its worktree is one that edits the shared one")
	}
	if !strings.Contains(prompt, "Do not merge any") {
		t.Error("an implementer that merges its own work decides a sequence it does not own")
	}
}

// A headless agent's session ends with its turn, so a check it backgrounded to
// "commit once it finishes" never reaches the commit: on 2026-09-23 two lanes
// ended exactly so, each with eight uncommitted files and no pull request.
func TestThePromptKeepsTheChecksInTheForeground(t *testing.T) {
	prompt := domain.Item{Branch: "feat/thing", Lane: "C", Request: "do the thing"}.Prompt("/w", nil)
	if !strings.Contains(prompt, "in the foreground") {
		t.Errorf("an agent free to background its checks ends before it commits:\n%s", prompt)
	}
}

// A lane branch carries a slash and a file name cannot, which is how a wave
// once redirected a log into a directory nothing had created.
func TestASlugIsABranchNameAFileCanBeNamedAfter(t *testing.T) {
	if got := (domain.Item{Branch: "feat/workloop-wave"}).Slug(); got != "feat-workloop-wave" {
		t.Fatalf("slug = %q", got)
	}
}

// The floor drains the loop and does not kill it: a zero here starts nothing
// new and leaves whatever is running alone. The rows are the five states the
// rotation's 5-hour windows can be in, and the reason is part of the answer
// because "0 agent(s)" alone reads like a bug.
func TestTheQuotaFloorStartsNothingBelowItAndIsSilentUnread(t *testing.T) {
	left := func(share float64) domain.Subscription {
		return domain.Subscription{Name: "a", SessionKnown: true, SessionLeft: share}
	}
	wide := domain.Capacity{Agents: 4, Reason: "the burn"}
	boosted := domain.Boosted(wide, 6, []domain.Subscription{left(0.09)})

	for _, tc := range []struct {
		name   string
		c      domain.Capacity
		subs   []domain.Subscription
		want   int
		reason string
	}{
		{
			"met: the best window decides and the burn keeps its number", wide,
			[]domain.Subscription{left(0.05), left(0.60)},
			4, "the burn",
		},
		{
			"below: nothing new starts, and the reason carries both numbers", wide,
			[]domain.Subscription{left(0.09)},
			0, "5-hour quota at 9%, below the 10% floor",
		},
		{
			"unread: the cap decides as today and says the floor went unread", wide,
			[]domain.Subscription{{Name: "a"}},
			4, "the quota floor could not be read",
		},
		{
			"one unread beside one below is not a spent rotation", wide,
			[]domain.Subscription{left(0.05), {Name: "b"}},
			4, "the quota floor could not be read",
		},
		{
			"boosted and below: a boost does not lift the floor", boosted,
			[]domain.Subscription{left(0.09)},
			0, "below the 10% floor",
		},
		{
			"every subscription spent is nothing left, whatever its session reads",
			domain.CapOf([]domain.Subscription{{Name: "a", Spent: true, SessionKnown: true, SessionLeft: 0.8}}, domain.Burn{}),
			[]domain.Subscription{{Name: "a", Spent: true, SessionKnown: true, SessionLeft: 0.8}},
			0, "5-hour quota at 0%",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := domain.Floored(tc.c, tc.subs, domain.DefaultFloor)
			if got.Agents != tc.want {
				t.Fatalf("agents = %d, want %d (%s)", got.Agents, tc.want, got.Reason)
			}
			if !strings.Contains(got.Reason, tc.reason) {
				t.Fatalf("reason = %q, want it to say %q", got.Reason, tc.reason)
			}
		})
	}
}

// A person's stored token is room for their own lane alone: it neither keeps a
// spent shared rotation from reading as spent nor clouds the floor, and only
// the owner's floor reads it.
func TestAnOwnedSubscriptionIsNoRoomForTheRotation(t *testing.T) {
	burn := domain.Burn{Known: true, Ratio: 0.5}
	subs := []domain.Subscription{
		{Name: "shared", Spent: true},
		{Name: "ada@x", Account: "ada@x", Owned: true},
	}
	if c := domain.CapOf(subs, burn); c.Agents != 1 {
		t.Errorf("CapOf = %+v, want one agent: the shared rotation is spent", c)
	}
	if c := domain.CapOf(subs[1:], burn); c.Agents == 1 {
		t.Errorf("CapOf over an owned token alone = %+v, want the burn's cap", c)
	}
	open := domain.Capacity{Agents: 3}
	measured := []domain.Subscription{{Name: "shared", SessionKnown: true, SessionLeft: 0.5}, subs[1]}
	if c := domain.Floored(open, measured, domain.DefaultFloor); c != open {
		t.Errorf("Floored = %+v, want the unread owned token ignored", c)
	}
	if left, _ := domain.OwnerFloor("ada@x", subs, domain.DefaultFloor); left != domain.LeftOwnerUnmeasured {
		t.Errorf("OwnerFloor = %q, want ada's own token read as unmeasured", left)
	}
}

// Free memory bounds the wave the way the quota floor does: it drains and
// never kills. A 4 GB worker ran a whole wave on 2026-10-24, thrashed for
// hours and lost its network; a running lane holds its slot, and only the
// room above the reserve buys new ones.
func TestFreeMemoryBoundsNewLanesAndIsSilentUnread(t *testing.T) {
	const gib = 1 << 30
	wide := domain.Capacity{Agents: 6, Reason: "the burn"}
	for _, tc := range []struct {
		name      string
		running   int
		available uint64
		known     bool
		want      int
	}{
		{"room for every lane: the cap keeps its number and reason", 0, 32 * gib, true, 6},
		{"room for two beside one running", 1, domain.MemoryReserve + 2*domain.LaneMemory, true, 3},
		{"below the reserve: nothing new starts, nothing running stops", 2, gib / 2, true, 2},
		{"unread: the cap decides, as on a Mac", 0, 0, false, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := domain.MemoryFloored(wide, tc.running, tc.available, tc.known)
			if got.Agents != tc.want {
				t.Fatalf("Agents = %d (%q), want %d", got.Agents, got.Reason, tc.want)
			}
			if bounded := got.Agents < wide.Agents; bounded != strings.Contains(got.Reason, "free memory") {
				t.Errorf("reason %q does not say whether memory bounded it", got.Reason)
			}
		})
	}
}
