package tui

import (
	"context"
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

type stubTaskStates struct {
	list TaskList
	err  error
}

func (s stubTaskStates) TaskStates(context.Context) (TaskList, error) { return s.list, s.err }

// libraryBoard is the fixture board with the library wired and read once,
// which is what the tasks tab does.
func libraryBoard(t testing.TB, states TaskStates, opts ...Option) *Model {
	t.Helper()
	m := New(stubSource{}, append([]Option{
		onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
		WithTaskStates(states),
	}, opts...)...)
	showTab(m, "tasks")
	leaveTaskFind(m)
	if cmd := m.refreshLibrary(); cmd != nil {
		m.Update(cmd())
	}
	return m
}

func savedTask(title string, state TaskState) LibraryTask {
	return LibraryTask{ID: strings.ReplaceAll(title, " ", "-"), Title: title, Created: now.Add(-3 * time.Hour), State: state}
}

func TestTheTasksTabIsTheLibraryAndReposBringsTheBoardBack(t *testing.T) {
	t.Parallel()
	m := libraryBoard(t, stubTaskStates{})
	if got := frame(m); !underlined(got, m.tabLine(), "3 tasks") || !strings.Contains(got, "find │") {
		t.Errorf("2 did not put the task library in front of the board:\n%s", got)
	}
	showTab(m, "repos")
	if m.screen != screenBoard {
		t.Error("1 did not bring the board back")
	}
}

// Each of the three states the queue can decide is drawn as its own word.
func TestEveryTaskIsDrawnInTheStateTheQueueDecided(t *testing.T) {
	t.Parallel()
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{
		savedTask("write the docs", TaskSaved),
		savedTask("fix the flake", TaskRunning),
		savedTask("ship the board", TaskDone),
	}}})

	got := frame(m)
	if strings.Contains(got, "saved   write the docs") || !strings.Contains(got, "unknown    write the docs") {
		t.Errorf("a saved row draws a state word, which its group heading already says:\n%s", got)
	}
	for _, want := range []string{"running fix the flake", "1 saved · 1 running · 1 done"} {
		if !strings.Contains(got, want) {
			t.Errorf("the screen does not say %q:\n%s", want, got)
		}
	}
	key(m, "f")
	if got := frame(m); !strings.Contains(got, "done    ship the board") {
		t.Errorf("the done section does not draw its task done:\n%s", got)
	}
}

// A task the library records done names the pull request that finished it,
// linked to its page, and the heading counts it done.
func TestADoneTaskNamesThePullRequestThatFinishedIt(t *testing.T) {
	t.Parallel()
	done := savedTask("ship the board", TaskDone)
	done.PullRequest = "https://github.com/morris-frank/cappy/pull/466"
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{done, savedTask("write the docs", TaskSaved)}}}, WithSize(160, 32), WithGlyphs(theme.NerdFont()))

	key(m, "f")
	got := frame(m)
	for _, want := range []string{"done    ship the board morris-frank/cappy#466", "1 saved · 0 running · 1 done"} {
		if !strings.Contains(got, want) {
			t.Errorf("the screen does not say %q:\n%s", want, got)
		}
	}
	if !strings.Contains(m.Render(), "\x1b]8;;"+done.PullRequest+"\a") {
		t.Error("the pull request is not a hyperlink to its page")
	}
}

// A queue that would not answer has not said nothing was claimed: every state
// is unknown, and the reason is on the screen.
func TestAStateNothingCouldReadIsUnknownAndNotSaved(t *testing.T) {
	t.Parallel()
	m := libraryBoard(t, stubTaskStates{list: TaskList{
		Tasks:    []LibraryTask{savedTask("fix the flake", TaskStateUnknown)},
		StateErr: errors.New("the run log would not open"),
	}})

	got := frame(m)
	if !strings.Contains(got, "unknown fix the flake") {
		t.Errorf("an unread state is not drawn as unknown:\n%s", got)
	}
	if strings.Contains(got, "saved · 1") {
		t.Errorf("an unread state is drawn as saved:\n%s", got)
	}
	if !strings.Contains(got, "states unknown: the run log would not open") {
		t.Errorf("the screen does not say why the states are unknown:\n%s", got)
	}
	if TaskState(0) != TaskStateUnknown {
		t.Error("the zero state is not unknown, so an undecided row would claim something")
	}
}

func TestAnUnwiredOrRefusedLibraryIsSaidRatherThanDrawnEmpty(t *testing.T) {
	t.Parallel()
	m := libraryBoard(t, nil)
	if got := frame(m); !strings.Contains(got, "not wired") {
		t.Errorf("an unwired library is drawn as an empty one:\n%s", got)
	}
	m = libraryBoard(t, stubTaskStates{err: errors.New("permission denied")})
	if got := frame(m); !strings.Contains(got, "cappy-worker: permission denied") {
		t.Errorf("a refused library is drawn as an empty one:\n%s", got)
	}
}

// No key acts on a listed task: the screen starts, claims and removes nothing.
// n opens the one form that writes a task down, and task_test.go holds it.
func TestTheTaskLibraryScreenActsOnNothing(t *testing.T) {
	t.Parallel()
	remover, reviewer, saver := &stubRemover{}, &stubReviewer{}, &stubSaver{}
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{savedTask("a task", TaskSaved)}}},
		WithWorktreeRemover(remover), WithReviewStarter(reviewer), WithTaskSaver(saver))

	for _, k := range []string{"x", "w", "v", "c", "y", "enter", "h", "f", "s", "t"} {
		key(m, k)
		if m.screen != screenTasks {
			t.Fatalf("%q left the task library", k)
		}
	}
	if remover.calls > 0 || reviewer.calls > 0 || saver.calls > 0 {
		t.Errorf("the task library acted: %d removal(s), %d review(s), %d save(s)", remover.calls, reviewer.calls, saver.calls)
	}
	if m.confirming.open() || m.form.open {
		t.Error("the task library opened one of the board's questions")
	}
	if m.Copied() != "" || m.Chosen() != "" {
		t.Error("the task library produced a result")
	}
}

