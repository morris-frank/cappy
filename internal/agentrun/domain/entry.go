package domain

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The rotation IS the subscription list. An Entry is one profile directory the
// operator configured, and its identity is the account that directory states
// it is logged in as — never the directory's name, and never a name somebody
// typed into a store. Two directories stating one account are one entry,
// because they spend one quota: before this type, one account under three
// drifting names was three rows of a board and three chances for the rotation
// to pick the spent one.

// MaxReadingAge is how old a measurement may be and still be fresh. A 5-hour
// window at full burn moves about five points in fifteen minutes, so a reading
// older than this could call a spent account fresh; a tighter bound would
// make every surface's read a request, and the usage endpoint budgets them.
// An older one is stale (Quota.AsOf): still ranked on, behind fresh ones.
const MaxReadingAge = 15 * time.Minute

// ReasonSpent is a window with nothing left, and ReasonExcluded an entry the
// operator's Pins leave out, beside ReasonNoSeat, ReasonSpendLimit and ReasonNoLogin.
const (
	ReasonSpent    = "spent"
	ReasonExcluded = "excluded"
)

// Profile is one configured directory and the account it states, empty where
// it states none — a directory the vendor CLI created and nobody logged in to.
// Unread is why the directory could not be asked, empty where it was.
type Profile struct {
	Dir     string
	Account string
	Unread  string
}

// Entry is one account in the rotation.
type Entry struct {
	// Name is derived from Account, so it is the same wherever it is read.
	Name    string
	Account string
	// Dir is the first configured directory stating Account, and the one a
	// launch runs under. Aliases are the later ones, collapsed into it.
	Dir     string
	Aliases []string
	// Quota is the reading as of now (Quota.AsOf), Known only where one holds.
	Quota Quota
	// Unmeasured is why Quota is not Known. It is never empty when it is not.
	Unmeasured string
	// Refused is a refusal still marked against this entry, zero otherwise.
	Refused Unavailable
	// Pin is PinFirst or PinLast where the operator's Pins place the entry,
	// and Excluded where they leave it out.
	Pin      string
	Excluded bool
	// Agent is "" for a Claude account and names the other agent for the
	// codex homes, which a launch falls back to only once every Claude entry
	// is out — so they are ordered after all of them, pinned or not.
	Agent string
	// Owner is set on a stored token's entry, whose attributed launches alone
	// it pays for, so it is no room for anybody else's.
	Owner string
	// Holder is whose seat the entry is, as Holders.Apply tells it, empty
	// where nobody can tell. It says whose quota card draws the entry and
	// restricts no launch: that is Owner, which a profile directory never has.
	Holder string
}

// Pins is the operator's word on the rotation, config.toml's [rotation], each
// list naming entries by name or account. It is applied after the measured
// order and never over a refusal: First and Last move a usable entry to either
// end, whatever its headroom — the account in use at the desk, kept for last —
// and Exclude leaves one out. It replaced editing CAPPY_CLAUDE_CONFIG_DIRS,
// which is where the operator logged in and not how they want it spent.
type Pins struct {
	First, Last, Exclude []string
}

const (
	PinFirst = "first"
	PinLast  = "last"
)

// Apply marks each entry the pins name.
func (p Pins) Apply(entries []Entry) []Entry {
	out := append([]Entry{}, entries...)
	for i, e := range out {
		switch {
		case names(p.Exclude, e.Name, e.Account):
			out[i].Excluded = true
		case names(p.First, e.Name, e.Account):
			out[i].Pin = PinFirst
		case names(p.Last, e.Name, e.Account):
			out[i].Pin = PinLast
		}
	}
	return out
}

// Excludes is whether the pins leave out the entry called name or account.
func (p Pins) Excludes(name, account string) bool { return names(p.Exclude, name, account) }

// Rank is where the pins place name or account: 0 first, 1 unpinned, 2 last.
func (p Pins) Rank(name, account string) int {
	return pinRank(p.Apply([]Entry{{Name: name, Account: account}})[0].Pin)
}

func pinRank(pin string) int {
	switch pin {
	case PinFirst:
		return 0
	case PinLast:
		return 2
	}
	return 1
}

func names(list []string, name, account string) bool {
	for _, n := range list {
		if n != "" && (strings.EqualFold(n, name) || strings.EqualFold(n, account)) {
			return true
		}
	}
	return false
}

// Holders is config.toml's [rotation.owners]: the address whose seat each
// entry named by name or account is, for those the rotation cannot tell — a
// codex home states no account, and a shared login's is nobody's own.
type Holders map[string]string

// Apply gives each entry its holder: a stored token's owner, else the
// operator's word, else the account a profile directory states. A codex home
// nobody named has none, which is nobody's seat rather than everybody's.
func (h Holders) Apply(entries []Entry) []Entry {
	out := append([]Entry{}, entries...)
	for i, e := range out {
		switch named := h.named(e); {
		case e.Owner != "":
			out[i].Holder = e.Owner
		case named != "":
			out[i].Holder = named
		case e.Agent == "":
			out[i].Holder = e.Account
		}
	}
	return out
}

