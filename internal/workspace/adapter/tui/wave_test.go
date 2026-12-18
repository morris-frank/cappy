package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// stubLaunches and stubPace are the two ports the wave screen reads, each able
// to fail, because a run log that will not open and a reading nobody could
// take are the two states the screen has to say out loud.
type stubLaunches struct {
	rows []Launch
	err  error
}

func (s stubLaunches) AgentLaunches(context.Context) ([]Launch, error) { return s.rows, s.err }

type stubPace struct {
	pacing Pacing
	err    error
}

func (s stubPace) Pacing(context.Context) (Pacing, error) { return s.pacing, s.err }

// waveBoard is the fixture board with the wave's two sources wired and the
// screen already read once, which is what the sessions tab does.
func waveBoard(t *testing.T, opts ...Option) *Model {
	t.Helper()

	m := New(stubSource{}, append([]Option{
		onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
	}, opts...)...)
	showTab(m, "sessions")
	drainWave(m)
	return m
}

// drainWave runs the read the sessions tab asked for, which in the program is a goroutine and
// here is the command's own function.
func drainWave(m *Model) {
	cmd := m.refreshWave()
	if cmd == nil {
		return
	}
	m.Update(cmd())
}

func launch(branch, summary string, ran time.Duration) Launch {
	return Launch{
		Summary:    summary,
		Branch:     branch,
		StartedAt:  now.Add(-ran - 2*time.Minute),
		FinishedAt: now.Add(-2 * time.Minute),
	}
}

// The sessions tab is the wave over the agent runs, one screen: the board
// turns over, and the repos tab turns it back. A screen that could be reached
// and not left would be a dashboard an operator has to quit to get out of.
func TestTheSessionsTabIsTheWaveOverTheAgentRunsAndReposBringsTheBoardBack(t *testing.T) {
	t.Parallel()
	m := waveBoard(t, WithLaunches(stubLaunches{}), WithPace(stubPace{}))

	got := frame(m)
	for _, want := range []string{"running now", "agent run(s)", "unknown ?"} {
		if !strings.Contains(got, want) {
			t.Errorf("3 did not put %q in front of the board:\n%s", want, got)
		}
	}

	// enter's rule is said where the key is listed: the path on the clipboard.
	key(m, "?")
	if got := frame(m); !strings.Contains(got, "transcript path to the clipboard") {
		t.Errorf("the help does not say enter copies the path to the clipboard:\n%s", got)
	}
	key(m, "?")

	showTab(m, "repos")
	if got := frame(m); strings.Contains(got, "running now") || strings.Contains(got, "agent run(s)") {
		t.Errorf("1 did not bring the board back:\n%s", got)
	}
	if got := frame(m); !strings.Contains(got, "repos") {
		t.Errorf("the board is not what came back:\n%s", got)
	}
}

// The board's rule, on the wave screen: a session cappy measured as running is
// a launch that is going, and a session it could only read a transcript for is
// not evidence of anything. Listing the second would be a source that was not
// consulted reported as one that found something.
func TestOnlyAMeasuredRunningSessionIsAWaveThatIsGoing(t *testing.T) {
	t.Parallel()
	m := waveBoard(t, WithLaunches(stubLaunches{}), WithPace(stubPace{}))

	got := frame(m)
	if !strings.Contains(got, "full-status") {
		t.Errorf("the live session is not on the wave screen:\n%s", got)
	}
	if strings.Contains(got, "meetings-index") {
		t.Errorf("a dead session is drawn as a launch that is running:\n%s", got)
	}
	if !strings.Contains(got, "running now (1)") {
		t.Errorf("the count is not what was measured:\n%s", got)
	}
}