// Each row carries where its task was written down, and a task saved before
// origins were recorded says unknown rather than borrowing one.
func TestEachTaskRowNamesItsOriginAndAnUnrecordedOneIsUnknown(t *testing.T) {
	t.Parallel()
	fromChat := savedTask("fix the flake", TaskSaved)
	fromChat.Origin = "telegram"
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{fromChat, savedTask("write the docs", TaskSaved)}}})

	got := frame(m)
	for _, want := range []string{"telegram   fix the flake", "unknown    write the docs"} {
		if !strings.Contains(got, want) {
			t.Errorf("the screen does not say %q:\n%s", want, got)
		}
	}

	m = libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{fromChat}}}, WithGlyphs(theme.NerdFont()))
	if want := theme.NerdFont().Origin("telegram") + " fix the flake"; !strings.Contains(frame(m), want) {
		t.Errorf("under the font the origin is not its mark %q:\n%s", want, frame(m))
	}
}

// A row names its sender by the shortest local-part prefix that tells the
// listed tasks' senders apart, and a lone sender by its first letter.
func TestEachTaskRowNamesItsSenderByTheShortestPrefixThatTellsThemApart(t *testing.T) {
	t.Parallel()
	byMaude := savedTask("fix the flake", TaskSaved)
	byMaude.Origin = "api:maude@example.com"
	byMario := savedTask("write the docs", TaskSaved)
	byMario.Origin = "api:mario@example.com"

	got := frame(libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{byMaude, byMario}}}))
	for _, want := range []string{"api        mau.@ fix the flake", "api        mar.@ write the docs"} {
		if !strings.Contains(got, want) {
			t.Errorf("the screen does not say %q:\n%s", want, got)
		}
	}

	got = frame(libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{byMaude}}}))
	if want := "api        m.@ fix the flake"; !strings.Contains(got, want) {
		t.Errorf("a lone sender is not drawn as %q:\n%s", want, got)
	}
}

func TestEveryTaskLibraryLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	long := savedTask("a title long enough to need clipping on every one of the narrow terminals it is drawn on", TaskRunning)
	long.Origin = "chat-reply"
	finished := savedTask("a title long enough to need clipping on every one of the narrow terminals it is drawn on", TaskDone)
	finished.PullRequest = "https://github.example.com/an-organisation-with-a-long-name/a-repository/pull/12345"
	for _, width := range []int{50, 60, 80} {
		for _, list := range []TaskList{
			{Tasks: []LibraryTask{long, long}},
			{Tasks: []LibraryTask{finished, long}},
			{Tasks: []LibraryTask{long}, StateErr: errors.New("agentrun: queue has no run log; a claimed task cannot be told from a finished one")},
		} {
			m := libraryBoard(t, stubTaskStates{list: list}, WithSize(width, 32))
			for _, helping := range []bool{false, true} {
				m.helping = helping
				for _, line := range strings.Split(strings.TrimRight(frame(m), "\n"), "\n") {
					if got := lipgloss.Width(line); got > width {
						t.Errorf("at %d columns a line is %d wide: %q", width, got, line)
					}
				}
			}
		}
	}
}

// taskWithPrompt is a saved task carrying the prompt the preview draws.
func taskWithPrompt(title string, state TaskState, prompt string) LibraryTask {
	task := savedTask(title, state)
	task.Prompt = prompt
	return task
}

// previewPane is what the frame draws under the library's second rule and
// above its last: the pane previewing the selected task.
func previewPane(t *testing.T, m *Model) string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(frame(m), "\n"), "\n")
	var rules []int
	for i, line := range lines {
		if strings.HasPrefix(line, "────") {
			rules = append(rules, i)
		}
	}
	if len(rules) < 3 {
		return ""
	}
	return strings.Join(lines[rules[len(rules)-2]+1:rules[len(rules)-1]], "\n")
}

// The pane under the library previews the selected task — its title, its
// state, the pull request that finished it and its prompt folded to the pane —
// and up and down choose which.
func TestThePaneUnderTheLibraryPreviewsTheSelectedTask(t *testing.T) {
	t.Parallel()
	done := taskWithPrompt("ship the board", TaskDone, "draw the board and ship it")
	done.PullRequest = "https://github.com/morris-frank/cappy/pull/466"
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{
		taskWithPrompt("write the docs", TaskSaved, "write the docs for every verb, one paragraph each, and link them from the readme so nobody has to guess"),
		done,
	}}}, WithSize(60, 32))

	pane := previewPane(t, m)
	for _, want := range []string{"write the docs", "saved", "write the docs for every verb"} {
		if !strings.Contains(pane, want) {
			t.Errorf("the pane does not say %q:\n%s", want, pane)
		}
	}
	if !strings.Contains(pane, "nobody has to guess") {
		t.Errorf("the prompt was cut rather than folded to the pane:\n%s", pane)
	}

	key(m, "f")
	pane = previewPane(t, m)
	for _, want := range []string{"ship the board", "done", "morris-frank/cappy#466", "draw the board and ship it"} {
		if !strings.Contains(pane, want) {
			t.Errorf("after down the pane does not say %q:\n%s", want, pane)
		}
	}
	if strings.Contains(pane, "write the docs") {
		t.Errorf("after down the pane still previews the first task:\n%s", pane)
	}

	key(m, "f")
	if pane = previewPane(t, m); !strings.Contains(pane, "write the docs") {
		t.Errorf("f did not bring the first task back into the pane:\n%s", pane)
	}
}

// A task with no prompt says so in the pane rather than drawing it blank.
func TestATaskWithNoPromptSaysSoInThePane(t *testing.T) {
	t.Parallel()
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{savedTask("write the docs", TaskSaved)}}}, WithSize(60, 32))
	if pane := previewPane(t, m); !strings.Contains(pane, "no prompt") {
		t.Errorf("the pane does not say the task has no prompt:\n%s", pane)
	}
}

