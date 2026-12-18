package app_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
	"github.com/morris-frank/cappy/internal/workloop/app"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

type plan []domain.Item

func (p plan) Items(context.Context) ([]domain.Item, error) { return p, nil }

type rotation []domain.Subscription

func (r rotation) Subscriptions(context.Context) ([]domain.Subscription, error) { return r, nil }

// pace is the burn reading the cap is now decided from. A Service with none
// is a burn nobody could read, which is DefaultCap and deliberately not zero.
type pace domain.Burn

func (p pace) Burn(context.Context) (domain.Burn, error) { return domain.Burn(p), nil }

type failingRotation struct{}

func (failingRotation) Subscriptions(context.Context) ([]domain.Subscription, error) {
	return nil, errors.New("the usage endpoint timed out")
}

// lanes is PLAN's headers; members is what the workspace walk found.
type lanes []domain.Lane

func (l lanes) Lanes(context.Context) ([]domain.Lane, error) { return l, nil }

type members []domain.Repository

func (m members) Members(context.Context) ([]domain.Repository, error) { return m, nil }

var project = domain.Repository{Name: "morris-frank/cappy", Checkout: "/w/morris-frank/cappy"}

type trees struct {
	mu       sync.Mutex
	existing map[string]bool // "repo branch"
	fenced   map[string]bool // branch: an earlier wave's trees are there
	refuse   map[string]bool
	cut      []string
}

func (t *trees) Exists(_ context.Context, repo domain.Repository, branch string) (bool, error) {
	return t.existing[repo.Name+" "+branch] || t.existing[branch], nil
}

func (t *trees) Create(_ context.Context, branch string, repos []domain.Repository) (string, []domain.Tree, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.refuse[branch] {
		return "", nil, errors.New("a checkout is already there")
	}
	t.cut = append(t.cut, branch)
	fence := filepath.Join("/w/fences", branch)
	var cut []domain.Tree
	for _, repo := range repos {
		cut = append(cut, domain.Tree{Repo: repo, Dir: filepath.Join(fence, repo.Name), From: "origin/main"})
	}
	if len(cut) == 1 {
		return cut[0].Dir, cut, nil
	}
	return fence, cut, nil
}

func (t *trees) Fenced(_ context.Context, branch string, repos []domain.Repository) (string, []domain.Tree, error) {
	fence := filepath.Join("/w/fences", branch)
	if !t.fenced[branch] {
		return fence, nil, nil
	}
	var found []domain.Tree
	for _, repo := range repos {
		found = append(found, domain.Tree{Repo: repo, Dir: filepath.Join(fence, repo.Name), From: "origin/main"})
	}
	if len(found) == 1 {
		return found[0].Dir, found, nil
	}
	return fence, found, nil
}

// open is the pull requests open, by branch; occupancy what each tree reads.
type open map[string]string

func (o open) Open(_ context.Context, _ domain.Tree, branch string) (string, error) {
	return o[branch], nil
}

func (open) Merged(context.Context, domain.Repository, string) (string, error) { return "", nil }

// landed is the pull requests merged, by branch, and none open.
type landed map[string]string

func (landed) Open(context.Context, domain.Tree, string) (string, error) { return "", nil }

func (l landed) Merged(_ context.Context, _ domain.Repository, branch string) (string, error) {
	return l[branch], nil
}

type occupancy domain.Occupancy

func (o occupancy) Occupancy(context.Context, string) (domain.Occupancy, error) {
	return domain.Occupancy(o), nil
}

type agents struct {
	mu      sync.Mutex
	ran     []app.Launch
	failing map[string]bool
}

func (a *agents) Run(_ context.Context, launch app.Launch) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ran = append(a.ran, launch)
	if a.failing[launch.Item.Branch] {
		return errors.New("the agent exited badly")
	}
	return nil
}

func item(branch string) domain.Item {
	return domain.Item{Branch: branch, Lane: "A", Request: "do " + branch}
}

func service(p plan, t *trees, a *agents, subs rotation) app.Service {
	return app.Service{
		Plan: p, Rotation: subs, Worktrees: t, Agents: a, Root: "/w", Deny: denylist(""),
		Lanes: lanes{{ID: "A", Repos: []string{project.Name}}}, Members: members{project},
	}
}

// The cap is what the wave is for. An item past it is not dropped and not
// failed: it waits, and the next pass sees it again.
func TestAWaveStartsNoMoreAgentsThanTheCapAndTheRestWait(t *testing.T) {
	tr, ag := &trees{}, &agents{}
	wave, err := service(plan{item("a"), item("b"), item("c")}, tr, ag, rotation{{Name: "one"}, {Name: "two"}}).
		Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if wave.Capacity.Agents != 2 {
		t.Fatalf("capacity = %d, want the two subscriptions with room", wave.Capacity.Agents)
	}
	if len(ag.ran) != 2 || len(wave.Started) != 2 {
		t.Fatalf("started %d agents and reported %d, want 2 and 2", len(ag.ran), len(wave.Started))
	}
	if len(wave.Skipped) != 1 || wave.Skipped[0].Item.Branch != "c" {
		t.Fatalf("skipped = %+v, want the third item waiting", wave.Skipped)
	}
	if len(tr.cut) != 2 {
		t.Fatalf("cut %d worktrees, want one per launch", len(tr.cut))
	}
}