// What the run log can say about a launch it holds, which is the half of the
// screen the log is the complete account of.
func TestARecordedLaunchSaysHowLongItRanTheBranchAndWhatItOpened(t *testing.T) {
	t.Parallel()
	ended := launch("feat/wave-view", "mario agent claude@business", 47*time.Minute)
	ended.PullRequest = "https://github.com/morris-frank/cappy/pull/331"

	// Wide enough for the list's widest column: a narrower one truncates the
	// row, which is the fit rule and not a launch saying less.
	m := waveBoard(t, WithSize(220, 32), WithBoard(noSessions()), WithLaunches(stubLaunches{rows: []Launch{ended}}), WithPace(stubPace{}))

	got := frame(m)
	for _, want := range []string{"47m", "feat/wave-view", "claude@business", "#331"} {
		if !strings.Contains(got, want) {
			t.Errorf("the launch does not say %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "mario agent claude@business") {
		t.Errorf("every row repeats the tool name in the width the rest of the line needs:\n%s", got)
	}
}

// A launch that ended badly is one of the two outcomes, and the screen that
// drew it like a clean one would make a wave of four failures read as a wave
// of four launches.
func TestALaunchThatEndedBadlyIsSaidToHave(t *testing.T) {
	t.Parallel()
	bad := launch("feat/broken", "mario agent claude", time.Minute)
	bad.Failed = true

	m := waveBoard(t, WithLaunches(stubLaunches{rows: []Launch{bad}}), WithPace(stubPace{}))

	if got := frame(m); !strings.Contains(got, "failed") {
		t.Errorf("a failed launch reads as a clean one:\n%s", got)
	}
}

// The cap is why nothing is running, which is the state this screen exists to
// explain: "0 running" on its own explains nothing.
func TestTheCapAndItsReasonAreDrawnAboveTheLaunches(t *testing.T) {
	t.Parallel()
	m := waveBoard(t, WithPace(stubPace{pacing: Pacing{
		Agents: 1, Reason: "one agent: the last five hours are running hot", BurnKnown: true, BurnRatio: 1.8,
	}}))

	got := header(m)
	for _, want := range []string{"1 agent(s)", "running hot", "1.8×"} {
		if !strings.Contains(got, want) {
			t.Errorf("the header does not say %q:\n%s", want, got)
		}
	}
}

// A burn nothing could read is absent and never zero — the quota board's rule,
// on the screen that reads the same number. A consumer handed zero would pace
// as though the machine were free.
func TestABurnNothingCouldReadIsNotDrawnAsZero(t *testing.T) {
	t.Parallel()
	m := waveBoard(t, WithPace(stubPace{pacing: Pacing{Agents: 2, Reason: "the workstation default"}}))

	got := header(m)
	if !strings.HasSuffix(ansi.Strip(m.paceIndicator()), " ?") {
		t.Errorf("an unread burn is not said out loud: %q", ansi.Strip(m.paceIndicator()))
	}
	if strings.Contains(got, "0.0×") {
		t.Errorf("an unread burn is drawn as an idle desk:\n%s", got)
	}
}

// The run log is the ended half and the screen says so when it is missing,
// rather than drawing an empty list that looks like a machine that has never
// launched anything.
func TestAWaveScreenWithNoRunLogSaysSoRatherThanDrawingAQuietWeek(t *testing.T) {
	t.Parallel()
	m := waveBoard(t, WithPace(stubPace{}))

	if got := frame(m); !strings.Contains(got, "not wired") {
		t.Errorf("a missing run log is drawn as an empty history:\n%s", got)
	}
}

// A run log that refused is the other absence, and it must not be drawn as a
// machine that launched nothing either.
func TestARunLogThatRefusedIsReportedAndNotDrawnAsNoLaunches(t *testing.T) {
	t.Parallel()
	m := waveBoard(t, WithLaunches(stubLaunches{err: errRunLog}), WithPace(stubPace{}))

	if got := frame(m); !strings.Contains(got, "no run log here") {
		t.Errorf("a refused read is not reported:\n%s", got)
	}
}

var errRunLog = &stringError{"no run log here"}

type stringError struct{ s string }

func (e *stringError) Error() string { return e.s }

// Every acting key the board has acts on the selected repository row, and the
// sessions tab has none. A shared keymap would leave x live over a cursor the
// operator cannot see, which is a keystroke removing a worktree nobody was
// looking at.
func TestTheBoardsActingKeysDoNothingOnTheSessionsTab(t *testing.T) {
	t.Parallel()
	m := waveBoard(t, WithLaunches(stubLaunches{}), WithPace(stubPace{}))

	for _, k := range []string{"x", "w", "v", "f", "s", "t"} {
		key(m, k)
		if m.confirming.open() {
			t.Fatalf("%q asked a question on a screen with no selected row", k)
		}
		if m.Copied() != "" || m.Chosen() != "" {
			t.Fatalf("%q acted on a row the sessions tab does not have", k)
		}
		if m.screen != screenSessions {
			t.Fatalf("%q left the sessions tab", k)
		}
	}
}

// esc closes help and leaves the tab where it is: tabs are peers, and the one
// esc used to return to is one digit away like every other.
func TestEscClosesHelpAndStaysOnTheTab(t *testing.T) {
	t.Parallel()
	m := waveBoard(t, WithPace(stubPace{}))

	key(m, "?")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.helping || m.screen != screenSessions {
		t.Errorf("esc left helping=%v on screen %d, want help closed on the sessions tab", m.helping, m.screen)
	}
}

// The theme's rule, on the new screen: a line fits the terminal it is read on.
func TestEveryWaveLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	ended := launch("feat/a-branch-name-long-enough-to-need-clipping-on-a-narrow-pane",
		"mario agent claude@business [session 12%, weekly 64%]", 3*time.Hour)
	ended.PullRequest = "https://github.com/morris-frank/cappy/pull/331"

	for _, width := range []int{50, 60, 80, 100} {
		m := waveBoard(t,
			WithSize(width, 32),
			WithLaunches(stubLaunches{rows: []Launch{ended, ended}}),
			WithPace(stubPace{pacing: Pacing{Agents: 2, Reason: "2 subscription(s) with quota left", BurnKnown: true, BurnRatio: 0.7}}),
		)

		for _, line := range strings.Split(strings.TrimRight(frame(m), "\n"), "\n") {
			if got := lipgloss.Width(line); got > width {
				t.Errorf("at %d columns a line is %d wide: %q", width, got, line)
			}
		}
	}
}

// Both halves of the sessions tab are rows in the repos tab's shape: a status
// badge, the repository as its remote names it and linked to its page, the
// branch, and the age at the right edge — last write for a running session,
// the end for a launch that is over.
func TestBothHalvesOfTheSessionsTabDrawTheReposTabsFourColumns(t *testing.T) {
	t.Parallel()
	b := fixture()
	b.Repos[0].Remote = &domain.Remote{Owner: "morris-frank", Name: "cappy"}
	ended := launch("meetings-index", "mario agent claude", 5*time.Minute)
	ended.RepoPath = "/code/acme-example/mario/.claude/worktrees/meetings-index"
	bad := ended
	bad.Branch, bad.Failed, bad.FinishedAt = "feat/broken", true, now.Add(-3*time.Hour)

	m := waveBoard(t, WithBoard(b), WithLaunches(stubLaunches{rows: []Launch{ended, bad}}), WithPace(stubPace{}))
	got := frame(m)

	for _, want := range []struct{ badge, branch, age string }{
		{"running", "full-status", "now"},
		{"ok", "meetings-index", "2m"},
		{"failed", "feat/broken", "3h"},
	} {
		line := rowLine(t, got, "morris-frank/cappy", want.branch)
		plain := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.Split(line, "│")[0], theme.SelectionBar), "  "))
		if !strings.HasPrefix(plain, want.badge+" ") {
			t.Errorf("the %s row is not badged %q: %q", want.branch, want.badge, line)
		}
		if !strings.HasSuffix(plain, " "+want.age) {
			t.Errorf("the %s row does not end on its age %q: %q", want.branch, want.age, line)
		}
		if strings.Index(line, "morris-frank/cappy") > strings.Index(line, want.branch) {
			t.Errorf("the repository is not before the branch: %q", line)
		}
	}
	// Every row carries the link, the selected one under theme's selection too.
	if raw := m.Render(); strings.Count(raw, "\x1b]8;;https://github.com/morris-frank/cappy\a") < 2 {
		t.Errorf("not every sessions row links its repository to its GitHub page:\n%s", raw)
	}
}