// A short terminal keeps the library and drops the pane.
func TestAShortTerminalDropsThePreviewPaneFirst(t *testing.T) {
	t.Parallel()
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{
		taskWithPrompt("write the docs", TaskSaved, "the prompt itself"),
	}}}, WithSize(60, 16), WithGlyphs(theme.NerdFont()))
	got := frame(m)
	if !strings.Contains(got, "write the docs") {
		t.Errorf("a short terminal lost the library:\n%s", got)
	}
	if strings.Contains(got, "the prompt itself") {
		t.Errorf("a short terminal kept the pane:\n%s", got)
	}
	if lines := strings.Count(got, "\n"); lines > 16 {
		t.Errorf("the frame is %d lines on a 16-line terminal", lines)
	}
}

// Every line of the pane fits at 50, 60 and 80 columns, a long prompt, title
// and pull request included, and the frame is exactly the terminal's height.
func TestEveryTaskPreviewLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	long := taskWithPrompt("a title long enough to need clipping on every one of the narrow terminals it is drawn on", TaskDone,
		"# A heading\n\n"+strings.Repeat("a prompt long enough to fold over many lines of the pane ", 12)+"\nanunbrokenwordlongerthananyterminalthispaneisdrawnonatallwhatsoeverreally")
	long.PullRequest = "https://github.example.com/an-organisation-with-a-long-name/a-repository/pull/12345"
	for _, width := range []int{50, 60, 80} {
		m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{long, long}}}, WithSize(width, 32))
		got := strings.TrimRight(frame(m), "\n")
		for _, line := range strings.Split(got, "\n") {
			if w := lipgloss.Width(line); w > width {
				t.Errorf("at %d columns a line is %d wide: %q", width, w, line)
			}
		}
		if lines := strings.Count(got, "\n") + 1; lines != 32 {
			t.Errorf("at %d columns the frame is %d lines on a 32-line terminal", width, lines)
		}
	}
}

// findBoard is the library on its tasks tab as it opens, with / pressed: the
// find field has focus.
func findBoard(t *testing.T, tasks []LibraryTask, opts ...Option) *Model {
	t.Helper()
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: tasks}}, opts...)
	showTab(m, "repos")
	showTab(m, "tasks")
	if cmd := m.refreshLibrary(); cmd != nil {
		m.Update(cmd())
	}
	key(m, "/")
	return m
}

func findTasks() []LibraryTask {
	return []LibraryTask{
		taskWithPrompt("write the docs", TaskSaved, "one paragraph per verb"),
		taskWithPrompt("fix the flake", TaskSaved, "the watch test times out on CI"),
		taskWithPrompt("ship the board", TaskDone, "draw it and merge"),
	}
}

// The tab opens on its first task, every visit, and / gives the find field
// focus; the shortcut bar says so.
func TestTheTasksTabOpensOnTheFirstTaskAndSlashFocusesTheFind(t *testing.T) {
	t.Parallel()
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: findTasks()}})
	showTab(m, "repos")
	showTab(m, "tasks")
	if !m.taskListFocus || m.taskFind.Focused() {
		t.Fatal("the tasks tab opened with the find field focused, not the list")
	}
	if task, ok := m.selectedTask(); !ok || task.Title != "write the docs" {
		t.Errorf("the tab opened on %q, want the first task", task.Title)
	}
	if got := frame(m); !strings.Contains(got, "/ find") || strings.Contains(got, "↑ find") {
		t.Errorf("the shortcut bar does not offer / for find:\n%s", got)
	}
	key(m, "/")
	if m.taskListFocus || !m.taskFind.Focused() || m.taskQuery() != "" {
		t.Fatalf("/ did not focus an empty find field: list %v, query %q", m.taskListFocus, m.taskQuery())
	}
}

// Typing in the field narrows the list by a case-insensitive subsequence of
// the title or the prompt.
func TestTheFindFieldNarrowsFuzzily(t *testing.T) {
	t.Parallel()
	m := findBoard(t, findTasks())
	typeText(m, "FX FLK")
	got := frame(m)
	if !strings.Contains(got, "find │ FX FLK") || !strings.Contains(got, "fix the flake") ||
		strings.Contains(got, "write the docs") || strings.Contains(got, "ship the board") {
		t.Errorf("FX FLK did not narrow the list to fix the flake:\n%s", got)
	}
	if !strings.Contains(got, "1 match") {
		t.Errorf("the header does not count the matches:\n%s", got)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	typeText(m, "ci")
	if got := frame(m); !strings.Contains(got, "fix the flake") || strings.Contains(got, "write the docs") {
		t.Errorf("ci did not match the prompt:\n%s", got)
	}
	typeText(m, "zz")
	if got := frame(m); !strings.Contains(got, "no title or prompt matches cizz") {
		t.Errorf("a find matching nothing is not said:\n%s", got)
	}
}

// While the field has focus the tab's letters and the digits are text; tab
// still changes tab, and the controls row's new-task button still opens its form.
func TestTheFindFieldTakesLettersAndDigitsButNotTab(t *testing.T) {
	t.Parallel()
	m := findBoard(t, findTasks(), WithTaskSaver(&stubSaver{}), WithTaskDrafter(drafted()))
	typeText(m, "nsi3")
	if m.form.open || m.confirming.open() || m.screen != screenTasks || m.taskQuery() != "nsi3" {
		t.Fatalf("n, s, i and 3 acted rather than typed: query %q, screen %v", m.taskQuery(), m.screen)
	}

	clickOn(t, m, "n new task")
	if !m.form.open {
		t.Error("the new-task button was not clickable while the field had focus")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	pressTab(m, false)
	if m.screen == screenTasks {
		t.Error("tab was trapped by the find field")
	}
}

// Down moves focus to the first row, where the keys act again; up from the
// first row gives it back to the field.
func TestDownLeavesTheFieldAndUpFromTheFirstRowReturns(t *testing.T) {
	t.Parallel()
	m := findBoard(t, findTasks())
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if !m.taskListFocus || m.libraryCursor != 0 {
		t.Fatalf("down did not select the first row: focus %v, cursor %d", m.taskListFocus, m.libraryCursor)
	}
	if got := frame(m); !strings.Contains(got, theme.SelectionBar+" ") || !strings.Contains(got, "/ find") {
		t.Errorf("the list's focus is not drawn:\n%s", got)
	}
	key(m, "down")
	key(m, "up")
	if !m.taskListFocus {
		t.Fatal("up from the second row left the list")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.taskListFocus {
		t.Error("up from the first row did not return to the field")
	}
}

// The field, the narrowed list and both footers fit every terminal.
func TestEveryFindLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 60, 80} {
		m := findBoard(t, findTasks(), WithSize(width, 32))
		typeText(m, strings.Repeat("a long find nobody would type ", 4))
		for _, focus := range []bool{false, true} {
			m.taskListFocus = focus
			for _, line := range strings.Split(strings.TrimRight(frame(m), "\n"), "\n") {
				if got := lipgloss.Width(line); got > width {
					t.Errorf("at %d columns a line is %d wide: %q", width, got, line)
				}
			}
		}
	}
}

// stubTaskDeleter refuses what refused names and counts what it deleted.
type stubTaskDeleter struct {
	refused map[string]error
	deleted []string
}

func (d *stubTaskDeleter) CheckDelete(_ context.Context, task string) error { return d.refused[task] }

func (d *stubTaskDeleter) DeleteTask(_ context.Context, task string) (string, error) {
	if err := d.refused[task]; err != nil {
		return "", err
	}
	d.deleted = append(d.deleted, task)
	return "deleted " + task, nil
}

func deleteBoard(t *testing.T, d *stubTaskDeleter) *Model {
	t.Helper()
	return libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{
		savedTask("write the docs", TaskSaved),
		savedTask("fix the flake", TaskDone),
	}}}, WithTaskDeleter(d))
}

