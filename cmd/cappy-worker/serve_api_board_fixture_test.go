package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// boardFixtureAt is every fixture's reading time.
var boardFixtureAt = time.Date(2026, 11, 2, 14, 2, 11, 0, time.UTC)

// The private values a fixture plants where the worker's own types hold
// them, so the surface's tests can say none reaches a view.
const (
	privatePath    = "/private/worktree"
	privateProfile = "/private/claude-profile"
	privateSession = "private-session-id"
	privateCommand = "private access command"
	privateFailure = "open /private/data: permission denied"
)

// boardFixtures are the board answers testdata/board holds: one where every
// reading answered, and one where several failed, the loop sleeps and a
// seat went unmeasured. Each is built from the worker's own types.
func boardFixtures() map[string]map[string]any {
	session := workspacedomain.AgentSession{
		Identity:  agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: privateSession},
		Path:      privatePath,
		LastWrite: boardFixtureAt.Add(-2 * time.Minute),
		Live:      workspacedomain.LivenessRunning,
		Dir:       privatePath + "/sub",
		ConfigDir: privateProfile,
	}
	unknown := session
	unknown.Live = workspacedomain.LivenessUnknown
	board := workspacedomain.Board{Repos: []workspacedomain.Repo{{
		Name: "mario", Path: privatePath,
		Branches: []workspacedomain.Branch{
			{Name: "feat/a", Worktree: &workspacedomain.Worktree{Path: privatePath + "/a"}, Agents: []workspacedomain.AgentSession{session}},
			{Name: "feat/b", Worktree: &workspacedomain.Worktree{Path: privatePath + "/b"}, Agents: []workspacedomain.AgentSession{unknown}},
		},
	}}, Sources: []workspacedomain.SourceState{{Name: workspacedomain.SourceAgents, RefreshedAt: boardFixtureAt}}}
	questions := []tui.OpenQuestion{{
		ID: "q1", Scope: "mario/feat-a", Asked: boardFixtureAt.Add(-72 * time.Minute), Text: "Merge first?",
		Options: []string{"yes", "no"}, Kind: tui.QuestionChoice, Command: privateCommand, Inferred: true,
		Session: privateSession, Live: workspacedomain.LivenessDead, Gone: true,
	}}
	whole := tui.Snapshot{
		Board:     board,
		Agents:    map[string][]workspacedomain.AgentSession{privatePath + "/a": {session}},
		Tasks:     tui.TaskList{Tasks: []tui.LibraryTask{{ID: "t1", Title: "a task", Created: boardFixtureAt.Add(-time.Hour), State: tui.TaskSaved}}},
		Schedules: []tui.TaskSchedule{{Task: "t1", Title: "a task", When: "@daily", Next: boardFixtureAt.Add(10 * time.Hour)}},
		Questions: questions,
		Pacing: tui.Pacing{
			Agents: 4, Reason: "the burn", BurnKnown: true, BurnRatio: 1.4,
			Floor: tui.Floor{Read: true, Share: 0.1, Left: 0.6, Resets: boardFixtureAt.Add(3 * time.Hour)},
		},
		Burn:       tui.BurnReading{Known: true, Ratio: 1.4, Hourly: []int64{10, 0, 30}, At: boardFixtureAt, MedianFiveHours: 500},
		LoopPacing: tui.LoopPacing{Held: 30 * time.Minute, HoldReason: "the operator held it"},
		LoopStep: tui.LoopStep{Phase: tui.PhaseSupervising, Slots: tui.LoopSlots{
			Idle: tui.SlotsPlan, Running: 3, Cap: 4, Left: []tui.LeftCount{{Why: "blocked", N: 2}}, Closed: 1,
		}},
		Schedule: tui.ScheduleInstalled,
		Plan:     "# PLAN",
		Upcoming: []tui.Upcoming{{Branch: "feat/c", Lane: "W", Request: "do c", Repos: []string{"mario"}}},
		PlanOrder: []tui.PlanItem{
			{Lane: "W", ID: "W1", Task: "type the data", State: "in-flight", Behind: []string{"F1"}, Repos: []string{"mario"}},
			{Lane: "W", ID: "W2", Task: "deploy the data", State: "parked", Repos: []string{"mario"}, Note: "your hands: one mise run deploy"},
			{Lane: "W", ID: "W0", Task: "name the data", State: "merged", Repos: []string{"mario"}, Note: "#1677", Pulls: []tui.PlanPull{{Ref: "#1677", URL: "https://github.com/morris-frank/cappy/pull/1677"}}},
		},
		Failed: map[string]string{},
	}
	desk := launchpadapp.QuotaStatus{
		Subscriptions: []launchpadapp.SubscriptionReading{
			{Name: "max", Measured: true, FiveHour: launchpadapp.WindowReading{Known: true, Remaining: 0.7}, SevenDay: launchpadapp.WindowReading{Known: true, Remaining: 0.4}},
			{Name: "ada's", Owner: "ada@example.com", Measured: true, Spent: true, FiveHour: launchpadapp.WindowReading{Known: true}},
		},
		Burn: launchpadapp.BurnReading{Known: true, LastFiveHours: 700, MedianFiveHours: 500, Ratio: 1.4},
	}

	degraded := whole
	degraded.Board = workspacedomain.Board{}
	degraded.Agents, degraded.Questions, degraded.Upcoming = nil, nil, nil
	degraded.Pacing = tui.Pacing{}
	degraded.Burn = tui.BurnReading{}
	degraded.LoopStep = tui.LoopStep{Phase: tui.PhaseSleeping, Until: boardFixtureAt.Add(20 * time.Minute), Slots: tui.LoopSlots{Running: 9, Cap: 9}}
	degraded.Schedule = tui.ScheduleUnknown
	degraded.Tasks = tui.TaskList{StateErr: errors.New(privateFailure)}
	degraded.Failed = map[string]string{"Agents": privateFailure, "Questions": privateFailure, "Pacing": privateFailure, "Upcoming": privateFailure}
	degradedDesk := launchpadapp.QuotaStatus{Subscriptions: []launchpadapp.SubscriptionReading{
		{Name: "max", State: "unmeasured"},
	}}

	return map[string]map[string]any{
		"whole":    {surfaceapi.BoardSnapshot: whole, surfaceapi.BoardDesk: desk, surfaceapi.BoardAt: boardFixtureAt, surfaceapi.BoardCaller: "ada@example.com"},
		"degraded": {surfaceapi.BoardSnapshot: degraded, surfaceapi.BoardDesk: degradedDesk, surfaceapi.BoardAt: boardFixtureAt, surfaceapi.BoardCaller: "ada@example.com"},
	}
}

