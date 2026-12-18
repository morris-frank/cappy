package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
	workloopadapter "github.com/morris-frank/cappy/internal/workloop/adapter"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

type fakeRuns struct{ runs []runlogdomain.Run }

func (f fakeRuns) ListRuns(context.Context) ([]runlogdomain.Run, error) { return f.runs, nil }

func agentRun(id, branch string, failed bool) runlogdomain.Run {
	status := runlogdomain.RunStatusCompleted
	if failed {
		status = runlogdomain.RunStatusFailed
	}
	started := time.Date(2026, 9, 19, 9, 0, 0, 0, time.UTC)
	return runlogdomain.Run{
		ID:         runlogdomain.RunID(id),
		Tool:       agentrun.ToolAgentLaunch,
		Invocation: runlogdomain.Invocation{Summary: "mario agent claude on " + branch},
		StartedAt:  started,
		FinishedAt: started.Add(30 * time.Minute),
		Status:     status,
		GitRefs: []runlogdomain.GitRef{{
			RepoPath:    "/code/mario",
			Branch:      branch,
			PullRequest: "https://github.com/morris-frank/cappy/pull/1",
		}},
	}
}

// The screen is a list of agent launches, and the store holds every capability
// cappy has ever run. Narrowing by anything other than the launch tool would
// put a dictation in a wave.
func TestTheWaveScreenReadsAgentLaunchesAndNothingElse(t *testing.T) {
	source := waveLaunches{reader: fakeRuns{runs: []runlogdomain.Run{
		{ID: "a", Tool: "mario dictate", Invocation: runlogdomain.Invocation{Summary: "mario dictate"}},
		agentRun("b", "feat/one", false),
	}}}

	rows, err := source.AgentLaunches(context.Background())
	if err != nil {
		t.Fatalf("AgentLaunches: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d launches, want the one agent launch: %+v", len(rows), rows)
	}
	if rows[0].Branch != "feat/one" || rows[0].PullRequest == "" {
		t.Errorf("the branch and the pull request did not come off the git ref: %+v", rows[0])
	}
	if rows[0].Ran() != 30*time.Minute {
		t.Errorf("Ran() = %v, want the record's own two timestamps apart", rows[0].Ran())
	}
}

// Newest first, because the question this screen answers is what the machine
// is doing and not what it once did.
func TestTheWaveScreenReadsTheNewestLaunchesFirstAndStopsAtTheLimit(t *testing.T) {
	var runs []runlogdomain.Run
	for i := 0; i < waveLaunchLimit+5; i++ {
		runs = append(runs, agentRun(fmt.Sprintf("%02d", i), fmt.Sprintf("feat/%02d", i), false))
	}

	rows, err := waveLaunches{reader: fakeRuns{runs: runs}}.AgentLaunches(context.Background())
	if err != nil {
		t.Fatalf("AgentLaunches: %v", err)
	}
	if len(rows) != waveLaunchLimit {
		t.Fatalf("got %d launches, want %d", len(rows), waveLaunchLimit)
	}
	if want := fmt.Sprintf("feat/%02d", waveLaunchLimit+4); rows[0].Branch != want {
		t.Errorf("first row is %q, want the newest launch %q", rows[0].Branch, want)
	}
}

// A run that failed and a run that completed are the two outcomes a launch
// has, and a screen that drew them alike would make a wave of failures read as
// a wave of work.
func TestAFailedRunIsAFailedLaunch(t *testing.T) {
	rows, err := waveLaunches{reader: fakeRuns{runs: []runlogdomain.Run{agentRun("a", "feat/x", true)}}}.
		AgentLaunches(context.Background())
	if err != nil {
		t.Fatalf("AgentLaunches: %v", err)
	}
	if !rows[0].Failed {
		t.Error("a failed run did not reach the screen as a failed launch")
	}
}

// A launch's row names whom it was for: the member who caused it, else the
// owner it was billed to — a lane has the second and not the first, and a
// row drawing only members would read every lane as nobody's.
func TestALaunchRowsOwnerIsItsMemberElseTheLaunchsOwner(t *testing.T) {
	lane := agentRun("a", "feat/x", false)
	lane.Launch = &runlogdomain.Launch{Agent: "claude", Owner: "ada@example.com"}
	dispatched := agentRun("b", "feat/y", false)
	dispatched.Member = "grace@example.com"
	dispatched.Launch = &runlogdomain.Launch{Agent: "claude", Owner: "ada@example.com"}
	pass := agentRun("c", "main", false)
	pass.Launch = &runlogdomain.Launch{Agent: "claude"}

	for run, want := range map[*runlogdomain.Run]string{&lane: "ada@example.com", &dispatched: "grace@example.com", &pass: ""} {
		if got := launchOf(*run).Owner; got != want {
			t.Errorf("run %s: Owner = %q, want %q", run.ID, got, want)
		}
	}
}

