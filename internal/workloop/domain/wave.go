// Package domain holds the work loop's rules: what one wave may start, and
// what an implementing agent is asked to do.
//
// The pacing judgement is an integrating agent's, and which step chains into
// which is chain.go's. What lives here is the part that was arithmetic in a shell script and had no
// business being: how many agents may run at once, which of the planned items
// fit in that many slots, the prompt each one is handed, and what the pacing
// state between passes means. A number in a shell script is a number nothing
// can fail on.
package domain

import (
	"fmt"
	"math"
	"strings"
)

// Item is one line of the plan's machine-readable tail: the branch to cut, the
// lane it came from, and the request an implementing agent acts on. The
// orchestrator writes it; nothing here decides what it says.
type Item struct {
	Branch  string
	Lane    string
	Request string
}

// Refactor is an item whose branch type is refactor/: work nobody asked for,
// which outranks no other item and starts only while demand is low.
func (i Item) Refactor() bool { return strings.HasPrefix(i.Branch, "refactor/") }

// Task is the saved task the item's request opens by citing, as
// `Library task <id>`, and empty where it cites none. The orchestrator's
// definition says to open a library task's request that way; the line has no
// column for it, so an item that does not is ownerless and keeps the rotation.
func (i Item) Task() string {
	rest, ok := strings.CutPrefix(i.Request, "Library task ")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, " ")
	return strings.TrimRight(id, ",;:.")
}

// Subscription is what one reading said about one member of the rotation.
// It is this context's own value and deliberately not agentrun's Quota: all a
// wave needs to know is whether an account can still pay for a launch, and a
// type carrying windows and reset times would make the cap look like it
// depended on them.
//
// Spent is only ever true where something actually read the account. An
// unreadable quota is not a spent one — AGENTS.md's rule, and parking a
// subscription here would refuse work on strictly less evidence than the
// phrase match the reading exists to improve on.
//
// SessionLeft is the share of the 5-hour window still unspent, 0 to 1, and
// SessionKnown says whether anything read it: the quota floor's one input.
// Account is the address the subscription's login states, which an owned
// lane's floor is read against (OwnerFloor).
type Subscription struct {
	Name         string
	Account      string
	Spent        bool
	SessionKnown bool
	SessionLeft  float64
	// Owned is a person's stored token, which pays for their attributed
	// launches alone: OwnerFloor reads it, and the rotation-wide readings
	// (Floored, a spent rotation) do not, since no other lane may spend it.
	Owned bool
}

// Burn is how fast this machine has been spending, as the one number a pacing
// decision can actually be made from: the last five hours against this
// machine's own trailing median. Known is false where nothing could be read,
// which is not the same as an idle desk and must not pace like one.
type Burn struct {
	Known bool
	Ratio float64
}

const (
	// DefaultCap is two things, and they are the same number for one reason.
	// It is what answers when no burn could be read — the number the shell
	// held outright before any reading existed, and what one desk was observed
	// to keep up with. And it is the rate the median is assumed to have been
	// produced at, which is what makes the division below mean anything: a
	// machine spending at its own median is a machine running DefaultCap
	// agents, so half the median pays for twice as many.
	//
	// The assumption is the weak part and it is stated rather than hidden. It
	// is answerable to a reading nobody can take today: the usage endpoint
	// this account's organization has disabled. A window's own remaining
	// budget, once readable, replaces the anchor and not the shape.
	DefaultCap = 2
	// MaxCap bounds every answer, including one an operator hand-edited into a
	// boost file. An unbounded cap launches agents until the machine stops,
	// and the division below is unbounded above as the burn goes to zero: an
	// idle week reads as room for far more agents than one subscription's
	// window would survive.
	MaxCap = 8
)

// Capacity is how many agents one wave may run, and why.
//
// The reason travels with the number because both are reported: an operator
// reading "1" has no way to tell a rotation down to its last account from a
// machine that is simply busy, and those want different answers from them.
type Capacity struct {
	Agents int
	Reason string
}