// The repos tab's rule, on the sessions tab: a session nobody measured is
// never running, however fresh its transcript.
func TestAnUnmeasuredSessionIsNotDrawnRunning(t *testing.T) {
	t.Parallel()
	b := fixture()
	b.Repos[0].Branches[1].Agents[0].Live = domain.LivenessUnknown

	m := waveBoard(t, WithBoard(b), WithLaunches(stubLaunches{}), WithPace(stubPace{}))
	got := frame(m)
	if !strings.Contains(got, "running now (0)") {
		t.Errorf("an unmeasured session is counted as running:\n%s", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, "full-status") && strings.Contains(line, "running") {
			t.Errorf("an unmeasured session is drawn running: %q", line)
		}
	}
}

// stubLoop is the loop port: a pacing window that may fail to read, and a
// phase, whose own failures are already the unknown one.
type stubLoop struct {
	pacing LoopPacing
	err    error
	step   LoopStep
}

func (s stubLoop) LoopPacing(context.Context) (LoopPacing, error) { return s.pacing, s.err }
func (s stubLoop) LoopStep(context.Context) LoopStep              { return s.step }

// Each pacing window is drawn as the window that governs, and the precedence
// is workloop's: the root hands over what Pacing decided, the tab spells it.
func TestTheLoopsPacingIsHeldBoostedOrOpen(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		pacing LoopPacing
		want   string
	}{
		{"held", LoopPacing{Held: 41*time.Minute + 30*time.Second}, "held for 42m"},
		{"boosted", LoopPacing{Boosted: 90 * time.Minute, BoostAgents: 4}, "boosted for 90m at 4 agents"},
		{"open", LoopPacing{}, "open"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := waveBoard(t, WithPace(stubPace{}), WithLoop(stubLoop{pacing: tc.pacing, step: LoopStep{Phase: PhaseIdle}}))
			if got := header(m); !strings.Contains(got, tc.want) {
				t.Errorf("the heading does not say %q:\n%s", tc.want, got)
			}
		})
	}
}