// The sessions tab's loop line is the loop's own files read through
// workloop: a boost outranks a hold in the state on disk, the phase is the
// one this process recorded, and a pacing directory that cannot be read is
// an error rather than an open loop. A phase whose writer is gone is unknown.
func TestTheSessionsTabsLoopLineIsThePacingFilesAndTheChainState(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	loop := waveLoop{pacing: workloopadapter.PacingFiles{Dir: dir}, chain: workloopadapter.ChainStateFiles{Dir: dir}}

	now := time.Now()
	if _, err := loop.pacing.Update(ctx, func(p workloopdomain.Pacing) workloopdomain.Pacing {
		p.HoldUntil = now.Add(time.Hour)
		p.BoostUntil, p.BoostCap = now.Add(2*time.Hour), 4
		return p
	}); err != nil {
		t.Fatal(err)
	}
	got, err := loop.LoopPacing(ctx)
	if err != nil || got.Held != 0 || got.BoostAgents != 4 || got.Boosted <= time.Hour {
		t.Errorf("a boost over a hold read %+v, %v; want the boost alone", got, err)
	}

	if step := loop.LoopStep(ctx); step.Phase != tui.PhaseUnknown {
		t.Errorf("a phase nothing wrote read %q, want unknown", step.Phase)
	}
	until := now.Add(10 * time.Minute).Truncate(time.Second)
	if err := loop.chain.Record(ctx, workloopdomain.ChainState{Phase: workloopdomain.PhaseSleeping, At: now, Until: until}); err != nil {
		t.Fatal(err)
	}
	if step := loop.LoopStep(ctx); step.Phase != tui.PhaseSleeping || !step.Until.Equal(until) {
		t.Errorf("a recorded sleep read %+v, want sleeping until %s", step, until)
	}

	file := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	broken := waveLoop{pacing: workloopadapter.PacingFiles{Dir: file}, chain: workloopadapter.ChainStateFiles{Dir: file}}
	if _, err := broken.LoopPacing(ctx); err == nil {
		t.Error("an unreadable pacing directory read as a pacing")
	}
	if step := broken.LoopStep(ctx); step.Phase != tui.PhaseUnknown {
		t.Errorf("an unreadable chain state read %q, want unknown", step.Phase)
	}
}

// The sessions tab reads the floor the wave is held by, through the same
// readings and the same Floored: a tripped floor is zero agents with the
// reading and its reset, an unmeasured entry leaves the floor unread, and a
// met one holds nothing.
func TestTheWavePaceReadsTheQuotaFloorTheWaveIsHeldBy(t *testing.T) {
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	now := time.Now()
	resets := now.Add(40 * time.Minute).Truncate(time.Second)
	reading := func(used float64) agentrundomain.Quota {
		q := readingOf(used, resets)
		q.ReadAt = now
		return q
	}
	for _, tc := range []struct {
		name    string
		entries []agentrundomain.Entry
		want    tui.Floor
	}{
		{
			"held",
			[]agentrundomain.Entry{{Name: "fraser", Account: "f@x", Quota: reading(0.92)}},
			tui.Floor{Read: true, Held: true, Share: workloopdomain.DefaultFloor, Left: 0.08, Resets: resets},
		},
		{"unread", []agentrundomain.Entry{
			{Name: "fraser", Account: "f@x", Quota: reading(0.92)},
			{Name: "business", Unmeasured: "no profile measured this account"},
		}, tui.Floor{}},
		{
			"met",
			[]agentrundomain.Entry{{Name: "fraser", Account: "f@x", Quota: reading(0.4)}},
			tui.Floor{Read: true, Share: workloopdomain.DefaultFloor},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := rotationQuotaRows(tc.entries, now)
			orig := subscriptionQuotaRows
			subscriptionQuotaRows = func(context.Context) []subscriptionQuota { return rows }
			t.Cleanup(func() { subscriptionQuotaRows = orig })

			// The burn is injected: the real one reads this machine's
			// transcripts, which took a minute under -race.
			burn := workloopdomain.Burn{Known: true, Ratio: 0.5}
			got, err := wavePace{burn: fixedBurn{burn}}.Pacing(context.Background())
			if err != nil {
				t.Fatalf("Pacing: %v", err)
			}
			if !got.BurnKnown || got.BurnRatio != burn.Ratio {
				t.Errorf("burn = %v %v, want the injected %+v", got.BurnKnown, got.BurnRatio, burn)
			}
			got.Floor.Left = math.Round(got.Floor.Left*100) / 100
			if got.Floor != tc.want {
				t.Errorf("floor = %+v, want %+v", got.Floor, tc.want)
			}
			if tc.want.Held != (got.Agents == 0) {
				t.Errorf("agents = %d with the floor %+v", got.Agents, got.Floor)
			}
		})
	}
}

// fixedBurn is workloop's Pace port answering one reading.
type fixedBurn struct{ burn workloopdomain.Burn }

func (f fixedBurn) Burn(context.Context) (workloopdomain.Burn, error) { return f.burn, nil }