// The plan is written by an agent reading a repository it does not hold a lock
// on, so a branch it names may already exist by the time a wave reads it.
// Cutting over it is how two agents come to share one working tree.
func TestAnItemWhoseBranchIsAlreadyThereIsSkippedAndNotCutOver(t *testing.T) {
	tr := &trees{existing: map[string]bool{"a": true}}
	ag := &agents{}
	wave, err := service(plan{item("a"), item("b")}, tr, ag, rotation{{Name: "one"}, {Name: "two"}}).
		Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 1 || ag.ran[0].Item.Branch != "b" {
		t.Fatalf("ran = %+v, want only the item whose branch was free", ag.ran)
	}
	if len(wave.Skipped) != 1 || !strings.Contains(wave.Skipped[0].Reason, "already exists") {
		t.Fatalf("skipped = %+v, want the existing branch said out loud", wave.Skipped)
	}
}

// A stalled lane is resumed where the earlier wave left it: in the trees it
// fenced, told the work there is its own, and cutting nothing new.
func TestAStalledLaneIsResumedInItsTreesAndCutsNothing(t *testing.T) {
	tr := &trees{existing: map[string]bool{"a": true}, fenced: map[string]bool{"a": true}}
	ag := &agents{}
	svc := service(plan{item("a")}, tr, ag, rotation{{Name: "one"}})
	svc.PullRequests, svc.Sessions = open{}, occupancy(domain.Vacant)
	wave, err := svc.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 1 || !wave.Started[0].Resumed || !strings.Contains(ag.ran[0].Prompt, "yours to keep") {
		t.Fatalf("ran = %+v, want one resumed launch told the work is its own", ag.ran)
	}
	if want := filepath.Join("/w/fences/a", project.Name); ag.ran[0].WorkDir != want || !slices.Equal(ag.ran[0].Repositories, []string{want}) {
		t.Errorf("launch in %q recording %v, want the fenced tree %q", ag.ran[0].WorkDir, ag.ran[0].Repositories, want)
	}
	if len(tr.cut) != 0 {
		t.Errorf("cut = %v, want nothing cut for a lane that is resumed", tr.cut)
	}

	svc.PullRequests = open{"a": "https://github.com/morris-frank/cappy/pull/1"}
	ag.ran = nil
	if wave, _ = svc.Run(context.Background(), false); len(ag.ran) != 0 || !strings.Contains(wave.Skipped[0].Reason, "open pull request") {
		t.Errorf("ran %d with skipped %+v, want an open pull request skipped", len(ag.ran), wave.Skipped)
	}
}

// One lane that cannot be cut used to take the rest of the plan with it,
// because the shell's `set -e` made a failed `git worktree add` the end of the
// pass. The slot it did not use goes back.
func TestAWorktreeThatCouldNotBeCutCostsNobodyElseTheirLaunch(t *testing.T) {
	tr := &trees{refuse: map[string]bool{"a": true}}
	ag := &agents{}
	wave, err := service(plan{item("a"), item("b"), item("c")}, tr, ag, rotation{{Name: "one"}, {Name: "two"}}).
		Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 2 {
		t.Fatalf("ran %d agents, want the refused lane's slot to go back to the next item", len(ag.ran))
	}
	if len(wave.Skipped) != 1 || !strings.Contains(wave.Skipped[0].Reason, "no worktree") {
		t.Fatalf("skipped = %+v, want the refusal reported", wave.Skipped)
	}
}

// An agent that exits badly has a run record saying so. A wave that failed
// with it would take the lanes that are fine down too.
func TestAFailedAgentIsReportedAndIsNotAFailedWave(t *testing.T) {
	ag := &agents{failing: map[string]bool{"a": true}}
	wave, err := service(plan{item("a"), item("b")}, &trees{}, ag, rotation{{Name: "one"}, {Name: "two"}}).
		Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v — one bad agent is not a failed wave", err)
	}
	if wave.Failed() != 1 {
		t.Fatalf("failed = %d, want the one agent that exited badly", wave.Failed())
	}
}

// The dry run is what the loop's pacing step reads. A number an operator
// cannot see before it is spent is a number they cannot pace against — so it
// has to answer without cutting anything or starting anything.
func TestADryRunDecidesTheWaveAndCutsAndStartsNothing(t *testing.T) {
	tr, ag := &trees{}, &agents{}
	// The burn and not the rotation is what makes this one agent: half again
	// as much as this machine's median is the point the cap reads one, and a
	// single subscription says nothing about width any more.
	svc := service(plan{item("a"), item("b"), item("c")}, tr, ag, rotation{{Name: "one"}})
	svc.Pace = pace{Known: true, Ratio: 1.5}
	wave, err := svc.Run(context.Background(), true)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if wave.Capacity.Agents != 1 || len(wave.Started) != 1 {
		t.Fatalf("capacity %d with %d started, want one of each", wave.Capacity.Agents, len(wave.Started))
	}
	if len(tr.cut) != 0 || len(ag.ran) != 0 {
		t.Fatalf("a dry run cut %d worktrees and started %d agents", len(tr.cut), len(ag.ran))
	}
}

