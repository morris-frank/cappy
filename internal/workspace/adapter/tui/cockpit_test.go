package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/charmbracelet/x/ansi"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// cockpitBoard is the fixture board opened as launch opens it, on the
// cockpit, with every tab it condenses wired and read.
func cockpitBoard(t *testing.T, width, height int, opts ...Option) *Model {
	t.Helper()
	m := New(stubSource{}, append([]Option{
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(width, height),
		WithTaskStates(stubTaskStates{list: TaskList{Tasks: []LibraryTask{
			savedTask("write the cockpit down", TaskSaved),
			savedTask("draw the cockpit", TaskRunning),
			savedTask("open on the cockpit", TaskDone),
		}}}),
		WithLoopSchedule(&stubSchedule{state: ScheduleInstalled}),
		WithLoop(stubLoop{pacing: LoopPacing{Held: 12 * time.Minute}, step: LoopStep{Phase: PhaseSupervising}}),
		WithPace(stubPace{pacing: Pacing{Agents: 2, Reason: "2 subscription(s) with quota left"}}),
	}, opts...)...)
	drain(m, m.refreshCockpit())
	return m
}

// drain runs a command and every command its messages answer with, batches
// included, which in the program are goroutines.
func drain(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			drain(m, c)
		}
	case nil:
	default:
		m.Update(msg)
	}
}

// The cockpit is where launch opens, and it condenses the other tabs from
// their own readings: the repos tab's rows that need you, the library by
// state with the schedule's badge, and the loop line and what is measured
// running.
func TestTheCockpitCondensesEveryTabFromItsOwnReadings(t *testing.T) {
	t.Parallel()
	m := cockpitBoard(t, 100, 40)
	if m.tabName() != "cockpit" {
		t.Fatalf("launch opened on %q, want cockpit", m.tabName())
	}
	got := frame(m)
	for _, want := range []string{
		"repos · 6 need you", "full-status", "meetings-index", "intake-converge",
		"1 saved · 1 running · 1 done", "loop  installed",
		"loop       held for 12m · supervisor running", "1 measured running",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the cockpit does not say %q:\n%s", want, got)
		}
	}
	// What needs you and nothing else: the settled rows are the repos tab's a.
	for _, settled := range []string{"object-store", "retire-legacy-bucket"} {
		if strings.Contains(got, settled) {
			t.Errorf("the cockpit drew the settled row %s:\n%s", settled, got)
		}
	}
}

// A source nobody read, nobody wired or that failed is said as such, and
// never drawn as an empty workspace, an empty library or an open loop.
func TestAnUnreadSourceOnTheCockpitIsSaidAndNeverDrawnEmpty(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		m    func() *Model
		want []string
	}{
		{"nothing read yet", func() *Model {
			return New(stubSource{}, WithClock(func() time.Time { return now }), WithSize(100, 32),
				WithTaskStates(stubTaskStates{}), WithLoop(stubLoop{}))
		}, []string{"the workspace has not been read yet", "library not read yet", "loop       not read yet"}},
		{"nothing wired", func() *Model {
			return New(stubSource{}, WithBoard(fixture()), WithClock(func() time.Time { return now }), WithSize(100, 32))
		}, []string{"library not wired", "loop       not wired"}},
		{"reads that failed", func() *Model {
			return cockpitBoard(t, 100, 32,
				WithTaskStates(stubTaskStates{err: errors.New("permission denied")}),
				WithLoopSchedule(&stubSchedule{err: errors.New("launchctl would not run")}),
				WithLoop(stubLoop{err: errors.New("unreadable"), step: LoopStep{}}))
		}, []string{"library failed to read", "loop  unknown", "pacing unreadable · phase unknown"}},
		{"states the queue could not decide", func() *Model {
			return cockpitBoard(t, 100, 32, WithTaskStates(stubTaskStates{list: TaskList{
				Tasks: []LibraryTask{savedTask("a", TaskStateUnknown)}, StateErr: errors.New("no run log"),
			}}))
		}, []string{"1 unknown"}},
		{"an unmeasured session", func() *Model {
			b := fixture()
			for i := range b.Repos {
				for j := range b.Repos[i].Branches {
					for k := range b.Repos[i].Branches[j].Agents {
						if b.Repos[i].Branches[j].Agents[k].Live == domain.LivenessRunning {
							b.Repos[i].Branches[j].Agents[k].Live = domain.LivenessUnknown
						}
					}
				}
			}
			return cockpitBoard(t, 100, 32, WithBoard(b))
		}, []string{"0 measured running", "1 unmeasured, not counted"}},
	}
	for _, c := range cases {
		got := frame(c.m())
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: the cockpit does not say %q:\n%s", c.name, want, got)
			}
		}
		for _, empty := range []string{"0 saved · 0 running · 0 done", "nothing needs you", "loop open"} {
			if strings.Contains(got, empty) {
				t.Errorf("%s: the cockpit drew %q:\n%s", c.name, empty, got)
			}
		}
	}
}