// CapOf reports how many agents this wave may run at once.
//
// The burn decides it and the rotation only floors it. It was the other way
// around until 2026-09-22: one usable subscription meant one concurrent agent,
// counted with usable++, and the burn could only narrow that. Counting accounts was never a
// constraint anything enforced — agentrun hands every concurrent launch the
// first slot that is not resting and marks none of them busy — so the rule
// bounded throughput by a number that measured nothing about what the account
// could afford. One premium subscription and one standard one counted alike,
// which is exactly the distinction an operator buys a premium plan for.
//
// So the question is how much of a normal stretch is unspent, and the one
// number that answers it is the burn: the last five hours against this
// machine's own trailing median, the ratio `cappy-worker account show` draws. Spending at the median pays for DefaultCap
// agents, half the median pays for twice that, and half again as much as the
// median pays for one — which is where the HotBurn threshold went. It was a
// number a person chose, and the division says the same thing without one.
//
// A tier is not read anywhere here, deliberately. The burn is measured on this
// machine across every configured profile, so a bigger window shows up as a
// median this rule is already reading; what a tier would add is a ceiling for
// the window, and that is the endpoint reading DefaultCap's comment names.
//
// The rotation keeps one veto: a rotation whose every slot reads spent runs
// one agent, not a wave sized by a burn those slots cannot pay for.
func CapOf(subs []Subscription, burn Burn) Capacity {
	capacity := Capacity{Agents: DefaultCap, Reason: "no burn reading; the workstation default"}
	switch {
	case !burn.Known:
		// An unread burn is not an idle desk, and it must not pace like one:
		// the default is what a desk was observed to keep up with, not what an
		// empty five hours would have bought.
	case burn.Ratio <= 0:
		capacity = Capacity{
			Agents: MaxCap,
			Reason: "nothing spent in the last five hours; as wide as this machine goes",
		}
	default:
		capacity = Capacity{
			Agents: int(math.Round(DefaultCap / burn.Ratio)),
			Reason: fmt.Sprintf("the last five hours are %.2fx this machine's median", burn.Ratio),
		}
	}
	if len(subs) > 0 && spentRotation(subs) {
		// Every account the reading could see is spent, and a wave of nothing
		// is not what that buys: the rotation launches anyway rather than
		// refusing work on the strength of a reading, exactly as agentrun does
		// when every subscription is parked. What a spent rotation costs is
		// every slot but the first.
		capacity = Capacity{Agents: 1, Reason: "every subscription reads as spent; one agent anyway"}
	}
	if capacity.Agents < 1 {
		capacity.Agents = 1
	}
	if capacity.Agents > MaxCap {
		capacity.Agents = MaxCap
	}
	return capacity
}

// Boosted is the capacity under a live boost of n agents: n, whatever the burn
// said, because a boost is the operator with the budget in front of them and
// the burn is the loop's guess at a budget nobody stated. Until 2026-09-23 a
// boost was a ceiling over the burn, so a machine above its median ran one
// agent however wide the boost. What it does not outrank is a measured quota:
// a rotation reading entirely spent keeps the one agent CapOf gave it. MaxCap
// still bounds it.
func Boosted(c Capacity, n int, subs []Subscription) Capacity {
	if len(subs) > 0 && spentRotation(subs) {
		return c
	}
	return Capacity{Agents: min(max(n, 1), MaxCap), Reason: fmt.Sprintf("boosted to %d; the burn is not read", min(max(n, 1), MaxCap))}
}

// DefaultFloor is the share of a 5-hour window below which no new agent
// starts, where config.toml's [loop] quota_floor states none.
const DefaultFloor = 0.10

// Floored is c under the quota floor: no new agent where the best 5-hour
// window left in the rotation is below floor. It drains and does not kill —
// a zero starts nothing and stops nothing already running. A spent
// subscription has nothing left, whatever its session window reads.
//
// A boost does not lift it, which is why it applies after Boosted: a boost is
// the operator overruling the burn's guess, and the floor is not a guess. An
// unread window is not a spent one, so a floor that could be met by an
// account nobody could read leaves c deciding and says so.
func Floored(c Capacity, subs []Subscription, floor float64) Capacity {
	best, read, unread := 0.0, false, false
	for _, s := range subs {
		switch {
		case s.Owned:
		case s.Spent:
			read = true
		case s.SessionKnown:
			best, read = max(best, s.SessionLeft), true
		default:
			unread = true
		}
	}
	switch {
	case read && best >= floor:
		return c
	case !read || unread:
		return Capacity{Agents: c.Agents, Reason: c.Reason + "; the quota floor could not be read"}
	}
	return Capacity{Reason: fmt.Sprintf("5-hour quota at %.0f%%, below the %.0f%% floor", best*100, floor*100)}
}

// LaneMemory is what one new lane is budgeted, and MemoryReserve what the
// worker keeps for itself: a guess at an agent and its builds, not a
// measurement. The worker's 4 GB ran a whole wave on 2026-10-24 and thrashed
// until it lost its network.
const (
	LaneMemory    = 2 << 30
	MemoryReserve = 1 << 30
)