// AGENTS.md: an unreadable quota is not a spent one. A usage endpoint that
// timed out must not narrow a wave, because that would refuse work on strictly
// less evidence than launching anyway.
func TestAReadingNobodyCouldTakeIsTheDefaultAndNotAnEmptyRotation(t *testing.T) {
	ag := &agents{}
	wave, err := app.Service{
		Plan: plan{item("a"), item("b"), item("c")}, Rotation: failingRotation{},
		Worktrees: &trees{}, Agents: ag, Root: "/w", Deny: denylist(""),
		Lanes: lanes{{ID: "A", Repos: []string{project.Name}}}, Members: members{project},
	}.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v — a reading that failed is not a wave that failed", err)
	}
	if wave.Capacity.Agents != domain.DefaultCap {
		t.Fatalf("capacity = %d, want the workstation default", wave.Capacity.Agents)
	}
}

// Every launch is handed the worktree it was cut, and the prompt names it.
// A prompt naming the shared checkout is how a lane edits everybody's tree.
func TestEveryLaunchIsToldTheWorktreeThatWasCutForIt(t *testing.T) {
	ag := &agents{}
	if _, err := service(plan{item("a")}, &trees{}, ag, rotation{{Name: "one"}}).Run(context.Background(), false); err != nil {
		t.Fatalf("Run: %v", err)
	}
	launch := ag.ran[0]
	if launch.WorkDir != filepath.Join("/w/fences", "a", project.Name) {
		t.Fatalf("workdir = %q", launch.WorkDir)
	}
	if !strings.Contains(launch.Prompt, launch.WorkDir) {
		t.Fatalf("the prompt does not name the worktree:\n%s", launch.Prompt)
	}
	// A lane's closing question has a reader in the tasks tab.
	if !launch.MayAsk {
		t.Errorf("a lane was launched unable to ask")
	}
}

// A wave that cannot cut a worktree or start an agent is a misconfiguration
// and not an empty pass: a caller handed an empty Wave back would read it as
// "there was nothing to do".
func TestAWaveWithNothingToLaunchWithRefusesRatherThanReportingAQuietPass(t *testing.T) {
	scoped := app.Service{Plan: plan{item("a")}, Root: "/w", Deny: denylist(""), Lanes: lanes{}, Members: members{}}
	if _, err := scoped.Run(context.Background(), false); err == nil {
		t.Fatal("expected a refusal")
	}
	unscoped := app.Service{Plan: plan{item("a")}, Root: "/w", Deny: denylist(""), Worktrees: &trees{}, Agents: &agents{}}
	if _, err := unscoped.Run(context.Background(), false); err == nil {
		t.Fatal("expected a refusal: a wave that cannot read PLAN's lane headers cannot scope a lane")
	}
}

// The ceiling bounds the agents a wave starts and not only the number it
// reports: it was applied after Run, so a real wave launched what the burn
// allowed and then said it had been bounded.
func TestTheCeilingBoundsTheLaunchesAndNotOnlyTheReport(t *testing.T) {
	tr, ag := &trees{}, &agents{}
	s := service(plan{item("a"), item("b"), item("c")}, tr, ag, rotation{{Name: "one"}})
	s.Pace, s.Ceiling = pace{Known: true, Ratio: 0}, 1
	wave, err := s.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 1 || wave.Capacity.Agents != 1 {
		t.Fatalf("started %d and reported %d under a ceiling of 1", len(ag.ran), wave.Capacity.Agents)
	}
}

// A live boost is the operator's number: the burn is not read against it, so
// a machine spending five times its median still runs the boost's agents.
func TestABoostIsTheNumberAndTheBurnIsNotRead(t *testing.T) {
	tr, ag := &trees{}, &agents{}
	s := service(plan{item("a"), item("b"), item("c"), item("d")}, tr, ag, rotation{{Name: "one"}})
	s.Pace, s.Boost = pace{Known: true, Ratio: 5}, 3
	wave, err := s.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 3 || !strings.Contains(wave.Capacity.Reason, "boost") {
		t.Fatalf("started %d (%q), want the boost's 3", len(ag.ran), wave.Capacity.Reason)
	}
}

// What a boost does not outrank is a measured quota: a rotation whose every
// account reads spent is below the quota floor, and starts nothing boosted or not.
func TestABoostDoesNotOutrankASpentRotation(t *testing.T) {
	tr, ag := &trees{}, &agents{}
	s := service(plan{item("a"), item("b")}, tr, ag, rotation{{Name: "one", Spent: true}})
	s.Boost = 3
	if _, err := s.Run(context.Background(), false); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 0 {
		t.Fatalf("started %d on a spent rotation, want none", len(ag.ran))
	}
}