// Every acting key the other tabs have does nothing on the cockpit: it asks
// nothing, opens no form, and ends the board on no path. n is no tab's: it
// writes a task down from every tab, and TestNOpensTheTaskFormFromEveryTab
// says so.
func TestTheCockpitActsOnNothing(t *testing.T) {
	t.Parallel()
	remover, creator := &stubRemover{}, &stubCreator{}
	m := cockpitBoard(t, 100, 32, WithWorktreeRemover(remover), WithWorktreeCreator(creator),
		WithReviewStarter(&stubReviewer{}), WithTaskSaver(&stubSaver{}), WithTaskDrafter(&stubDrafter{}),
		WithHotkeyBinder(&stubBinder{}), WithLoopSchedule(&stubSchedule{state: ScheduleInactive}))
	for _, k := range []string{"x", "p", "v", "w", "o", "c", "i", "h", "t", "y", "a", "f", "/", "j"} {
		key(m, k)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.screen != screenCockpit || m.confirming.open() || m.form.open || m.hotkeys.open || m.filtering {
		t.Errorf("a key acted on the cockpit: screen %q, confirming %v, form %v", m.tabName(), m.confirming.open(), m.form.open)
	}
	if m.Chosen() != "" || m.Copied() != "" || m.Declined() {
		t.Errorf("the cockpit ended on %q / %q, declined %v", m.Chosen(), m.Copied(), m.Declined())
	}
}

// The theme's rule on the cockpit, with every section drawn and its help.
func TestEveryCockpitLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 60, 80} {
		for _, height := range []int{18, 32} {
			m := cockpitBoard(t, width, height)
			for _, helping := range []bool{false, true} {
				m.helping = helping
				lines := strings.Split(strings.TrimRight(frame(m), "\n"), "\n")
				if len(lines) > height {
					t.Errorf("at %dx%d (help %v) the cockpit is %d lines tall", width, height, helping, len(lines))
				}
				for _, line := range lines {
					if got := lipgloss.Width(line); got > width {
						t.Errorf("at %dx%d (help %v) a line is %d wide: %q", width, height, helping, got, line)
					}
				}
			}
		}
	}
}