// MemoryFloored is c bounded by free memory: a lane starts only into
// LaneMemory above MemoryReserve, and a running one keeps its slot. Like the
// quota floor it drains and never kills, and it applies after a boost. An
// unread reading leaves c deciding, silently: a Mac's has no number the
// kernel stands behind, and no workstation's loop ran out of memory.
func MemoryFloored(c Capacity, running int, available uint64, known bool) Capacity {
	if !known {
		return c
	}
	room := 0
	if available > MemoryReserve {
		room = int((available - MemoryReserve) / LaneMemory)
	}
	if running+room >= c.Agents {
		return c
	}
	return Capacity{
		Agents: running + room,
		Reason: fmt.Sprintf("%.1f GiB free memory, room for %d more lane(s)", float64(available)/(1<<30), room),
	}
}

// OwnerFloor is whether a lane whose saved task owner owns may refill: only
// where owner's own subscription is measured at or above floor, because an
// attributed launch spends that subscription and no other (agentrun's
// OwnerWaiting). An empty Left is yes; otherwise it is why not, in words naming
// the owner. An unread window is said as unknown rather than read as spent or
// as room: the lane waits for a reading, not for a floor nobody measured.
func OwnerFloor(owner string, subs []Subscription, floor float64) (Left, string) {
	best, read, held := 0.0, false, false
	for _, s := range subs {
		if !strings.EqualFold(s.Account, owner) {
			continue
		}
		held = true
		switch {
		case s.Spent:
			read = true
		case s.SessionKnown:
			best, read = max(best, s.SessionLeft), true
		}
	}
	switch {
	case !held:
		return LeftOwnerSeatless, owner + " has no subscription in the rotation"
	case read && best >= floor:
		return "", ""
	case !read:
		return LeftOwnerUnmeasured, owner + "'s 5-hour quota could not be read"
	}
	return LeftOwnerFloored, fmt.Sprintf("%s's 5-hour quota at %.0f%%, below the %.0f%% floor", owner, best*100, floor*100)
}

// spentRotation reports whether every slot a reading could see is spent. A
// rotation cappy holds no readable token for is not spent — an unreadable
// quota never was — and those rows reach here unspent for that reason.
func spentRotation(subs []Subscription) bool {
	shared := false
	for _, s := range subs {
		if s.Owned {
			continue
		}
		if !s.Spent {
			return false
		}
		shared = true
	}
	return shared
}

// Tree is one worktree a lane's launch works in: the repository it was cut
// from, where it is, and the ref it started at.
type Tree struct {
	Repo Repository
	Dir  string
	From string
}

// Prompt is what an implementing agent is handed, and it is a rule rather than
// a string somebody formats at a call site: it is the whole of what that agent
// is told — it gets this, the repositories and their AGENTS.md, and nothing
// else — so the two bounds in it are load-bearing. The agent works in the
// worktrees cut for it and never a main checkout, and it opens pull requests
// and stops there, because merge order belongs to one actor and an implementer
// that merged its own work would be a lane deciding its own position.
//
// workDir is where the agent starts: the one worktree, or the fence directory
// holding one per repository in the lane's set.
func (i Item) Prompt(workDir string, trees []Tree) string {
	var where strings.Builder
	for _, t := range trees {
		where.WriteString("\n- " + t.Repo.Name + ": the worktree at " + t.Dir + ", cut from " + t.From +
			"; its main checkout at " + t.Repo.Checkout + " is never touched")
	}
	return "You are implementing one item from lane " + i.Lane +
		" of the workspace's PLAN, on branch " + i.Branch +
		", already cut in one worktree per repository the lane names:" + where.String() + "\n\n" +
		"You start in " + workDir + ". Read each repository's AGENTS.md first and follow it," +
		" including its definition of done. The item: " + i.Request + "\n\n" +
		"Work only in these worktrees. Never touch the main checkout of any repository" +
		" and never check out another branch. When the work is done and each repository's" +
		" own checks are green, commit, push the branch, and open one pull request per" +
		" repository you changed. Run every check in the foreground and wait for it:" +
		" this session ends when your turn does, so a check left running in the" +
		" background is work that is never committed. Do not merge any of them —" +
		" merge order belongs to the orchestrator. If the item turns out to need a" +
		" decision a person owns, say so in the pull request body and open it anyway."
}

// Slug is the flat spelling of a branch name, for the one place a wave needs a
// file rather than a ref. A lane branch is `lane/thing`, and a slash in a log
// or pid file name is a directory nobody created — which is how a wave once
// cut one branch, failed the redirection, and took the rest of the plan with
// it.
func (i Item) Slug() string { return strings.ReplaceAll(i.Branch, "/", "-") }