// A pacing read that failed is said, never drawn as open: open reads as a
// loop free to plan.
func TestAPacingReadThatFailedIsSaidAndNotDrawnOpen(t *testing.T) {
	t.Parallel()
	m := waveBoard(t, WithPace(stubPace{}), WithLoop(stubLoop{err: errRunLog, step: LoopStep{Phase: PhaseIdle}}))

	got := header(m)
	if !strings.Contains(got, "pacing unreadable") {
		t.Errorf("a failed pacing read is not said:\n%s", got)
	}
	if strings.Contains(got, "open") {
		t.Errorf("a failed pacing read is drawn as open:\n%s", got)
	}
}

// Each phase the chain writes is drawn in words, and a phase nothing could
// stand behind is unknown and never idle.
func TestEachChainPhaseIsDrawnAndUnknownIsNeverIdle(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 9, 24, 14, 5, 0, 0, now.Location())
	for _, tc := range []struct {
		step LoopStep
		want string
	}{
		{LoopStep{Phase: PhasePlanning}, "planning"},
		{LoopStep{Phase: PhaseWorking}, "deciding whether there is work"},
		{LoopStep{Phase: PhaseSupervising}, "supervisor running"},
		{LoopStep{Phase: PhaseIntegrating}, "integrating"},
		{LoopStep{Phase: PhaseSleeping, Until: until}, "sleeping until 14:05"},
		{LoopStep{Phase: PhaseIdle}, "idle"},
		{LoopStep{}, "phase unknown"},
		{LoopStep{Phase: "garbled"}, "phase unknown"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			m := waveBoard(t, WithPace(stubPace{}), WithLoop(stubLoop{step: tc.step}))
			got := header(m)
			if !strings.Contains(got, tc.want) {
				t.Errorf("the heading does not say %q:\n%s", tc.want, got)
			}
			if tc.step.Phase != PhaseIdle && strings.Contains(got, " idle") {
				t.Errorf("phase %q is drawn as idle:\n%s", tc.step.Phase, got)
			}
		})
	}
}