// A lane over two repositories is one launch in two trees, each cut off its
// own repository under one branch, and the launch hands the run both of them.
func TestALaneOverTwoRepositoriesIsOneLaunchInATreePerRepository(t *testing.T) {
	platform := domain.Repository{Name: "acme/platform", Checkout: "/w/acme/platform"}
	tr, ag := &trees{}, &agents{}
	s := service(plan{{Branch: "feat/both", Lane: "X", Request: "do both"}}, tr, ag, rotation{{Name: "one"}})
	s.Lanes = lanes{{ID: "X", Repos: []string{project.Name, platform.Name}}}
	s.Members = members{project, platform}
	wave, err := s.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 1 || len(tr.cut) != 1 {
		t.Fatalf("ran %d agents over %d cuts, want one launch for the lane", len(ag.ran), len(tr.cut))
	}
	launch := ag.ran[0]
	want := []string{"/w/fences/feat/both/morris-frank/cappy", "/w/fences/feat/both/acme/platform"}
	if !slices.Equal(launch.Repositories, want) {
		t.Errorf("repositories = %q, want every tree the lane was cut", launch.Repositories)
	}
	if launch.WorkDir != "/w/fences/feat/both" {
		t.Errorf("workdir = %q, want the directory holding both trees", launch.WorkDir)
	}
	for _, name := range append(want, project.Checkout, platform.Checkout) {
		if !strings.Contains(launch.Prompt, name) {
			t.Errorf("the prompt does not name %s:\n%s", name, launch.Prompt)
		}
	}
	if len(wave.Started) != 1 || len(wave.Started[0].Scope) != 2 {
		t.Errorf("started = %+v, want the lane's two repositories reported", wave.Started)
	}
}

// A lane is refused, not guessed, when its header is missing, names a
// repository the walk did not find, or names a denied one — and the rest of
// the plan still launches.
func TestARefusedLaneIsSkippedWithItsReasonAndTheRestLaunch(t *testing.T) {
	terraform := domain.Repository{Name: "acme/terraform", Checkout: "/w/acme/terraform"}
	tr, ag := &trees{}, &agents{}
	s := service(plan{
		{Branch: "feat/unheaded", Lane: "Q", Request: "x"},
		{Branch: "feat/unknown", Lane: "U", Request: "x"},
		{Branch: "feat/denied", Lane: "D", Request: "x"},
		item("fine"),
	}, tr, ag, rotation{{Name: "one"}})
	s.Lanes = lanes{
		{ID: "A", Repos: []string{project.Name}},
		{ID: "U", Repos: []string{"mario"}},
		{ID: "D", Repos: []string{terraform.Name}},
	}
	s.Members, s.Deny = members{project, terraform}, denylist("acme/terraform\n")
	wave, err := s.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 1 || ag.ran[0].Item.Branch != "fine" {
		t.Fatalf("ran = %+v, want only the lane that scoped", ag.ran)
	}
	reasons := map[string]string{}
	for _, skip := range wave.Skipped {
		reasons[skip.Item.Branch] = skip.Reason
	}
	for branch, want := range map[string]string{
		"feat/unheaded": "no header for lane Q",
		"feat/unknown":  "not a repository the workspace walk found",
		"feat/denied":   domain.DenyFile,
	} {
		if !strings.Contains(reasons[branch], want) {
			t.Errorf("%s skipped with %q, want %q", branch, reasons[branch], want)
		}
	}
}

// A closed lane is said in the wave's notes, and an item naming it is refused
// as one whose lane has no header while the rest of the plan launches.
func TestAClosedLaneIsNotedAndAnItemNamingItIsRefused(t *testing.T) {
	tr, ag := &trees{}, &agents{}
	s := service(plan{{Branch: "feat/closed", Lane: "Fb", Request: "x"}, item("fine")}, tr, ag, rotation{{Name: "one"}})
	s.Lanes = lanes{{ID: "Fb", Closed: true}, {ID: "A", Repos: []string{project.Name}}}
	wave, err := s.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 1 || ag.ran[0].Item.Branch != "fine" {
		t.Fatalf("ran = %+v, want only the open lane", ag.ran)
	}
	if len(wave.Notes) != 1 || !strings.Contains(wave.Notes[0], "lane Fb") {
		t.Errorf("notes = %q, want the closed lane said", wave.Notes)
	}
	if len(wave.Skipped) != 1 || !strings.Contains(wave.Skipped[0].Reason, "no header for lane Fb") {
		t.Errorf("skipped = %+v, want the item refused for want of a header", wave.Skipped)
	}
}

// A branch already in any one repository of the set skips the whole lane.
func TestABranchAlreadyInOneRepositoryOfTheSetSkipsTheLane(t *testing.T) {
	platform := domain.Repository{Name: "acme/platform", Checkout: "/w/acme/platform"}
	tr := &trees{existing: map[string]bool{"acme/platform feat/both": true}}
	ag := &agents{}
	s := service(plan{{Branch: "feat/both", Lane: "X", Request: "x"}}, tr, ag, rotation{{Name: "one"}})
	s.Lanes, s.Members = lanes{{ID: "X", Repos: []string{project.Name, platform.Name}}}, members{project, platform}
	wave, err := s.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 0 || len(wave.Skipped) != 1 || !strings.Contains(wave.Skipped[0].Reason, "acme/platform") {
		t.Fatalf("ran %d, skipped %+v; want the lane skipped naming the repository", len(ag.ran), wave.Skipped)
	}
}