func (h Holders) named(e Entry) string {
	for key, holder := range h {
		if names([]string{key}, e.Name, e.Account) {
			return holder
		}
	}
	return ""
}

// Measured is whether a reading, fresh or stale, stands behind this entry.
func (e Entry) Measured() bool { return e.Quota.Known() }

// Entries collapses profiles into one entry per account, in the order the
// first directory stating each was configured. A directory stating no account
// is an entry of its own, named after the directory, and honestly unmeasured.
func Entries(profiles []Profile) []Entry {
	var out []Entry
	index := map[string]int{}
	for _, p := range profiles {
		if p.Account != "" {
			if i, ok := index[strings.ToLower(p.Account)]; ok {
				out[i].Aliases = append(out[i].Aliases, p.Dir)
				continue
			}
			index[strings.ToLower(p.Account)] = len(out)
			out = append(out, Entry{Account: p.Account, Dir: p.Dir})
			continue
		}
		why := p.Unread
		if why == "" {
			why = "the directory states no account"
		}
		out = append(out, Entry{Dir: p.Dir, Unmeasured: why})
	}
	name(out)
	return out
}

// CodexEntries is one entry per codex home, in the order given, each named
// after its directory — a home states no account — and after its whole path
// where two share a directory name.
func CodexEntries(homes []string) []Entry {
	seen := map[string]int{}
	for _, home := range homes {
		seen[filepath.Base(home)]++
	}
	out := make([]Entry, 0, len(homes))
	for _, home := range homes {
		name := filepath.Base(home)
		if seen[name] > 1 {
			name = Nameify(home)
		}
		out = append(out, Entry{Name: name, Dir: home, Agent: "codex"})
	}
	return out
}

// name gives each entry the local part of its account, or the full address
// where two accounts share a local part — derived either way, so a name never
// drifts from the account it stands for.
func name(entries []Entry) {
	short := func(e Entry) string {
		if e.Account == "" {
			return Nameify(filepath.Base(e.Dir))
		}
		local, _, _ := strings.Cut(e.Account, "@")
		return Nameify(local)
	}
	seen := map[string]int{}
	for _, e := range entries {
		seen[short(e)]++
	}
	for i, e := range entries {
		entries[i].Name = short(e)
		if seen[entries[i].Name] > 1 {
			long := e.Account
			if long == "" {
				long = e.Dir
			}
			entries[i].Name = Nameify(long)
		}
	}
}

// Nameify keeps the letters and digits and spells everything else as one
// separator: the account's own words survive, and only what could not be a
// bare name goes.
func Nameify(stated string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(stated) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	return b.String()
}

// Unavailability is why this entry takes no launch now, and until when. A spend
// cap read off the usage endpoint is none: the spend only pays for turns past a spent
// window, which parks the entry as spent anyway. A spend limit the CLI refused
// with is a Refused like any other.
func (e Entry) Unavailability(now time.Time) (Unavailable, bool) {
	if e.Excluded {
		return Unavailable{Name: e.Name, Reason: ReasonExcluded}, true
	}
	if e.Refused.Reason != "" && now.Before(e.Refused.Until) {
		return e.Refused, true
	}
	if !e.Measured() {
		return Unavailable{}, false
	}
	if e.Quota.Spent() {
		return Unavailable{Name: e.Name, Reason: ReasonSpent, Until: e.Quota.SpentUntil()}, true
	}
	return Unavailable{}, false
}

// Headroom is what the constraining window has left. The spend is not counted:
// it is drawn on only once a window is spent.
func Headroom(q Quota) float64 { return q.Remaining() }

// MoreHeadroom is the rotation's one ordering rule: a measured quota before an
// unmeasured one, a fresh one before a stale one, and otherwise the more
// headroom first. Unmeasured stays behind because known room beats unknown
// room — but stays in, because an unread quota is not a spent one.
func MoreHeadroom(a, b Quota, now time.Time) bool {
	if a.Known() != b.Known() {
		return a.Known()
	}
	if fa, fb := a.Fresh(now), b.Fresh(now); fa != fb {
		return fa
	}
	return a.Known() && Headroom(a) > Headroom(b)
}

// Order splits entries into the ones a launch may take, best first, and the
// ones it skips with their reason. A pin outranks headroom, and the codex
// fallback comes last whatever either says.
func Order(entries []Entry, now time.Time) (usable, skipped []Entry) {
	for _, e := range entries {
		if _, out := e.Unavailability(now); out {
			skipped = append(skipped, e)
			continue
		}
		usable = append(usable, e)
	}
	sort.SliceStable(usable, func(i, j int) bool {
		if a, b := usable[i].Agent != "", usable[j].Agent != ""; a != b {
			return b
		}
		if a, b := pinRank(usable[i].Pin), pinRank(usable[j].Pin); a != b {
			return a < b
		}
		return MoreHeadroom(usable[i].Quota, usable[j].Quota, now)
	})
	return usable, skipped
}

// Ago is a duration as an age is said on a narrow line: minutes under an hour,
// hours and minutes under a day, days after.
func Ago(d time.Duration) string {
	d = d.Round(time.Minute)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d >= 48*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24+0.5))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
}