func TestDAsksAndOnlyYDeletesTheTask(t *testing.T) {
	t.Parallel()
	d := &stubTaskDeleter{}
	m := deleteBoard(t, d)
	key(m, "d")
	if m.confirming.kind != deleteTask || m.confirming.target != "write-the-docs" {
		t.Fatalf("d did not ask about the selected task: %+v", m.confirming)
	}
	if got := frame(m); !strings.Contains(got, "delete write-the-docs?") {
		t.Errorf("the question does not name the task:\n%s", got)
	}
	if len(d.deleted) != 0 {
		t.Fatal("the question deleted before it was answered")
	}
	_, cmd := m.Update(keyPress("y"))
	if len(d.deleted) != 1 || d.deleted[0] != "write-the-docs" {
		t.Fatalf("y deleted %v", d.deleted)
	}
	if cmd == nil || m.Declined() || m.notice != "deleted write-the-docs" {
		t.Errorf("refreshed %v, declined %v, notice %q", cmd != nil, m.Declined(), m.notice)
	}
}

func TestDecliningADeleteDeletesNothingAndIsTheCommandsOutcome(t *testing.T) {
	t.Parallel()
	d := &stubTaskDeleter{}
	m := deleteBoard(t, d)
	key(m, "d")
	key(m, "n")
	if len(d.deleted) != 0 || !m.Declined() {
		t.Errorf("deleted %v, declined %v", d.deleted, m.Declined())
	}
}

// A task the rule refuses asks nothing: the refusal is a toast, its reason in
// the bar.
func TestATaskSomethingActedOnIsRefusedWithAToastAndAsksNothing(t *testing.T) {
	t.Parallel()
	d := &stubTaskDeleter{refused: map[string]error{"write-the-docs": errors.New("write-the-docs is scheduled; unschedule it first")}}
	m := deleteBoard(t, d)
	key(m, "d")
	if m.confirming.open() {
		t.Fatal("a refused task was asked about")
	}
	got := frame(m)
	if !strings.Contains(got, failedToast) || !strings.Contains(got, "unschedule it first") {
		t.Errorf("the refusal is not a toast with its reason:\n%s", got)
	}
}

func TestAClickOnTheDeleteButtonAsks(t *testing.T) {
	t.Parallel()
	m := deleteBoard(t, &stubTaskDeleter{})
	clickOn(t, m, "d delete")
	if m.confirming.kind != deleteTask {
		t.Error("a click on the delete button did not ask")
	}
}

// stubTaskStarter refuses what refused names and records what it started.
type stubTaskStarter struct {
	refused map[string]error
	started []string
}

func (s *stubTaskStarter) StartTask(_ context.Context, task string) (string, error) {
	if err := s.refused[task]; err != nil {
		return "", err
	}
	s.started = append(s.started, task)
	return "started " + task, nil
}

func startBoard(t *testing.T, s *stubTaskStarter) *Model {
	t.Helper()
	return libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{
		savedTask("write the docs", TaskSaved),
		savedTask("chase the trial", TaskRunning),
		savedTask("fix the flake", TaskDone),
	}}}, WithTaskStarter(s))
}

func TestSAsksAndOnlyYStartsTheTaskOutsideTheLoop(t *testing.T) {
	t.Parallel()
	s := &stubTaskStarter{}
	m := startBoard(t, s)
	key(m, "down") // past the running group to the saved task
	key(m, "s")
	if m.confirming.kind != startTask || m.confirming.target != "write-the-docs" {
		t.Fatalf("s did not ask about the selected task: %+v", m.confirming)
	}
	if got := frame(m); !strings.Contains(got, "start write-the-docs now?") {
		t.Errorf("the question does not name the task:\n%s", got)
	}
	if len(s.started) != 0 {
		t.Fatal("the question started before it was answered")
	}
	_, cmd := m.Update(keyPress("y"))
	if len(s.started) != 1 || s.started[0] != "write-the-docs" {
		t.Fatalf("y started %v", s.started)
	}
	if cmd == nil || m.Declined() || m.notice != "started write-the-docs" {
		t.Errorf("refreshed %v, declined %v, notice %q", cmd != nil, m.Declined(), m.notice)
	}
}