// The floor is read before any agent starts and drains the wave: every item
// waits, and the reason says which number stopped it. Floor is config.toml's.
func TestAWaveBelowTheQuotaFloorStartsNothingAndSaysWhy(t *testing.T) {
	tr, ag := &trees{}, &agents{}
	s := service(plan{item("a"), item("b")}, tr, ag, rotation{{Name: "one", SessionKnown: true, SessionLeft: 0.25}})
	s.Floor = 0.30
	wave, err := s.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 0 || len(wave.Skipped) != 2 || wave.Capacity.Reason != "5-hour quota at 25%, below the 30% floor" {
		t.Fatalf("started %d, skipped %d (%q)", len(ag.ran), len(wave.Skipped), wave.Capacity.Reason)
	}
}

// A mid-flight LAUNCH keeps the lines already started and appends new ones.
// The refill's dry run must read it as that: the kept line holds its slot and
// is not started again, and only the appended line fills what is free.
func TestAMidFlightLaunchStartsOnlyTheAppendedLines(t *testing.T) {
	tr, ag := &trees{existing: map[string]bool{"a": true}}, &agents{}
	svc := service(plan{item("a"), item("b"), item("c")}, tr, ag, rotation{{Name: "one"}, {Name: "two"}})
	svc.Occupied = []string{"a"}
	wave, err := svc.Run(context.Background(), true)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(wave.Started) != 1 || wave.Started[0].Item.Branch != "b" {
		t.Fatalf("started = %+v, want only the first appended line", wave.Started)
	}
	skipped := map[string]string{}
	for _, s := range wave.Skipped {
		skipped[s.Item.Branch] = s.Reason
	}
	if skipped["a"] != "already running under the supervisor" {
		t.Errorf("the kept line was skipped as %q, want it held as running", skipped["a"])
	}
	if !strings.HasPrefix(skipped["c"], "at capacity") {
		t.Errorf("the second appended line was skipped as %q, want it waiting on the slot a holds", skipped["c"])
	}
	if len(tr.cut) != 0 || len(ag.ran) != 0 {
		t.Fatalf("a dry run cut %d worktrees and started %d agents", len(tr.cut), len(ag.ran))
	}
}

// A refactor item outranks nothing: with one slot free the operator's item
// starts, though LAUNCH lists the refactor item first.
func TestAnOperatorItemOutranksARefactorItem(t *testing.T) {
	svc := service(plan{item("refactor/tidy"), item("feat/asked")}, &trees{}, &agents{}, rotation{{Name: "one"}})
	svc.Ceiling, svc.Demand, svc.Now = 1, quietNight(), func() time.Time { return night }
	wave, err := svc.Run(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(wave.Started) != 1 || wave.Started[0].Item.Branch != "feat/asked" {
		t.Fatalf("started = %+v, want the operator's item in the one slot", wave.Started)
	}
	if len(wave.Skipped) != 1 || wave.Skipped[0].Left != domain.LeftCapacity {
		t.Errorf("skipped = %+v, want the refactor item at capacity", wave.Skipped)
	}
}

// A refactor item starts into a free slot only while demand is low.
func TestARefactorItemStartsOnlyWhileDemandIsLow(t *testing.T) {
	for _, c := range []struct {
		name   string
		demand *domain.DemandFacts
		at     time.Time
		starts bool
	}{
		{"low", quietNight(), night, true},
		{"in the day", quietNight(), night.Add(-10 * time.Hour), true},
		{"unread", nil, night, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			svc := service(plan{item("refactor/tidy")}, &trees{}, &agents{}, nil)
			svc.Demand, svc.Now = c.demand, func() time.Time { return c.at }
			wave, err := svc.Run(context.Background(), true)
			if err != nil {
				t.Fatal(err)
			}
			if started := len(wave.Started) == 1; started != c.starts {
				t.Fatalf("started = %+v, want started %v", wave.Started, c.starts)
			}
			if !c.starts && (len(wave.Skipped) != 1 || wave.Skipped[0].Left != domain.LeftLowDemand) {
				t.Errorf("skipped = %+v, want it left for low demand only", wave.Skipped)
			}
		})
	}
}

// An item citing an idle library task is held as a refactor item is, and
// starts only while demand is low.
func TestAnIdleTasksItemStartsOnlyWhileDemandIsLow(t *testing.T) {
	idle := domain.Item{Branch: "research/chile", Lane: "A", Request: "Library task chile: inventory the data"}
	for _, c := range []struct {
		name   string
		demand *domain.DemandFacts
		starts bool
	}{
		{"low", quietNight(), true},
		{"unread", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			svc := service(plan{idle}, &trees{}, &agents{}, nil)
			svc.Tasks = library{tasks: []domain.SavedTask{{ID: "chile", Created: night.Add(-time.Hour), Idle: true}}}
			svc.Demand, svc.Now = c.demand, func() time.Time { return night }
			wave, err := svc.Run(context.Background(), true)
			if err != nil {
				t.Fatal(err)
			}
			if started := len(wave.Started) == 1; started != c.starts {
				t.Fatalf("started = %+v, want started %v", wave.Started, c.starts)
			}
			if !c.starts && (len(wave.Skipped) != 1 || wave.Skipped[0].Left != domain.LeftLowDemand) {
				t.Errorf("skipped = %+v, want it left for low demand only", wave.Skipped)
			}
		})
	}
}