// The local-work section lists every repository with uncommitted or unpushed
// work by its name without the owner, marked by what is local; an unreadable
// repository is marked unknown, and one whose only work is an open pull
// request, or whose trees are clean, is not listed.
func TestTheCockpitListsEveryRepositoryWithLocalWork(t *testing.T) {
	t.Parallel()
	b := fixture()
	b.Repos = append(b.Repos, domain.Repo{
		Name: "acme/pr-only", Path: "/code/acme/pr-only",
		Remote: &domain.Remote{Owner: "acme", Name: "pr-only"},
		Branches: []domain.Branch{
			{
				Name: "main", IsDefault: true, Upstream: &domain.Upstream{Ref: "origin/main"},
				Worktree: &domain.Worktree{Path: "/code/acme/pr-only", Main: true, DirtyKnown: true},
			},
			{
				Name: "feature", Upstream: &domain.Upstream{Ref: "origin/feature"},
				PR: &domain.PullRequest{Number: 9, State: domain.PROpen, HeadRef: "feature"},
			},
		},
	}, domain.Repo{
		Name: "flat", Path: "/code/flat",
		Branches: []domain.Branch{{
			Name: "main", IsDefault: true,
			Worktree: &domain.Worktree{Path: "/code/flat", Main: true},
		}},
	})
	m := cockpitBoard(t, 140, 40, WithBoard(b), WithGlyphs(theme.PlainWords()))
	var local string
	for _, line := range strings.Split(frame(m), "\n") {
		if strings.Contains(line, "dirty") || strings.Contains(line, "unknown ") {
			local += line + "\n"
		}
	}
	for _, want := range []string{"dirty unpushed mario", "unknown atlas", "unknown flat"} {
		if !strings.Contains(frame(m), want) {
			t.Errorf("the cockpit does not say %q:\n%s", want, frame(m))
		}
	}
	for _, absent := range []string{"terraform", "pr-only", "acme-example/mario"} {
		if strings.Contains(local, absent) {
			t.Errorf("the local-work section lists %q:\n%s", absent, local)
		}
	}
}

// A branch whose upstream is gone is not local work, even in a dirty or
// unmeasured worktree, while a live branch beside it is still drawn.
func TestAGoneBranchIsNotLocalWork(t *testing.T) {
	t.Parallel()
	b := fixture()
	b.Repos = append(b.Repos, domain.Repo{
		Name: "acme/gone", Path: "/code/acme/gone",
		Remote: &domain.Remote{Owner: "acme", Name: "gone"},
		Branches: []domain.Branch{
			{
				Name: "main", IsDefault: true, Upstream: &domain.Upstream{Ref: "origin/main"},
				Worktree: &domain.Worktree{Path: "/code/acme/gone", Main: true, DirtyKnown: true},
			},
			{
				Name: "merged", Upstream: &domain.Upstream{Ref: "origin/merged", Gone: true, Ahead: 2},
				Worktree: &domain.Worktree{Path: "/code/fences/merged/acme/gone", Dirty: 3, DirtyKnown: true},
			},
			{
				Name: "stale", Upstream: &domain.Upstream{Ref: "origin/stale", Gone: true},
				Worktree: &domain.Worktree{Path: "/code/fences/stale/acme/gone"},
			},
		},
	})
	m := cockpitBoard(t, 100, 40, WithBoard(b), WithGlyphs(theme.PlainWords()))
	var section string
	for _, line := range strings.Split(frame(m), "\n") {
		if strings.Contains(line, "dirty unpushed mario") {
			section = line
		}
	}
	if strings.Contains(section, "gone") {
		t.Errorf("the local-work section lists a repository whose only work is on gone branches:\n%s", section)
	}
	if !strings.Contains(section, "dirty unpushed mario") {
		t.Errorf("the live branch is no longer drawn:\n%s", section)
	}
}

// Under the font a repository is its marks and its name, and a git source
// that failed says local work is unknown rather than listing nothing.
func TestLocalWorkIsMarkedUnderTheFontAndAFailedGitIsSaid(t *testing.T) {
	t.Parallel()
	m := cockpitBoard(t, 100, 40, WithGlyphs(theme.NerdFont()))
	want := theme.NerdFont().StatusMark("dirty") + " " + theme.NerdFont().StatusMark("unpushed") + " mario"
	if got := ansi.Strip(frame(m)); !strings.Contains(got, want) {
		t.Errorf("the cockpit does not draw %q:\n%s", want, got)
	}
	b := fixture()
	b.Sources[0].Err = errors.New("git would not run")
	if got := frame(cockpitBoard(t, 100, 40, WithBoard(b))); !strings.Contains(got, "git is off or failed: local work unknown") {
		t.Errorf("a failed git source is not said:\n%s", got)
	}
}