// While the supervisor runs, the heading says how many of the cap run and the
// one reason the rest do not; an unknown reason says nothing.
func TestTheSupervisorSaysWhyItsSlotsAreEmpty(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 9, 24, 14, 5, 0, 0, now.Location())
	for _, tc := range []struct {
		slots LoopSlots
		want  string
	}{
		{LoopSlots{Idle: SlotsIntegrating, Running: 1, Cap: 8, Exits: 2, Waiting: 3, Until: until}, "1 of 8 running · 3 wait on 2 exit(s), integrating at 14:05"},
		{LoopSlots{Idle: SlotsIntegrating, Running: 1, Exits: 1, Waiting: 1}, "1 running · 1 wait on 1 exit(s) integrating"},
		{LoopSlots{Idle: SlotsPlanning, Running: 1, Cap: 8}, "1 of 8 running · planning"},
		{LoopSlots{Idle: SlotsHeld, Running: 1, Until: until, Detail: "away"}, "held until 14:05: away"},
		{LoopSlots{Idle: SlotsTripped, Detail: "a started 3 times in an hour"}, "refills stopped: a started 3 times in an hour"},
		{
			LoopSlots{Idle: SlotsPlan, Running: 1, Cap: 8, Until: until, Left: []LeftCount{{"branch held", 3}, {"refused", 2}}, Closed: 1},
			"1 of 8 running · plan left 3 branch held, 2 refused, 1 closed · next refill 14:05",
		},
		{LoopSlots{Idle: SlotsPlan, Running: 1, Cap: 8}, "plan has nothing more to start"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			m := waveBoard(t, WithPace(stubPace{}), WithLoop(stubLoop{step: LoopStep{Phase: PhaseSupervising, Slots: tc.slots}}))
			m.width = 200
			if got := header(m); !strings.Contains(got, tc.want) {
				t.Errorf("the heading does not say %q:\n%s", tc.want, got)
			}
		})
	}
	m := waveBoard(t, WithPace(stubPace{}), WithLoop(stubLoop{step: LoopStep{Phase: PhaseSupervising}}))
	if got := header(m); !strings.Contains(got, "supervisor running · 0 agent(s)") {
		t.Errorf("an unknown reason was drawn:\n%s", got)
	}
}

// An idle chain whose last work step started nothing says what the dry run
// left, by reason; with no reason it is idle alone.
func TestAnIdleChainSaysWhatItsLastDryRunLeft(t *testing.T) {
	t.Parallel()
	slots := LoopSlots{Idle: SlotsPlan, Cap: 4, Left: []LeftCount{{"owner's subscription unmeasured", 13}}}
	m := waveBoard(t, WithPace(stubPace{}), WithLoop(stubLoop{step: LoopStep{Phase: PhaseIdle, Slots: slots}}))
	m.width = 200
	if got, want := header(m), "idle · 0 of 4 running · plan left 13 owner's subscription unmeasured"; !strings.Contains(got, want) {
		t.Errorf("the heading does not say %q:\n%s", want, got)
	}
	m = waveBoard(t, WithPace(stubPace{}), WithLoop(stubLoop{step: LoopStep{Phase: PhaseIdle}}))
	if got := header(m); strings.Contains(got, "plan left") || strings.Contains(got, " running") {
		t.Errorf("an unknown reason was drawn:\n%s", got)
	}
}

// The loop line fits at every width the theme promises, in its widest state.
func TestEveryLoopLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 9, 24, 14, 5, 0, 0, now.Location())
	for _, loop := range []stubLoop{
		{pacing: LoopPacing{Boosted: 72 * time.Hour, BoostAgents: 12}, step: LoopStep{Phase: PhaseSleeping, Until: until}},
		{pacing: LoopPacing{Boosted: 90 * time.Minute, BoostAgents: 3}, step: LoopStep{Phase: PhaseSleeping, Until: until}},
		{err: errRunLog, step: LoopStep{Phase: PhaseWorking}},
	} {
		for _, width := range []int{50, 60, 80} {
			for _, mark := range []Option{func(*Model) {}, WithMark(testMark(t))} {
				m := waveBoard(t, WithSize(width, 32), WithLoop(loop), mark,
					WithPace(stubPace{pacing: Pacing{Agents: 2, Reason: "2 subscription(s) with quota left", BurnKnown: true, BurnRatio: 0.7}}))
				for _, line := range strings.Split(strings.TrimRight(frame(m), "\n"), "\n") {
					if got := lipgloss.Width(line); got > width {
						t.Errorf("at %d columns a line is %d wide: %q", width, got, line)
					}
				}
				for _, want := range []string{"sleeping until 14:05", "0.7×"} {
					if loop.pacing.Boosted == 90*time.Minute && !strings.Contains(header(m), want) {
						t.Errorf("at %d columns %q is cut from the header:\n%s", width, want, header(m))
					}
				}
			}
		}
	}
}