func TestDecliningAStartStartsNothing(t *testing.T) {
	t.Parallel()
	s := &stubTaskStarter{}
	m := startBoard(t, s)
	key(m, "down")
	key(m, "s")
	key(m, "n")
	if len(s.started) != 0 || !m.Declined() {
		t.Errorf("started %v, declined %v", s.started, m.Declined())
	}
}

// The find field takes s as a letter, and nothing is asked or started.
func TestSIsTextInTheFindField(t *testing.T) {
	t.Parallel()
	s := &stubTaskStarter{}
	m := startBoard(t, s)
	key(m, "/")
	key(m, "s")
	if m.taskFind.Value() != "s" || m.confirming.open() || len(s.started) != 0 {
		t.Errorf("s in the find field: field %q, asked %v, started %v", m.taskFind.Value(), m.confirming.open(), s.started)
	}
}

// A running or done task is refused in words before anything is asked.
func TestARunningOrDoneTaskIsRefusedInWordsAndAsksNothing(t *testing.T) {
	t.Parallel()
	for _, steps := range [][]string{nil, {"f"}} {
		s := &stubTaskStarter{}
		m := startBoard(t, s)
		for _, k := range steps {
			key(m, k)
		}
		key(m, "s")
		if m.confirming.open() || len(s.started) != 0 {
			t.Fatalf("after %v a running or done task was asked about or started", steps)
		}
		if got := frame(m); !strings.Contains(got, failedToast) || !strings.Contains(got, "already") {
			t.Errorf("after %v the refusal is not a toast in words:\n%s", steps, got)
		}
	}
}

// The worker's refusal — a 403 among them — is the answer, as a toast.
func TestTheWorkersRefusalToStartIsAToast(t *testing.T) {
	t.Parallel()
	s := &stubTaskStarter{refused: map[string]error{"write-the-docs": errors.New("403: not entitled to backlog-start")}}
	m := startBoard(t, s)
	key(m, "down")
	key(m, "s")
	key(m, "y")
	if got := frame(m); !strings.Contains(got, failedToast) || !strings.Contains(got, "not entitled") {
		t.Errorf("the refusal is not a toast with its reason:\n%s", got)
	}
}

func TestStartIsInTheHelpTheFooterAndTheControlsRow(t *testing.T) {
	t.Parallel()
	m := startBoard(t, &stubTaskStarter{})
	if got := frame(m); !strings.Contains(got, "s start") {
		t.Errorf("neither the controls row nor the footer names s:\n%s", got)
	}
	clickOn(t, m, "s start")
	if m.confirming.kind == startTask {
		t.Error("a click on start asked about a running task")
	}
	key(m, "?")
	if got := frame(m); !strings.Contains(got, "start the selected saved task now") {
		t.Errorf("? does not list s:\n%s", got)
	}
}

type stubOpenSummary struct {
	summary OpenSummary
	err     error
}

func (s stubOpenSummary) OpenSummary(context.Context) (OpenSummary, error) { return s.summary, s.err }

// summaryBoard is the tasks tab with a question, a saved task and the open
// summary wired and read.
func summaryBoard(t *testing.T, s stubOpenSummary) *Model {
	t.Helper()
	tasks := stubTaskStates{list: TaskList{Tasks: []LibraryTask{savedTask("write the digest", TaskSaved)}}}
	return questionsBoard(t, &stubQuestions{list: openQuestions()[:1]}, 140, 32, WithTaskStates(tasks), WithOpenSummary(s))
}

// lineOf is the first line of the frame holding text, or -1.
func lineOf(frame, text string) int {
	for i, line := range strings.Split(frame, "\n") {
		if strings.Contains(line, text) {
			return i
		}
	}
	return -1
}

// The summary is in the column right of the list, drawn as markdown, says
// it is a model's reading and how old it is, and is never selected; too
// narrow for the column beside the list, it is not drawn.
func TestTheOpenSummaryIsAMarkdownColumnRightOfTheList(t *testing.T) {
	t.Parallel()
	m := summaryBoard(t, stubOpenSummary{summary: OpenSummary{Text: "Two lanes wait on the **corpus**.", Tasks: 2, ComposedAt: now.Add(-3 * time.Hour)}})
	got := ansi.Strip(frame(m))
	asking, saved := lineOf(got, "asking · 1"), lineOf(got, "saved · 1")
	summary, body := lineOf(got, "open summary · inferred · 3h ago"), lineOf(got, "Two lanes wait on the corpus.")
	if asking < 0 || saved < 0 || summary < 0 || body < 0 || asking >= saved || summary >= body {
		t.Fatalf("want the questions over the library and the inferred summary beside it:\n%s", got)
	}
	lines := strings.Split(got, "\n")
	if list, side := strings.Index(lines[saved], "saved · 1"), strings.Index(lines[summary], "open summary"); side <= list+libraryMinWidth/2 {
		t.Errorf("the summary at column %d is not right of the list at %d:\n%s", side, list, got)
	}
	key(m, "down")
	if task, ok := m.selectedTask(); !ok || task.Title != "write the digest" {
		t.Errorf("down from the question selected %+v, want the task", task)
	}
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 32})
	if got := ansi.Strip(frame(m)); strings.Contains(got, "open summary") {
		t.Errorf("at 70 columns the summary squeezed in beside the list:\n%s", got)
	}
}

func TestAnUnreadOpenSummaryIsAQuestionMarkAndNoneComposedIsNoSection(t *testing.T) {
	t.Parallel()
	got := frame(summaryBoard(t, stubOpenSummary{err: errors.New("Digest: unexpected end of JSON input")}))
	if line := lineOf(got, "open summary"); line < 0 || !strings.Contains(strings.Split(got, "\n")[line], "open summary · ?") {
		t.Errorf("an unread summary is not drawn as ?:\n%s", got)
	}
	if got := frame(summaryBoard(t, stubOpenSummary{})); strings.Contains(got, "open summary") {
		t.Errorf("a summary nobody composed drew a section:\n%s", got)
	}
}