// Many repositories are one line inside the terminal, and what does not fit
// is counted.
func TestLocalWorkIsOneLineInsideTheTerminal(t *testing.T) {
	t.Parallel()
	b := fixture()
	for i := 0; i < 40; i++ {
		b.Repos = append(b.Repos, domain.Repo{
			Name:     fmt.Sprintf("acme/a-rather-long-repository-%02d", i),
			Branches: []domain.Branch{{Name: "main", Upstream: &domain.Upstream{Ref: "origin/main", Ahead: 1}}},
		})
	}
	for _, width := range []int{50, 60, 80} {
		m := cockpitBoard(t, width, 32, WithBoard(b))
		got := frame(m)
		var local []string
		for _, line := range strings.Split(got, "\n") {
			if strings.Contains(line, "unpushed") {
				local = append(local, line)
			}
		}
		if len(local) != 1 || !strings.Contains(local[0], " more") {
			t.Errorf("at %d local work is not one line counting its overflow: %q", width, local)
		}
		for _, line := range strings.Split(got, "\n") {
			if w := lipgloss.Width(line); w > width {
				t.Errorf("at %d a line is %d wide: %q", width, w, line)
			}
		}
	}
}

// The local-work line opens the repo card, under its title and above the
// ranked rows.
func TestLocalWorkOpensTheRepoCard(t *testing.T) {
	t.Parallel()
	got := ansi.Strip(frame(cockpitBoard(t, 100, 40, WithGlyphs(theme.PlainWords()))))
	repos, local, rows := strings.Index(got, "repos · "), strings.Index(got, "dirty unpushed mario"), strings.Index(got, "full-status")
	if repos < 0 || local < 0 || rows < 0 || repos > local || local > rows {
		t.Errorf("the local-work line does not open the repo card:\n%s", got)
	}
}

// The local-work line has no heading and no count, orders its repositories by
// their last update, newest first and a repository with no reading last, and
// a click on a name selects that repository on the repos tab.
func TestLocalWorkIsOrderedByLastUpdateAndANameClickSelectsIt(t *testing.T) {
	t.Parallel()
	b := fixture()
	for i, name := range []string{"older", "never", "newer"} {
		repo := domain.Repo{
			Name:     "acme/" + name,
			Branches: []domain.Branch{{Name: "main", Upstream: &domain.Upstream{Ref: "origin/main", Ahead: 1}}},
		}
		if name != "never" {
			repo.Activity.Last = now.Add(-time.Duration(10-i) * time.Hour)
		}
		b.Repos = append(b.Repos, repo)
	}
	m := cockpitBoard(t, 160, 40, WithBoard(b), WithGlyphs(theme.PlainWords()))
	got := ansi.Strip(frame(m))
	if strings.Contains(got, "local work") {
		t.Errorf("the cockpit still draws a local-work heading:\n%s", got)
	}
	var line string
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, "older") {
			line = l
			break
		}
	}
	newer, older, never := strings.Index(line, "newer"), strings.Index(line, "older"), strings.Index(line, "never")
	if newer >= older || older >= never {
		t.Errorf("the line is not newest first with no reading last: %q", line)
	}

	clickOn(t, m, "unpushed never")
	if m.screen != screenBoard {
		t.Fatalf("a click on a name did not open the repos tab")
	}
	if r, ok := m.selected(); !ok || r.repo.Slug() != "acme/never" {
		t.Errorf("a click on never selected %+v", r.repo)
	}
}