// header is the rows above the content: the header, whose indicators carry
// the burn, the tab strip, and the controls row, where the sessions tab draws
// its stats.
func header(m *Model) string {
	lines := strings.Split(frame(m), "\n")
	return strings.Join(lines[:m.controlLine()+1], "\n")
}

// The sessions tab's stats are its controls row, under the tab strip: the
// phase, the cap, the loop's window and the reason; the burn is the pace
// indicator's (TestTheBurnIsThePaceIndicatorsNumber), and the header's lower
// line carries nothing of the tab's. The rule follows the row.
func TestTheSessionsStatsAreTheTabsControlsRow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		mark Option
	}{
		{"no mark", func(*Model) {}},
		{"marked", WithMark(testMark(t))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := waveBoard(t, tc.mark,
				WithPace(stubPace{pacing: Pacing{Agents: 3, Reason: "the burn is at the median", BurnKnown: true, BurnRatio: 1.2}}),
				WithLoop(stubLoop{pacing: LoopPacing{Held: 12 * time.Minute}, step: LoopStep{Phase: PhaseSupervising}}))
			lines := strings.Split(frame(m), "\n")

			stats := ansi.Strip(lines[m.controlLine()])
			if !strings.HasPrefix(stats, "supervisor running · 3 agent(s)") {
				t.Errorf("the controls row = %q, want the phase and the cap at column 0", stats)
			}
			for _, want := range []string{"held for 12m", "the burn is at the median"} {
				if !strings.Contains(stats, want) {
					t.Errorf("the controls row = %q, want %q", stats, want)
				}
			}
			if strings.Contains(strings.Join(lines[:m.tabLine()], "\n"), "3 agent(s)") {
				t.Errorf("the header still carries the sessions tab's stats:\n%s", strings.Join(lines[:m.tabLine()], "\n"))
			}
			if got := strings.Trim(lines[m.controlLine()+1], "─ "); got != "" {
				t.Errorf("the line under the controls row is %q, not the rule", lines[m.controlLine()+1])
			}
		})
	}
}

// The quota floor is why a loop with a burn to spare starts nothing, so where
// it held, the header says the floor, the 5-hour reading it tripped on and
// when that window resets; a floor nothing could read is said, and never drawn
// as open or as a 0% reading.
func TestTheQuotaFloorThatHeldTheLoopIsDrawnAndAnUnreadOneIsSaid(t *testing.T) {
	t.Parallel()
	resets := time.Date(2026, 8, 13, 11, 40, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		floor  Floor
		want   []string
		refuse []string
	}{
		{
			"held",
			Floor{Read: true, Held: true, Share: 0.15, Left: 0.08, Resets: resets},
			[]string{"0 agent(s)", "5h 8% < 15% floor", "resets 11:40"},
			[]string{"floor unread"},
		},
		{
			"held, no reset stated",
			Floor{Read: true, Held: true, Share: 0.15, Left: 0.08},
			[]string{"5h 8% < 15% floor"},
			[]string{"resets"},
		},
		{"unread", Floor{}, []string{"floor unread"}, []string{"0%", "< 15%"}},
		{"met", Floor{Read: true, Share: 0.15, Left: 0.6}, nil, []string{"floor"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agents := 3
			if tc.floor.Held {
				agents = 0
			}
			m := waveBoard(t, WithSize(120, 32), WithPace(stubPace{pacing: Pacing{
				Agents: agents, Reason: "the burn is at the median", BurnKnown: true, BurnRatio: 1.0, Floor: tc.floor,
			}}), WithLoop(stubLoop{step: LoopStep{Phase: PhaseIdle}}))
			got := header(m)
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("the header does not say %q:\n%s", want, got)
				}
			}
			for _, refuse := range tc.refuse {
				if strings.Contains(got, refuse) {
					t.Errorf("the header says %q:\n%s", refuse, got)
				}
			}
			for _, width := range []int{50, 60, 80} {
				m := waveBoard(t, WithSize(width, 32), WithPace(stubPace{pacing: Pacing{Agents: agents, Floor: tc.floor}}))
				for _, line := range strings.Split(strings.TrimRight(frame(m), "\n"), "\n") {
					if w := lipgloss.Width(line); w > width {
						t.Errorf("at %d columns a line is %d wide: %q", width, w, line)
					}
				}
			}
		})
	}
}