// s and d are the first line of the selected task's block, in the right
// column and in the quickview alike, and a click on start asks what s asks.
func TestAClickOnThePreviewsStartButtonAsksTheStartQuestion(t *testing.T) {
	t.Parallel()
	for _, width := range []int{60, 100} {
		m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{
			savedTask("write the docs", TaskSaved),
		}}}, WithTaskStarter(&stubTaskStarter{}), WithTaskDeleter(&stubTaskDeleter{}), WithSize(width, 32))
		if strings.Contains(ansi.Strip(strings.Split(frame(m), "\n")[m.controlLine()]), "s start") {
			t.Errorf("at %d the controls row still draws the start button", width)
		}
		clickOn(t, m, "s start")
		if m.confirming.kind != startTask || m.confirming.target != "write-the-docs" {
			t.Errorf("at %d a click on the preview's start button asked %+v", width, m.confirming)
		}
	}
}

// The loop's shield is the plan tab's controls row, at its right edge; the
// tasks tab's row draws none.
func TestTheLoopShieldIsAtThePlanControlsRowsRightEdge(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 100} {
		m := loopBoard(t, width, WithLoopSchedule(&stubSchedule{state: ScheduleInactive}),
			WithTaskSaver(&stubSaver{}), WithTaskDrafter(drafted()), WithTaskSchedules(&stubTaskSchedules{}))
		if x, _ := cellOf(t, m, "inactive"); x+theme.Cells("inactive)") != m.width {
			t.Errorf("at %d the shield is drawn ending at %d, want %d", width, x+theme.Cells("inactive)"), m.width)
		}
		showTab(m, "tasks")
		leaveTaskFind(m)
		if row := ansi.Strip(strings.Split(frame(m), "\n")[m.controlLine()]); strings.Contains(row, "inactive") {
			t.Errorf("at %d the tasks tab's controls row still draws the shield: %q", width, row)
		}
	}
}

// The list takes the left column's whole height, with no wave history under
// it, and a click selects the row it lands on.
func TestTheListTakesTheWholeColumnAndAClickSelectsItsRow(t *testing.T) {
	t.Parallel()
	var tasks []LibraryTask
	for i := 1; i <= 40; i++ {
		tasks = append(tasks, savedTask(fmt.Sprintf("task %02d", i), TaskSaved))
	}
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: tasks}}, WithSize(100, 40), WithLaunches(stubLaunches{rows: []Launch{
		{Summary: "mario agent work-integrator", LoopPass: "work-integrator", StartedAt: now.Add(-time.Hour), FinishedAt: now},
	}}))
	if got := frame(m); strings.Contains(got, "wave history") {
		t.Errorf("the tasks tab still draws wave history:\n%s", got)
	}
	clickOn(t, m, "task 05")
	if task, _ := m.selectedTask(); task.ID != "task-05" {
		t.Errorf("a click on task 05 selected %q", task.ID)
	}
	for range 30 {
		key(m, "down")
	}
	clickOn(t, m, "task 33")
	if task, _ := m.selectedTask(); task.ID != "task-33" {
		t.Errorf("on a later page a click on task 33 selected %q", task.ID)
	}
}

// The selected task's block lays its stored fields out as one header of
// theme's detail rows: where it was written down and by whom, when — relative
// and absolute — its schedule where it has one, the pull request that
// finished it and its id.
func TestTheTaskHeaderLaysOutEveryStoredField(t *testing.T) {
	t.Parallel()
	byMaude := savedTask("write the docs", TaskSaved)
	byMaude.Origin = "api:maude@example.com"
	scheduled := savedTask("fix the flake", TaskDone)
	scheduled.PullRequest = "https://github.com/morris-frank/cappy/pull/466"
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{byMaude, scheduled}}},
		WithSize(80, 40), WithTaskSchedules(&stubTaskSchedules{list: []TaskSchedule{{Task: "fix-the-flake", When: "6h", Next: now.Add(2 * time.Hour)}}}))
	if cmd := m.refreshSchedules(); cmd != nil {
		m.Update(cmd())
	}
	header := func() string {
		t, _ := m.selectedTask()
		// One space between words: the label column is the widest label's.
		return strings.Join(strings.Fields(ansi.Strip(strings.Join(m.taskLines(t, 80), " "))), " ")
	}
	for _, want := range []string{"source api", "author maude@example.com", "submitted 3h ago · 2026-08-13 06:00", "id write-the-docs"} {
		if !strings.Contains(header(), want) {
			t.Errorf("the header does not say %q:\n%s", want, header())
		}
	}
	key(m, "f")
	clickOn(t, m, "fix the flake")
	for _, want := range []string{"schedule 6h · next in 2h", "pull request morris-frank/cappy#466"} {
		if !strings.Contains(header(), want) {
			t.Errorf("a scheduled, finished task's header does not say %q:\n%s", want, header())
		}
	}
	if strings.Contains(header(), "author ") {
		t.Errorf("a task recording no member names an author:\n%s", header())
	}
}

// Down past the last row drawn shifts the window by exactly one row, and a
// click after scrolling selects the row under the pointer.
func TestTheTaskListScrollsOneRowAndAClickSelectsTheRowUnderThePointer(t *testing.T) {
	t.Parallel()
	var tasks []LibraryTask
	for i := 1; i <= 60; i++ {
		tasks = append(tasks, savedTask(fmt.Sprintf("task %02d", i), TaskSaved))
	}
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: tasks}})
	row := func(n int) string { return fmt.Sprintf("unknown    task %02d", n) }
	// The group's heading is the first row drawn, so the page's last is
	// task page-1.
	page := m.libraryPage()
	for range page - 2 {
		key(m, "down")
	}
	_, lastY := cellOf(t, m, row(page-1))
	if task, _ := m.selectedTask(); task.Title != fmt.Sprintf("task %02d", page-1) || lineOf(frame(m), row(page)) >= 0 {
		t.Fatalf("the selection %q is not on the last row drawn:\n%s", task.Title, frame(m))
	}
	key(m, "down")
	if _, y := cellOf(t, m, row(page-1)); y != lastY-1 {
		t.Errorf("down past the last row moved its row from %d to %d, not one up", lastY, y)
	}
	if _, y := cellOf(t, m, row(page)); y != lastY {
		t.Errorf("the next task is drawn on row %d, not on the last, %d", y, lastY)
	}
	for range 20 {
		key(m, "down")
	}
	// The selection is task page+20, the window's last row.
	x, y := cellOf(t, m, row(page+18))
	click(m, x, y)
	if task, _ := m.selectedTask(); task.Title != fmt.Sprintf("task %02d", page+18) {
		t.Errorf("a click on task %02d after scrolling selected %q", page+18, task.Title)
	}
	if _, after := cellOf(t, m, row(page+18)); after != y {
		t.Errorf("the click moved the window: task %02d was on row %d and is on %d", page+18, y, after)
	}
}