// Somebody asked for an idle task and nobody for a refactor item, so with
// demand low an operator's item goes first, then the idle task's, then the
// refactor item, whatever order LAUNCH lists them in.
func TestAnIdleTasksItemStartsAfterTheOperatorsAndBeforeARefactor(t *testing.T) {
	idle := domain.Item{Branch: "research/chile", Lane: "A", Request: "Library task chile: inventory the data"}
	svc := service(plan{item("refactor/tidy"), idle, item("feat/asked")}, &trees{}, &agents{}, rotation{{Name: "one"}, {Name: "two"}})
	svc.Tasks = library{tasks: []domain.SavedTask{{ID: "chile", Created: night.Add(-time.Hour), Idle: true}}}
	svc.Ceiling, svc.Demand, svc.Now = 2, quietNight(), func() time.Time { return night }
	wave, err := svc.Run(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(wave.Started) != 2 || wave.Started[0].Item.Branch != "feat/asked" || wave.Started[1].Item.Branch != "research/chile" {
		t.Fatalf("started = %+v, want the operator's item, then the idle task's", wave.Started)
	}
	if len(wave.Skipped) != 1 || wave.Skipped[0].Item.Branch != "refactor/tidy" || wave.Skipped[0].Left != domain.LeftCapacity {
		t.Errorf("skipped = %+v, want the refactor item at capacity", wave.Skipped)
	}
}

var night = time.Date(2026, 10, 7, 23, 30, 0, 0, time.Local)

// quietNight is every demand fact read and quiet; Run supplies the cap.
func quietNight() *domain.DemandFacts {
	return &domain.DemandFacts{
		TasksRead: true, Refill: &domain.Refilled{}, Gate: &domain.Gate{},
		CeilingRead: true, RunningRead: true,
	}
}

// An attributed lane spends only its owner's subscription, so the refill waits
// on that subscription's floor alone: another owner's lane and a shared one
// refill against what each may spend, and the floored owner's stays queued
// saying whose subscription it waits for.
func TestALaneWaitsForItsOwnersSubscriptionAndNoOtherOwnersFloor(t *testing.T) {
	task := func(id, origin string, shared bool) domain.SavedTask {
		return domain.SavedTask{ID: id, Origin: savedtask.Origin(origin), Shared: shared}
	}
	tasked := func(branch, id string) domain.Item {
		return domain.Item{Branch: branch, Lane: "A", Request: "Library task " + id + " (hosted-team shape): do " + branch}
	}
	tr, ag := &trees{}, &agents{}
	s := service(plan{
		tasked("feat/mara", "maras-task"), tasked("feat/milo", "milos-task"),
		tasked("feat/team", "shared-task"), tasked("feat/nobody", "strangers-task"),
		tasked("feat/unread", "unread-task"),
	}, tr, ag, rotation{
		{Name: "mara", Account: "mara@acme.example", SessionKnown: true, SessionLeft: 0.05},
		{Name: "milo", Account: "Milo@acme.example", SessionKnown: true, SessionLeft: 0.60},
		{Name: "una", Account: "una@acme.example"},
	})
	s.Boost = domain.MaxCap
	s.Tasks = library{tasks: []domain.SavedTask{
		task("maras-task", "api:mara@acme.example", false),
		task("milos-task", "api:milo@acme.example", false),
		task("shared-task", "api:mara@acme.example", true),
		task("strangers-task", "api:stranger@acme.example", false),
		task("unread-task", "api:una@acme.example", false),
	}}
	wave, err := s.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	var ran []string
	for _, l := range ag.ran {
		ran = append(ran, l.Item.Branch)
	}
	slices.Sort(ran)
	if !slices.Equal(ran, []string{"feat/milo", "feat/team"}) {
		t.Fatalf("started %v; want milo's lane and the shared one", ran)
	}
	want := map[string]domain.Left{
		"feat/mara":   domain.LeftOwnerFloored,
		"feat/nobody": domain.LeftOwnerSeatless,
		"feat/unread": domain.LeftOwnerUnmeasured,
	}
	for _, skipped := range wave.Skipped {
		if want[skipped.Item.Branch] != skipped.Left {
			t.Errorf("%s left %q, want %q", skipped.Item.Branch, skipped.Left, want[skipped.Item.Branch])
		}
		if !strings.Contains(skipped.Reason, "@acme.example") {
			t.Errorf("%s's reason %q names no owner", skipped.Item.Branch, skipped.Reason)
		}
	}
	if len(wave.Skipped) != len(want) {
		t.Fatalf("skipped %+v", wave.Skipped)
	}
}

// A library task marked done is not relaunched from a plan written before the
// mark, though GitHub was never asked whether its branch merged.
func TestALaneWhoseLibraryTaskIsDoneIsNotRelaunched(t *testing.T) {
	tasked := func(branch, id string) domain.Item {
		return domain.Item{Branch: branch, Lane: "A", Request: "Library task " + id + ": do " + branch}
	}
	tr, ag := &trees{}, &agents{}
	s := service(plan{tasked("feat/done", "done-task"), tasked("feat/open", "open-task")}, tr, ag, nil)
	s.Boost = domain.MaxCap
	s.Tasks = library{tasks: []domain.SavedTask{
		{ID: "done-task", PullRequest: "https://github.com/morris-frank/cappy/pull/1204"},
		{ID: "open-task"},
	}}
	wave, err := s.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 1 || ag.ran[0].Item.Branch != "feat/open" {
		t.Fatalf("ran %+v; want only the open task's lane", ag.ran)
	}
	if len(wave.Skipped) != 1 || wave.Skipped[0].Left != domain.LeftMerged ||
		!strings.Contains(wave.Skipped[0].Reason, "pull/1204") {
		t.Fatalf("skipped %+v; want the done lane left as merged, naming its pull request", wave.Skipped)
	}
}

// The operator's lane spends this machine's profiles, whatever account each
// is, so their own login's quota unread is no reason for it to wait.
func TestTheOperatorsLaneSpendsTheRotationAndNotTheirAccount(t *testing.T) {
	tr, ag := &trees{}, &agents{}
	s := service(plan{
		{Branch: "feat/mine", Lane: "A", Request: "Library task my-task (hosted-team shape): do it"},
	}, tr, ag, rotation{
		{Name: "milo", Account: "milo@acme.example", SessionKnown: true, SessionLeft: 0.80},
		{Name: "mara", Account: "mara@acme.example"},
	})
	s.Operator = "Mara@acme.example"
	s.Tasks = library{tasks: []domain.SavedTask{{ID: "my-task", Origin: savedtask.Origin("api:mara@acme.example")}}}
	wave, err := s.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 1 || len(wave.Skipped) != 0 {
		t.Fatalf("ran %d, skipped %+v; want the operator's lane started", len(ag.ran), wave.Skipped)
	}
}

// github is the pull requests by "repo branch": merged, open, or a question
// nobody could ask.
type github struct{ merged, open, fail map[string]string }

func (g github) Open(_ context.Context, t domain.Tree, branch string) (string, error) {
	return g.answer(g.open, t.Repo, branch)
}

func (g github) Merged(_ context.Context, repo domain.Repository, branch string) (string, error) {
	return g.answer(g.merged, repo, branch)
}

func (g github) answer(m map[string]string, repo domain.Repository, branch string) (string, error) {
	if why := g.fail[repo.Name+" "+branch]; why != "" {
		return "", errors.New(why)
	}
	return m[repo.Name+" "+branch], nil
}

// finisher is the library's done mark; done are the tasks another pull
// request already finished.
type finisher struct {
	marked []string
	done   map[string]bool
}

func (f *finisher) FinishTask(_ context.Context, id, pullRequest string) error {
	if f.done[id] {
		return app.ErrDoneElsewhere
	}
	f.marked = append(f.marked, id+" "+pullRequest)
	return nil
}

// An integrated lane whose pull requests merged marks the one library task it
// cites, by the merged pull request. A task several items cite, a lane half
// merged, one GitHub could not be asked about, and a lane not integrated mark
// nothing; one done by another pull request is said, not failed.
func TestAnIntegratedLaneMarksItsMergedTask(t *testing.T) {
	other := domain.Repository{Name: "acme/platform", Checkout: "/w/acme/platform"}
	tasked := func(branch, lane, id string) domain.Item {
		return domain.Item{Branch: branch, Lane: lane, Request: "Library task " + id + ": do " + branch}
	}
	s := app.Service{
		Plan: plan{
			tasked("feat/one", "A", "one"), tasked("feat/two", "B", "two"),
			tasked("feat/shared-a", "A", "shared"), tasked("feat/shared-b", "A", "shared"),
			tasked("feat/half", "B", "half"), tasked("feat/unasked", "A", "unasked"),
			tasked("feat/elsewhere", "A", "elsewhere"), tasked("feat/later", "A", "later"),
			tasked("feat/marked", "A", "marked"),
		},
		Lanes:   lanes{{ID: "A", Repos: []string{project.Name}}, {ID: "B", Repos: []string{project.Name, other.Name}}},
		Members: members{project, other}, Root: "/w", Deny: denylist(""),
		Tasks: library{tasks: []domain.SavedTask{
			{ID: "one"},
			{ID: "two"},
			{ID: "shared"},
			{ID: "half"},
			{ID: "unasked"},
			{ID: "elsewhere"},
			{ID: "later"},
			{ID: "marked", PullRequest: "https://github.com/morris-frank/cappy/pull/9"},
		}},
		PullRequests: github{
			merged: map[string]string{
				"morris-frank/cappy feat/one":       "https://github.com/morris-frank/cappy/pull/1",
				"acme/platform feat/two":            "https://github.com/acme/platform/pull/2",
				"morris-frank/cappy feat/shared-a":  "https://github.com/morris-frank/cappy/pull/3",
				"morris-frank/cappy feat/half":      "https://github.com/morris-frank/cappy/pull/4",
				"morris-frank/cappy feat/elsewhere": "https://github.com/morris-frank/cappy/pull/5",
				"morris-frank/cappy feat/later":     "https://github.com/morris-frank/cappy/pull/6",
				"morris-frank/cappy feat/marked":    "https://github.com/morris-frank/cappy/pull/9",
			},
			open: map[string]string{"acme/platform feat/half": "https://github.com/acme/platform/pull/7"},
			fail: map[string]string{"morris-frank/cappy feat/unasked": "rate limited"},
		},
	}
	f := &finisher{done: map[string]bool{"elsewhere": true}}
	said := strings.Join(s.FinishMerged(context.Background(), []string{
		"feat/one", "feat/two", "feat/shared-a", "feat/half", "feat/unasked", "feat/elsewhere", "feat/marked",
	}, f), "\n")
	want := []string{"one https://github.com/morris-frank/cappy/pull/1", "two https://github.com/acme/platform/pull/2"}
	if !slices.Equal(f.marked, want) {
		t.Fatalf("marked %q, want %q\n%s", f.marked, want, said)
	}
	for _, words := range []string{"rate limited", "pull/7", "already done by another pull request", "2 plan items"} {
		if !strings.Contains(said, words) {
			t.Errorf("said nothing with %q:\n%s", words, said)
		}
	}
}

func TestPlainWordsTakesOutPLANsLabels(t *testing.T) {
	for in, want := range map[string]string{
		"Lane Fb (fetch configuration) - done":        "fetch configuration - done",
		"Dz8 fetch config - done":                     "fetch config - done",
		"menu bar icon (Cw-M3) - blocked; after Sg5?": "menu bar icon - blocked; after ?",
		"Agreement compaction (cappy#1046) - blocked": "Agreement compaction (cappy#1046) - blocked",
		"Ge1 - done": "Ge1 - done",
		"https://github.com/morris-frank/cappy/pull/1046": "https://github.com/morris-frank/cappy/pull/1046",
	} {
		if got := app.PlainWords(in); got != want {
			t.Errorf("PlainWords(%q) = %q, want %q", in, got, want)
		}
	}
}

// A boost is the operator's number, and free memory still bounds it: the
// launches stop where the machine would run out, not only the report.
func TestFreeMemoryBoundsTheLaunchesUnderABoost(t *testing.T) {
	tr, ag := &trees{}, &agents{}
	s := service(plan{item("a"), item("b"), item("c")}, tr, ag, rotation{{Name: "one"}})
	s.Boost, s.Memory = 3, memory(domain.MemoryReserve+domain.LaneMemory)
	wave, err := s.Run(context.Background(), false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ag.ran) != 1 || wave.Capacity.Agents != 1 {
		t.Fatalf("started %d and reported %d with room for one lane", len(ag.ran), wave.Capacity.Agents)
	}
}

type memory uint64

func (m memory) Available(context.Context) (uint64, bool) { return uint64(m), true }

// A lane working a task whose save recorded its member's address launches
// attributed to that member; a task whose member is no address (an old chat
// save's bare id) launches unowned and keeps the rotation, as does a shared
// task and an item citing no task.
func TestALaneLaunchCarriesItsTasksOwnerAndNobodyElses(t *testing.T) {
	tasked := func(branch, id string) domain.Item {
		return domain.Item{Branch: branch, Lane: "A", Request: "Library task " + id + ": do " + branch}
	}
	ag := &agents{}
	s := service(plan{
		tasked("feat/mara", "maras-task"), tasked("feat/chat", "chat-task"),
		tasked("feat/stranger", "strangers-task"), tasked("feat/shared", "shared-task"),
		item("feat/untasked"),
	}, &trees{}, ag, rotation{
		{Name: "mara", Account: "mara@acme.example", SessionKnown: true, SessionLeft: 0.9},
		{Name: "milo", Account: "milo@acme.example", SessionKnown: true, SessionLeft: 0.9},
	})
	s.Boost = domain.MaxCap
	s.Tasks = library{tasks: []domain.SavedTask{
		{ID: "maras-task", Origin: "api:mara@acme.example"},
		{ID: "chat-task", Origin: "telegram:42"},
		{ID: "strangers-task", Origin: "telegram:99"},
		{ID: "shared-task", Origin: "api:mara@acme.example", Shared: true},
	}}
	if _, err := s.Run(context.Background(), false); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := map[string]string{
		"feat/mara": "mara@acme.example", "feat/chat": "",
		"feat/stranger": "", "feat/shared": "", "feat/untasked": "",
	}
	if len(ag.ran) != len(want) {
		t.Fatalf("launched %d lanes, want %d", len(ag.ran), len(want))
	}
	for _, l := range ag.ran {
		if l.Owner != want[l.Item.Branch] {
			t.Errorf("%s launched owned by %q, want %q", l.Item.Branch, l.Owner, want[l.Item.Branch])
		}
	}
}