// The page decodes the board's answer without importing its types, from
// testdata/board's fixtures; this pins each fixture to the worker's own
// encoding of it, so a field renamed or retyped here fails a test there.
// UPDATE_GOLDEN=1 rewrites them.
func TestTheBoardFixturesAreTheWorkersOwnEncoding(t *testing.T) {
	for name, data := range boardFixtures() {
		got, err := json.MarshalIndent(data, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, '\n')
		path := filepath.Join("..", "..", "testdata", "board", name+".json")
		if os.Getenv("UPDATE_GOLDEN") != "" {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, got, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is not the worker's encoding of its board; rerun with UPDATE_GOLDEN=1 and update the surface's tests:\n%s", path, got)
		}
	}
}

// The board answer says when the worker read it.
func TestTheBoardAnswerSaysWhenItWasRead(t *testing.T) {
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	t.Setenv("CAPPY_CLAUDE_CONFIG_DIRS", "")
	t.Setenv("CAPPY_CODEX_HOME", "")
	t.Setenv("CAPPY_CODEX_HOMES", "")
	t.Setenv("CAPPY_WORKSPACE_ROOT", t.TempDir())
	t.Setenv(envStatusSources, "none")
	t.Setenv("HOME", t.TempDir())
	before := time.Now()
	answer, err := apiWorker{chat: &chatState{}}.Board(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	at, ok := answer.Data[surfaceapi.BoardAt].(time.Time)
	if !ok || at.Before(before.Truncate(time.Second)) || at.After(time.Now()) {
		t.Errorf("at = %v, want the read's time", answer.Data[surfaceapi.BoardAt])
	}
}