// BenchmarkTaskListScroll is a key and a wheel notch, each with the frame it
// causes, and a frame alone, on a 200-task library: what one step through the
// list costs the operator.
func BenchmarkTaskListScroll(b *testing.B) {
	var tasks []LibraryTask
	for i := range 200 {
		tasks = append(tasks, savedTask(fmt.Sprintf("task %03d", i), TaskState(i%3)))
	}
	m := libraryBoard(b, stubTaskStates{list: TaskList{Tasks: tasks}}, WithSize(120, 40))
	box := m.geometry().content
	b.Run("down", func(b *testing.B) {
		for i := range b.N {
			key(m, []string{"down", "up"}[i/150%2])
			m.Render()
		}
	})
	b.Run("wheel", func(b *testing.B) {
		for i := range b.N {
			button := []tea.MouseButton{tea.MouseWheelDown, tea.MouseWheelUp}[i/150%2]
			m.Update(tea.MouseWheelMsg{X: box.Min.X + 2, Y: box.Min.Y + 4, Button: button})
			m.Render()
		}
	})
	b.Run("view", func(b *testing.B) {
		for range b.N {
			m.Render()
		}
	})
}

// tickerTitle is wider than any row of a 100-column board leaves it, and no
// twelve cells of it repeat.
const tickerTitle = "a quick brown fox jumps over seventeen lazy zebras while marmalade pancakes vanish behind one waterfall"

// tickTicker delivers n ticker ticks.
func tickTicker(m *Model, n int) {
	for range n {
		m.Update(tickerTickMsg(now))
	}
}

// shows reports whether the list's selected row draws s, styles stripped —
// the row under the selection bar, left of the preview pane.
func shows(m *Model, s string) bool {
	for _, line := range strings.Split(ansi.Strip(frame(m)), "\n") {
		if row, _, _ := strings.Cut(line, "│"); strings.HasPrefix(strings.TrimLeft(row, " "), "▌") {
			return strings.Contains(row, s)
		}
	}
	return false
}

// The selected title wider than its row scrolls one cell a tick, and after
// running off its end comes round again past a gap.
func TestASelectedTitleThatOverflowsScrollsOneCellPerTickAndWraps(t *testing.T) {
	t.Parallel()
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{savedTask(tickerTitle, TaskSaved)}}})
	if !m.tickerPending || !shows(m, tickerTitle[:12]) {
		t.Fatalf("an overflowing selected title scheduled no tick or did not open at its start:\n%s", frame(m))
	}
	tickTicker(m, 1)
	if !shows(m, tickerTitle[1:13]) || shows(m, tickerTitle[:12]) {
		t.Errorf("one tick did not move the title one cell:\n%s", frame(m))
	}
	tickTicker(m, len(tickerTitle)-4)
	if want := tickerTitle[len(tickerTitle)-3:] + tickerGap + tickerTitle[:5]; !shows(m, want) {
		t.Errorf("the title did not wrap past its gap to %q:\n%s", want, frame(m))
	}
	tickTicker(m, 3+len(tickerGap))
	if !shows(m, tickerTitle[:12]) {
		t.Errorf("a full turn did not bring the title back to its start:\n%s", frame(m))
	}
}

// A selected title that fits, and an unselected one that does not, never
// move, and nothing schedules a tick for them.
func TestAFittingOrUnselectedTitleNeverMoves(t *testing.T) {
	t.Parallel()
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{savedTask("fits", TaskSaved), savedTask(tickerTitle, TaskSaved)}}})
	if task, _ := m.selectedTask(); task.Title != "fits" {
		t.Fatalf("selected %q, want the fitting task", task.Title)
	}
	if m.tickerPending {
		t.Error("a tick was scheduled though the selected title fits")
	}
	before := frame(m)
	tickTicker(m, 5)
	if got := frame(m); got != before {
		t.Errorf("a tick moved a row that should stay still:\n%s", got)
	}
}

// Off the tasks tab, or with the find field rather than the list focused, the
// ticker stops scheduling itself.
func TestNoTickerTickIsScheduledOffTheTabOrTheList(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]func(*Model){
		"another tab":    func(m *Model) { showTab(m, "repos") },
		"the find field": func(m *Model) { key(m, "/") },
	} {
		m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{savedTask(tickerTitle, TaskSaved)}}})
		leave(m)
		tickTicker(m, 1)
		m.Update(frameTickMsg(now))
		if m.tickerPending {
			t.Errorf("on %s a ticker tick is still scheduled", name)
		}
	}
}

// Moving the selection starts the newly selected title from its first cell.
func TestASelectionChangeResetsTheTicker(t *testing.T) {
	t.Parallel()
	other := "zebras " + tickerTitle
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{savedTask(tickerTitle, TaskSaved), savedTask(other, TaskSaved)}}})
	tickTicker(m, 3)
	key(m, "down")
	if task, _ := m.selectedTask(); task.Title != other || m.tickerOffset != 0 || !shows(m, other[:12]) {
		t.Errorf("after down the selection is %q at offset %d, want %q from its start:\n%s", task.Title, m.tickerOffset, other, frame(m))
	}
}

