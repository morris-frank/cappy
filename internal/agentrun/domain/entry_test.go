package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// The operator's own case on 2026-09-26: mara@ held under three directory
// names is one account, one quota, one entry.
func TestEntriesCollapseOneAccountUnderThreeNames(t *testing.T) {
	entries := domain.Entries([]domain.Profile{
		{Dir: "/p/mara", Account: "mara@acme.example"},
		{Dir: "/p/fraser", Account: "fraser@acme.example"},
		{Dir: "/p/mara-at-acme", Account: "mara@acme.example"},
		{Dir: "/p/team-default-claude-max-5x", Account: "Mara@Acme.example"},
	})
	if len(entries) != 2 {
		t.Fatalf("entries = %+v, want mara and fraser once each", entries)
	}
	if e := entries[0]; e.Name != "mara" || e.Dir != "/p/mara" || len(e.Aliases) != 2 {
		t.Fatalf("mara = %+v, want the first directory with two aliases", e)
	}
	if entries[1].Name != "fraser" {
		t.Fatalf("second = %+v", entries[1])
	}
}

func TestEntriesNameFromTheAccountNotTheDirectory(t *testing.T) {
	entries := domain.Entries([]domain.Profile{
		{Dir: "/p/work", Account: "mara@acme.example"},
		{Dir: "/p/home", Account: "mara@example.org"},
		{Dir: "/p/fresh"},
	})
	got := []string{entries[0].Name, entries[1].Name, entries[2].Name}
	want := []string{"mara-acme-example", "mara-example-org", "fresh"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("names = %v, want %v", got, want)
		}
	}
	if entries[2].Measured() || entries[2].Unmeasured == "" {
		t.Fatalf("an accountless directory must say why it is unmeasured: %+v", entries[2])
	}
}

func measured(session, weekly float64, spend domain.Spend, now time.Time) domain.Quota {
	return domain.Quota{ReadAt: now, Spend: spend, Windows: []domain.QuotaWindow{
		{Name: "five_hour", Kind: domain.QuotaSession, Utilization: session},
		{Name: "seven_day", Kind: domain.QuotaWeekly, Utilization: weekly, ResetsAt: now.Add(48 * time.Hour)},
	}}
}

// fraser at €10.87 of a €10 limit with its windows unspent: the spend limit
// only pays for turns past a spent window, so it alone takes nothing away. With
// the session window spent too, fraser waits for that window like anyone else.
func TestASpendCapAloneLeavesTheSubscriptionAvailable(t *testing.T) {
	now := time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)
	capped := domain.Spend{Used: 10.87, Limit: 10, Currency: "EUR"}
	e := domain.Entry{Name: "fraser", Quota: measured(0, 0.2, capped, now)}
	if u, out := e.Unavailability(now); out {
		t.Fatalf("Unavailability = %+v; a spend cap with room in every window is available", u)
	}
	if h := domain.Headroom(e.Quota); h != 0.8 {
		t.Fatalf("Headroom = %v, want the weekly window's 0.8, the spend not counted", h)
	}
	e.Quota = measured(1, 0.2, capped, now)
	if u, out := e.Unavailability(now); !out || u.Reason != domain.ReasonSpent {
		t.Fatalf("Unavailability = %+v, %v; want spent, waiting for its window", u, out)
	}
	if (domain.Spend{Used: 4, Limit: 0}).Capped() {
		t.Fatal("a spend with no stated limit is not capped")
	}
}

func TestOrderSkipsUnavailableAndRanksByHeadroom(t *testing.T) {
	now := time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)
	entries := []domain.Entry{
		{Name: "unread", Unmeasured: "not consulted"},
		{Name: "fraser", Quota: measured(0, 1.0, domain.Spend{Used: 10.87, Limit: 10}, now)},
		{Name: "mara", Quota: measured(0, 0.14, domain.Spend{Used: 29.7, Limit: 100}, now)},
		{Name: "milo", Quota: measured(0.11, 0.15, domain.Spend{Used: 4.01, Limit: 125}, now)},
		{
			Name: "seatless", Quota: measured(0, 0, domain.Spend{}, now),
			Refused: domain.Unavailable{Name: "seatless", Reason: domain.ReasonNoSeat, Until: now.Add(time.Hour)},
		},
		{Name: "near-cap", Quota: measured(0, 0, domain.Spend{Used: 95, Limit: 100}, now)},
	}
	usable, skipped := domain.Order(entries, now)
	names := func(es []domain.Entry) []string {
		var out []string
		for _, e := range es {
			out = append(out, e.Name)
		}
		return out
	}
	// The windows alone rank: near-cap's spend does not count against it.
	want := []string{"near-cap", "mara", "milo", "unread"}
	if got := names(usable); len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] {
		t.Fatalf("usable = %v, want %v", got, want)
	}
	if got := names(skipped); len(got) != 2 || got[0] != "fraser" || got[1] != "seatless" {
		t.Fatalf("skipped = %v, want fraser and seatless", got)
	}
}

