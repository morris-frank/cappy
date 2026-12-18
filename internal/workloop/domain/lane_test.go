package domain_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

const planText = `2026-09-23T21:40Z — prose the orchestrator writes, skipped.

## Lane S — marks [morris-frank/cappy] (` + "`cmd/*/mark.go`" + `)

1. **ready** — something.

## Lane W — workspace lint [*] (` + "`mise.toml`" + `)
## Lane X — two repositories [morris-frank/cappy, acme/platform] (` + "`internal/**`" + `)
### Lane Y — no globs at all [acme/platform]
`

func TestALaneHeaderNamesOneRepositorySeveralOrAll(t *testing.T) {
	lanes, err := domain.ParseLanes(planText)
	if err != nil {
		t.Fatalf("ParseLanes() error = %v", err)
	}
	want := map[string][]string{
		"S": {"morris-frank/cappy"},
		"W": {domain.AllRepositories},
		"X": {"morris-frank/cappy", "acme/platform"},
		"Y": {"acme/platform"},
	}
	if len(lanes) != len(want) {
		t.Fatalf("parsed %d lanes, want %d: %+v", len(lanes), len(want), lanes)
	}
	for id, repos := range want {
		lane, ok := domain.LaneOf(lanes, id)
		if !ok || !slices.Equal(lane.Repos, repos) {
			t.Errorf("lane %s = %+v (found %v), want %q", id, lane, ok, repos)
		}
	}
	if _, ok := domain.LaneOf(lanes, "Lane S"); !ok {
		t.Error(`LAUNCH's lane column spelled "Lane S" is lane S`)
	}
}

// An absent set is an error and never cappy by default: a default would land
// every lane written before sets existed in cappy, silently, forever.
func TestAHeaderWithNoSetIsAnErrorAndNeverDefaultsToCappy(t *testing.T) {
	for name, header := range map[string]string{
		"no set":                "## Lane J — the loop (`internal/workloop/**`)",
		"an empty set":          "## Lane J — the loop [] (`internal/workloop/**`)",
		"a set only in globs":   "## Lane J — the loop (`internal/[ab]/**`)",
		"star beside a name":    "## Lane J — the loop [*, morris-frank/cappy]",
		"a path above the root": "## Lane J — the loop [../elsewhere]",
		"a second header":       "## Lane J — one [a]\n## Lane J — two [b]",
	} {
		if _, err := domain.ParseLanes(header); err == nil {
			t.Errorf("%s: ParseLanes(%q) succeeded, want a refusal", name, header)
		}
	}
	if _, err := domain.ParseLanes("## Lane J — the loop (`x`)"); !errors.Is(err, domain.ErrUnscoped) {
		t.Errorf("no set: error = %v, want ErrUnscoped", err)
	}
}

var members = []domain.Repository{
	{Name: "morris-frank/cappy", Checkout: "/code/acme-org/cappy"},
	{Name: "acme/platform", Checkout: "/code/acme/platform"},
	{Name: "acme/terraform", Checkout: "/code/acme/terraform"},
}

func TestARepositoryTheWalkDidNotFindRefusesTheLane(t *testing.T) {
	deny, _ := domain.ParseDenylist("")
	_, err := domain.Lane{ID: "S", Repos: []string{"mario"}}.Scope(deny, members)
	if !errors.Is(err, domain.ErrUnknownRepository) || !strings.Contains(err.Error(), "mario") {
		t.Fatalf("Scope() error = %v, want ErrUnknownRepository naming the guess it refused to make", err)
	}
}

func TestADeniedRepositoryInASetRefusesTheLane(t *testing.T) {
	deny, _ := domain.ParseDenylist("acme/terraform\n")
	_, err := domain.Lane{ID: "S", Repos: []string{"morris-frank/cappy", "acme/terraform"}}.Scope(deny, members)
	if !errors.Is(err, domain.ErrDenied) {
		t.Fatalf("Scope() error = %v, want ErrDenied", err)
	}
}

func TestStarInASetIsTheLaunchableSetAndANamedSetIsItself(t *testing.T) {
	deny, _ := domain.ParseDenylist("acme/terraform\n")
	all, err := domain.Lane{ID: "W", Repos: []string{domain.AllRepositories}}.Scope(deny, members)
	if err != nil {
		t.Fatalf("Scope(*) error = %v", err)
	}
	if !slices.Equal(all, members[:2]) {
		t.Errorf("Scope(*) = %+v, want every member but the denied one", all)
	}
	two, err := domain.Lane{ID: "X", Repos: []string{"acme/platform", "morris-frank/cappy", "acme/platform"}}.Scope(deny, members)
	if err != nil {
		t.Fatalf("Scope(named) error = %v", err)
	}
	if len(two) != 2 || two[0].Name != "acme/platform" || two[0].Checkout != "/code/acme/platform" {
		t.Errorf("Scope(named) = %+v, want each named member once, in the order written", two)
	}

	everything, _ := domain.ParseDenylist("acme\nmorris-frank\n")
	if _, err := (domain.Lane{ID: "W", Repos: []string{domain.AllRepositories}}).Scope(everything, members); err == nil {
		t.Error("a star over a workspace with nothing launchable scoped a lane to nowhere")
	}
}

// The line that on 2026-09-25 refused the whole PLAN and stopped every wave: a
// lane the orchestrator marked closed has nothing left to scope, so it is kept
// as closed rather than refusing the plan, and no item can be launched in it.
func TestAClosedLaneWithNoSetIsSkippedAndAnOpenOneStillRefuses(t *testing.T) {
	plan := "## Lane Fb — fetch configuration: closed (#539, #550).\n" +
		"## Lane G — done: closed\n" +
		"## Lane S — marks [morris-frank/cappy]\n"
	lanes, err := domain.ParseLanes(plan)
	if err != nil {
		t.Fatalf("ParseLanes() error = %v, want the closed lanes skipped", err)
	}
	if closed := domain.ClosedLanes(lanes); !slices.Equal(closed, []string{"Fb", "G"}) {
		t.Errorf("ClosedLanes() = %q, want Fb and G", closed)
	}
	for _, id := range []string{"Fb", "Lane G"} {
		if lane, ok := domain.LaneOf(lanes, id); ok {
			t.Errorf("LaneOf(%q) = %+v, want no header to scope an item by", id, lane)
		}
	}
	if _, ok := domain.LaneOf(lanes, "S"); !ok {
		t.Error("the open lane beside the closed ones was lost")
	}

	for _, open := range []string{
		"## Lane Fb — fetch configuration (#539, #550).",
		"## Lane Fb — closedown of fetch (`x`)",
	} {
		if _, err := domain.ParseLanes(open); !errors.Is(err, domain.ErrUnscoped) {
			t.Errorf("ParseLanes(%q) error = %v, want ErrUnscoped", open, err)
		}
	}
}

// A finished lane waiting for integration holds its own next items and no
// other lane's, though both are in one repository: merge order is the
// integrator's, and an empty slot behind every exit was the cost of holding more.
func TestAWaitingLaneHoldsOnlyItself(t *testing.T) {
	waiting := domain.WaitingFor([]string{"Lane S"})
	if !waiting.Holds("S") || !waiting.Holds("Lane S") || waiting.Holds("T") {
		t.Errorf("S waiting: holds S %v, T %v; want S only", waiting.Holds("S"), waiting.Holds("T"))
	}
	if domain.WaitingFor(nil).Holds("S") {
		t.Error("nothing waiting held a lane")
	}
}