// The tasks tab's sections and the cockpit count the library in the same
// buckets, so neither says a number the other cannot.
func TestTheCockpitAndTheTasksTabCountTheSameBuckets(t *testing.T) {
	t.Parallel()
	states := stubTaskStates{list: TaskList{Tasks: []LibraryTask{
		savedTask("a", TaskSaved), savedTask("b", TaskRunning),
		savedTask("c", TaskDone), savedTask("d", TaskStateUnknown),
	}}}
	if got, want := ansi.Strip(frame(cockpitBoard(t, 140, 40, WithTaskStates(states)))), "1 saved · 1 running · 1 done · 1 unknown"; !strings.Contains(got, want) {
		t.Errorf("the cockpit does not count %q:\n%s", want, got)
	}
	got := ansi.Strip(frame(libraryBoard(t, states)))
	for _, want := range []string{"saved · 1", "running · 1", "done · 1", "unknown · 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("the tasks tab has no section %q:\n%s", want, got)
		}
	}
}

// The task-loop card is first, then the repo card, then the quota card:
// stacked in that order on a narrow terminal, and on a wide one the task loop
// left of the repos on the same rows, the quota under both.
func TestTheCardsAreTaskLoopThenReposThenQuota(t *testing.T) {
	t.Parallel()
	row := func(lines []string, title string) (int, int) {
		for i, l := range lines {
			if at := strings.Index(l, "╭─ "+title); at >= 0 {
				return i, at
			}
		}
		return -1, -1
	}
	for _, width := range []int{80, 140} {
		lines := strings.Split(ansi.Strip(frame(cockpitBoard(t, width, 48, WithQuota(&stubQuota{board: quotaFixture})))), "\n")
		loop, loopAt := row(lines, "task loop")
		repos, reposAt := row(lines, "repos")
		quota, _ := row(lines, "quota")
		if loop < 0 || repos < 0 || quota < 0 {
			t.Fatalf("at %d a card is missing:\n%s", width, strings.Join(lines, "\n"))
		}
		side := width >= cockpitWide
		if side && (loop != repos || loopAt > reposAt || quota < repos) || !side && (loop > repos || repos > quota) {
			t.Errorf("at %d the cards are not task loop, repos, quota:\n%s", width, strings.Join(lines, "\n"))
		}
	}
}

// The cockpit draws no overview button, yet o still asks to start one and
// `?` still lists it; and neighbouring cards are one blank cell apart, side
// by side and stacked, at a wide and a narrow terminal alike.
func TestTheCockpitHasNoOverviewButtonAndItsCardsAreApart(t *testing.T) {
	t.Parallel()
	for _, width := range []int{60, 140} {
		m := cockpitBoard(t, width, 60, WithOverviewStarter(&stubOverview{}))
		if got := ansi.Strip(frame(m)); strings.Contains(got, "get overview") {
			t.Errorf("at %d an overview button is drawn:\n%s", width, got)
		}
		lines, _ := m.cockpitLines()
		cards := 0
		for i, l := range lines {
			l = ansi.Strip(l)
			if strings.HasPrefix(l, "╭") {
				cards++
				if i > 0 && strings.TrimSpace(ansi.Strip(lines[i-1])) != "" {
					t.Errorf("at %d the card at row %d touches the one above: %q", width, i, ansi.Strip(lines[i-1]))
				}
			}
			if at := strings.Index(l, "╮"); at >= 0 && at+len("╮") < len(l) && !strings.HasPrefix(l[at+len("╮"):], " ╭") {
				t.Errorf("at %d two cards side by side are not one cell apart: %q", width, l)
			}
		}
		if cards < 3 {
			t.Errorf("at %d only %d cards start a row", width, cards)
		}

		key(m, "?")
		if got := ansi.Strip(frame(m)); !strings.Contains(got, "ask claude for an overview") {
			t.Errorf("at %d ? does not list o:\n%s", width, got)
		}
		key(m, "esc")
		key(m, "o")
		if !m.confirming.open() || m.confirming.kind != getOverview {
			t.Errorf("at %d o did not ask to start an overview", width)
		}
	}
}