// The operator's pin outranks the measurement and the measurement's refusal
// outranks the pin: milo, the account in use at the desk, is taken last
// though it has the most headroom; an excluded entry is skipped with its
// reason; and a pin cannot bring fraser's spend cap back.
func TestPinsApplyAfterTheMeasuredOrder(t *testing.T) {
	now := time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)
	entries := domain.Pins{
		First:   []string{"fraser"},
		Last:    []string{"Milo@acme.example"},
		Exclude: []string{"left-out"},
	}.Apply([]domain.Entry{
		{Name: "milo", Account: "milo@acme.example", Quota: measured(0.11, 0.15, domain.Spend{}, now)},
		{Name: "mara", Account: "mara@acme.example", Quota: measured(0.5, 0.5, domain.Spend{}, now)},
		{Name: "unread", Unmeasured: "not consulted"},
		{Name: "fraser", Quota: measured(0, 1.0, domain.Spend{Used: 10.87, Limit: 10}, now)},
		{Name: "left-out", Quota: measured(0, 0, domain.Spend{}, now)},
	})
	usable, skipped := domain.Order(entries, now)
	var got []string
	for _, e := range usable {
		got = append(got, e.Name+"/"+e.Pin)
	}
	if strings.Join(got, " ") != "mara/ unread/ milo/last" {
		t.Fatalf("usable = %v, want milo last whatever its headroom", got)
	}
	if len(skipped) != 2 || skipped[0].Name != "fraser" || skipped[1].Name != "left-out" {
		t.Fatalf("skipped = %+v, want fraser and left-out", skipped)
	}
	if u, _ := skipped[1].Unavailability(now); u.Reason != domain.ReasonExcluded || !u.Until.IsZero() {
		t.Fatalf("left-out = %+v, want excluded with no Until", u)
	}
}

// Every reason the rotation skips an entry is said in one closed set of words.
func TestUnavailableWords(t *testing.T) {
	for reason, want := range map[string]string{
		domain.ReasonNoSeat: "seatless", domain.ReasonSpendLimit: "spend-capped",
		domain.ReasonSpent: "spent", domain.ReasonExcluded: "excluded",
	} {
		if got := (domain.Unavailable{Reason: reason}).Word(); got != want {
			t.Errorf("%q = %q, want %q", reason, got, want)
		}
	}
}

func TestAgo(t *testing.T) {
	for d, want := range map[time.Duration]string{
		20 * time.Second: "0m", 2*time.Minute + 40*time.Second: "3m", 59 * time.Minute: "59m",
		90 * time.Minute: "1h30m", 9 * time.Hour: "9h", 50 * time.Hour: "2d",
	} {
		if got := domain.Ago(d); got != want {
			t.Errorf("Ago(%s) = %q, want %q", d, got, want)
		}
	}
}

// Known room beats unknown room, and room measured here and now beats room the
// desk read hours ago, however much more of it the desk saw.
func TestOrderPutsFreshBeforeStaleBeforeUnmeasured(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	stale := measured(0, 0, domain.Spend{}, now.Add(-2*time.Hour))
	stale.Source = domain.SourceDesk
	entries := []domain.Entry{
		{Name: "unread", Unmeasured: "not consulted"},
		{Name: "desk", Quota: stale},
		{Name: "fresh", Quota: measured(0.5, 0.5, domain.Spend{}, now)},
	}
	usable, _ := domain.Order(entries, now)
	if len(usable) != 3 || usable[0].Name != "fresh" || usable[1].Name != "desk" || usable[2].Name != "unread" {
		t.Fatalf("usable = %+v, want fresh, desk, unread", usable)
	}
}

// Every entry has a holder where one can be told: a stored token's owner, the
// operator's word for a name or account over what a profile states, the
// account a profile directory states, and nobody for a codex home nobody named.
// Owner, which restricts launches, is left as it was.
func TestHoldersSayWhoseSeatEachEntryIs(t *testing.T) {
	got := domain.Holders{"Home-2": "mara@acme.example", "shared@acme.example": "milo@acme.example"}.Apply([]domain.Entry{
		{Name: "ada@acme.example", Account: "ada@acme.example", Owner: "ada@acme.example"},
		{Name: "mara", Account: "mara@acme.example"},
		{Name: "shared", Account: "shared@acme.example"},
		{Name: "home-1", Agent: "codex"},
		{Name: "home-2", Agent: "codex"},
		{Name: "empty", Unmeasured: "the directory states no account"},
	})
	var holders []string
	for _, e := range got {
		holders = append(holders, e.Name+"="+e.Holder)
	}
	if want := "ada@acme.example=ada@acme.example mara=mara@acme.example shared=milo@acme.example home-1= home-2=mara@acme.example empty="; strings.Join(holders, " ") != want {
		t.Errorf("holders = %v, want %s", holders, want)
	}
	if got[1].Owner != "" || got[4].Owner != "" {
		t.Errorf("a holder made an owner: %+v", got)
	}
}