// The list starts at the slot's left edge, wider than the column right of
// it, the library's
// counts end at the controls row's right edge, and the questions stay on the
// column's first rows however far the tasks scroll; find narrows both.
func TestTheQuestionsStayFixedAboveALeftAlignedListThatScrolls(t *testing.T) {
	t.Parallel()
	var tasks []LibraryTask
	for i := 1; i <= 40; i++ {
		tasks = append(tasks, savedTask(fmt.Sprintf("task %02d", i), TaskSaved))
	}
	m := questionsBoard(t, &stubQuestions{list: openQuestions()[:1]}, 140, 32, WithTaskStates(stubTaskStates{list: TaskList{Tasks: tasks}}))
	if cmd := m.refreshLibrary(); cmd != nil {
		m.Update(cmd())
	}
	if row := ansi.Strip(strings.Split(frame(m), "\n")[m.controlLine()]); !strings.HasSuffix(row, "40 saved · 0 running · 0 done") {
		t.Errorf("the counts do not end at the right edge: %q", row)
	}
	x, asked := cellOf(t, m, "asking · 1")
	if x > 2 {
		t.Errorf("the column starts at %d, want it at the left edge", x)
	}
	if width, side := m.libraryLayout(); side == 0 || width <= side {
		t.Errorf("at 140 columns the list is %d cells beside a column of %d, want it the wider", width, side)
	}
	for range 30 {
		key(m, "down")
	}
	if task, _ := m.selectedTask(); task.Title != "task 30" {
		t.Fatalf("30 downs from the question selected %q", task.Title)
	}
	if _, y := cellOf(t, m, "Ship the migration tonight?"); y != asked+1 {
		t.Errorf("the question moved from row %d to %d as the list scrolled", asked+1, y)
	}
	if lineOf(frame(m), "task 01") >= 0 {
		t.Errorf("the list did not scroll under the questions:\n%s", frame(m))
	}
	key(m, "/")
	typeText(m, "migration")
	if len(m.shownQuestions()) != 1 || len(m.shownTasks()) != 0 {
		t.Errorf("find on a question's words kept %d questions and %d tasks", len(m.shownQuestions()), len(m.shownTasks()))
	}
}

// A finished task's pull request is drawn as the list draws it, and says its
// title and state where the board knows the pull request.
func TestTheTaskHeaderNamesItsPullRequestsTitleAndStateWhereKnown(t *testing.T) {
	t.Parallel()
	done := savedTask("fix the flake", TaskDone)
	done.PullRequest = "https://github.com/morris-frank/cappy/pull/466"
	board := domain.Board{Repos: []domain.Repo{{Branches: []domain.Branch{{Name: "fix/flake", PR: &domain.PullRequest{
		Number: 466, Title: "fix(tui): the flake", URL: done.PullRequest, State: domain.PRMerged,
	}}}}}}
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{done}}}, WithSize(80, 40), WithBoard(board))
	key(m, "f")
	clickOn(t, m, "fix the flake")
	task, _ := m.selectedTask()
	header := strings.Join(strings.Fields(ansi.Strip(strings.Join(m.taskLines(task, 80), " "))), " ")
	if want := "pull request morris-frank/cappy#466 · fix(tui): the flake · merged"; !strings.Contains(header, want) {
		t.Errorf("the header does not say %q:\n%s", want, header)
	}
}

// The selected task's full words are the column right of the list, drawn as
// markdown, and leave the details pane; with no room for the column they are
// the pane's again.
func TestTheSelectedTasksWordsAreMarkdownRightOfTheList(t *testing.T) {
	t.Parallel()
	task := savedTask("write the digest", TaskSaved)
	task.Prompt = "Compose the **weekly** digest.\n\n- read PLAN\n- name every lane"
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{task}}}, WithSize(140, 40))
	got := ansi.Strip(m.libraryList())
	line := lineOf(got, "Compose the weekly digest.")
	if line < 0 || strings.Contains(got, "**") || lineOf(got, "name every lane") < 0 {
		t.Fatalf("the task's words are not markdown beside the list:\n%s", got)
	}
	width, _ := m.libraryLayout()
	if col := strings.Index(strings.Split(got, "\n")[line], "Compose"); col < width {
		t.Errorf("the words start at column %d, inside the list's %d", col, width)
	}
	if strings.Contains(ansi.Strip(m.libraryPreview()), "Compose") {
		t.Errorf("the details pane repeats the words the column draws:\n%s", ansi.Strip(m.libraryPreview()))
	}
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 40})
	if !strings.Contains(ansi.Strip(m.libraryPreview()), "Compose the weekly digest.") {
		t.Errorf("with no room for the column the details pane lost the words:\n%s", ansi.Strip(m.libraryPreview()))
	}
}

// A summary longer than its rows is cut with a count, and pgdn and the wheel
// over it scroll it down to its last line and pgup back to its first.
func TestALongOpenSummaryScrolls(t *testing.T) {
	t.Parallel()
	var paras []string
	for i := 1; i <= 60; i++ {
		paras = append(paras, fmt.Sprintf("line %02d of the summary.", i))
	}
	m := summaryBoard(t, stubOpenSummary{summary: OpenSummary{Text: strings.Join(paras, "\n\n"), ComposedAt: now.Add(-time.Hour)}})
	if got := ansi.Strip(frame(m)); lineOf(got, "line 01 of") < 0 || lineOf(got, "line 60 of") >= 0 {
		t.Fatalf("a long summary is not cut at its foot:\n%s", got)
	}
	for range 30 {
		key(m, "pgdown")
	}
	if got := ansi.Strip(frame(m)); lineOf(got, "line 60 of") < 0 || lineOf(got, "line 01 of") >= 0 || !strings.Contains(got, "lines above") {
		t.Errorf("pgdn did not scroll the summary to its end:\n%s", got)
	}
	for range 30 {
		key(m, "pgup")
	}
	x, y := cellOf(t, m, "line 01 of")
	wheel(t, m, x, y, 1)
	if got := ansi.Strip(frame(m)); lineOf(got, "line 01 of") >= 0 {
		t.Errorf("the wheel over the summary did not scroll it:\n%s", got)
	}
	if task, ok := m.selectedQuestion(); !ok || task.ID == "" {
		t.Errorf("the wheel over the summary moved the list's selection off the question")
	}
}
