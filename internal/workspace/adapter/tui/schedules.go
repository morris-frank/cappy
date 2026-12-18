package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/table"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The tasks tab's schedules: a view of their own, drawn where the task list
// is — c or the controls row's button opens it and esc returns to the tasks —
// listing every stored schedule, the same listing `cappy-worker backlog schedules`
// prints, as a table whose cron fields line up across rows under a header, a
// plain-language reading of each, its task and its next fire. Scheduling is
// offered only there: n is a new schedule in this view and a new task
// everywhere else, and enter edits the selected one. The schedules once sat
// above the task list, always drawn; the operator's task of 2026-10-16 moved
// them here, so the list keeps its height for the tasks.
//
// A store that would not read is said where the table would be and never
// drawn as nothing scheduled. A schedule whose task the library no longer
// holds is said forgotten, because the watch fires nothing for it, and enter
// on it is how it is removed. The next fire is Schedule.Next, in the host's
// local time.
//
// The form writes nothing itself: enter asks, naming the task and the when,
// and only y stores. A when the store's own parse refuses is shown on the form
// and asks nothing; an empty when on a scheduled task is the unschedule, which
// the footer names. A decline is exit 3 on the board's last-answer rule.

// TaskSchedule is one stored schedule as the tab draws it. This package's own
// value, for the reason LibraryTask is.
type TaskSchedule struct {
	Task  string // the saved task's id
	Title string // the library's title, empty where it holds none
	When  string // the cron expression or interval as typed
	Next  time.Time
	// Forgotten is a schedule whose task the library no longer holds.
	Forgotten bool
}

// TaskSchedules reads and writes the saved tasks' schedules. Declared here
// beside its consumer; the rules — what a when is, one schedule per task — are
// the agent context's, reached through the composition root. CheckWhen is that
// context's parse, so a refusal is said before anything is asked.
type TaskSchedules interface {
	TaskSchedules(ctx context.Context) ([]TaskSchedule, error)
	CheckWhen(when string) error
	ScheduleTask(ctx context.Context, task, when string) (string, error)
	UnscheduleTask(ctx context.Context, task string) (string, error)
}

// WithTaskSchedules is what offers the schedule view. A board built without
// one has none.
func WithTaskSchedules(schedules TaskSchedules) Option {
	return func(m *Model) { m.taskSchedules = schedules }
}

type schedulesMsg struct {
	list []TaskSchedule
	err  error
}

// scheduleForm is the when being typed for one task, in theme's text input,
// and the refusal the last enter or the store's write answered with.
type scheduleForm struct {
	open        bool
	task, title string
	field       textinput.Model
	err         error
	// pick is the tasks a new schedule may be for, up and down choosing
	// among them; an edit's is empty, its task fixed.
	pick []LibraryTask
}

func (m *Model) refreshSchedules() tea.Cmd {
	schedules := m.taskSchedules
	if schedules == nil {
		return nil
	}
	return func() tea.Msg {
		list, err := schedules.TaskSchedules(context.Background())
		return schedulesMsg{list: list, err: err}
	}
}

// scheduleOf is the stored schedule of task, if it has one.
func (m *Model) scheduleOf(task string) (TaskSchedule, bool) {
	for _, s := range m.schedules {
		if s.Task == task {
			return s, true
		}
	}
	return TaskSchedule{}, false
}

// openScheduleView is c, and the button: the schedules in the list's place.
func (m *Model) openScheduleView() {
	if m.taskSchedules == nil {
		return
	}
	m.scheduleView, m.scheduleCursor = true, 0
	m.taskListFocus = true
	m.taskFind.Blur()
}

// openNewSchedule is n in the schedule view, and its button: the form over
// the library's first task with no schedule, up and down choosing another,
// since a task holds one schedule.
func (m *Model) openNewSchedule() {
	var pick []LibraryTask
	for _, t := range m.library.Tasks {
		if _, ok := m.scheduleOf(t.ID); !ok {
			pick = append(pick, t)
		}
	}
	if len(pick) == 0 {
		m.notice = "no task in the library is left to schedule; n in the task list writes one"
		return
	}
	m.openScheduleForm(pick[0].ID, taskName(pick[0]))
	m.scheduling.pick = pick
}

// editSchedule is enter on a schedule: the form over its task.
func (m *Model) editSchedule() {
	if s, ok := m.selectedSchedule(); ok {
		m.openScheduleForm(s.Task, scheduleName(s))
	}
}

func (m *Model) openScheduleForm(task, title string) {
	m.err = nil
	m.scheduling = scheduleForm{
		open: true, task: task, title: title,
		field: m.parts.TextInput(theme.FieldFocus, m.width-formLabel),
	}
}

func taskName(t LibraryTask) string {
	if t.Title == "" {
		return t.ID
	}
	return t.Title
}

func scheduleName(s TaskSchedule) string {
	if s.Title == "" {
		return s.Task
	}
	return s.Title
}

// selectedSchedule is the schedule the view's selection is on.
func (m *Model) selectedSchedule() (TaskSchedule, bool) {
	if !m.schedulesRead || m.schedulesErr != nil || len(m.schedules) == 0 {
		return TaskSchedule{}, false
	}
	return m.schedules[min(m.scheduleCursor, len(m.schedules)-1)], true
}

// moveSchedule steps the view's selection, the wheel too.
func (m *Model) moveSchedule(delta int) {
	m.scheduleCursor = max(0, min(m.scheduleCursor+delta, len(m.schedules)-1))
}

// handleScheduleViewKey is the view's own keymap; n is answered before it,
// with the board's other global keys.
func (m *Model) handleScheduleViewKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "q":
		return m, tea.Quit
	case "?":
		m.helping = !m.helping
	case "esc":
		if m.helping {
			m.helping = false
		} else {
			m.scheduleView = false
		}
	case "r":
		return m, m.refreshTasksTab()
	case "enter":
		m.editSchedule()
	case "down":
		m.moveSchedule(1)
	case "up":
		m.moveSchedule(-1)
	}
	return m, nil
}

// handleScheduleKey edits the when. Every printable key is theme's text
// input's here, as in the task form; enter asks and esc closes, answering
// nothing.
func (m *Model) handleScheduleKey(msg tea.KeyPressMsg, key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc":
		m.scheduling = scheduleForm{}
	case "enter":
		m.askToSchedule()
	case "up", "down":
		f := &m.scheduling
		if len(f.pick) > 0 {
			i := 0
			for j, t := range f.pick {
				if t.ID == f.task {
					i = j
				}
			}
			if key == "down" {
				i = (i + 1) % len(f.pick)
			} else {
				i = (i + len(f.pick) - 1) % len(f.pick)
			}
			f.task, f.title, f.err = f.pick[i].ID, taskName(f.pick[i]), nil
		}
	default:
		m.scheduling.field, _ = m.scheduling.field.Update(msg)
	}
	return m, nil
}

// askToSchedule is enter on the form. It asks only about a when the parse
// accepts, or — on a scheduled task — about removing its schedule.
func (m *Model) askToSchedule() {
	f := &m.scheduling
	when := strings.Join(strings.Fields(f.field.Value()), " ")
	if when == "" {
		if _, ok := m.scheduleOf(f.task); ok {
			f.err = nil
			m.confirming = question{kind: unscheduleTask, target: f.task}
		}
		return
	}
	if err := m.taskSchedules.CheckWhen(when); err != nil {
		f.err = err
		return
	}
	f.err = nil
	m.confirming = question{kind: scheduleTask, target: f.task, chord: when}
}

// storeSchedule is the question's second act. A refusal keeps the form and
// says why on it; a store closes it and says what was stored.
func (m *Model) storeSchedule(asked question) (tea.Model, tea.Cmd) {
	var line string
	var err error
	if asked.kind == scheduleTask {
		line, err = m.taskSchedules.ScheduleTask(context.Background(), asked.target, asked.chord)
	} else {
		line, err = m.taskSchedules.UnscheduleTask(context.Background(), asked.target)
	}
	if err != nil {
		m.scheduling.err = err
		return m, nil
	}
	m.scheduling = scheduleForm{}
	m.declined = false
	m.err = nil
	m.notice = line
	return m, m.refreshSchedules()
}

// scheduleMaxWidth is the widest the view's column grows: wider than the
// task list's, since a row is eight columns and its words are its point.
const scheduleMaxWidth = 100

// scheduleLayout is the view's column: its width and the margin centring it.
func (m *Model) scheduleLayout() (width, margin int) {
	width = min(m.width, scheduleMaxWidth)
	return width, max(0, (m.width-width)/2)
}

// scheduleViewBody is the view, drawn as a column where the task list is.
func (m *Model) scheduleViewBody() string {
	height := m.libraryHeight()
	width, margin := m.scheduleLayout()
	lines := padLines(m.scheduleTable(width, height), height)
	pad := strings.Repeat(" ", margin)
	for i := range lines {
		lines[i] = pad + lines[i]
	}
	return strings.Join(lines, "\n") + "\n"
}

// scheduleHead is the rows above the table's first schedule: the section
// header, then the table's header and its rule.
const scheduleHead = 3

// scheduleTop is the first schedule drawn when room fit, keeping the
// selection in view.
func (m *Model) scheduleTop(room int) int {
	return max(0, min(m.scheduleCursor, len(m.schedules)-1)-room+1)
}

// cronHeads are the five fields of a cron expression, as the table heads them.
var cronHeads = [5]string{"min", "hour", "dom", "mon", "dow"}

// scheduleTable is the section header, then the schedules as theme's table:
// the five cron fields aligned across rows, blank on an interval, the
// schedule in words, its task and its next fire, the selection under theme's
// selection bar and scrolled to.
func (m *Model) scheduleTable(width, height int) []string {
	note := ""
	if m.schedulesRead && m.schedulesErr == nil {
		note = strconv.Itoa(len(m.schedules))
	}
	header := m.parts.SectionHeader("schedules", note, "", width)
	empty := func(k theme.EmptyKind, text string) []string {
		return []string{header, "  " + theme.Truncate(m.parts.EmptyState(k, text).View, max(1, width-2))}
	}
	switch {
	case m.schedulesErr != nil:
		return empty(theme.EmptyUnreadable, "schedules unreadable: "+m.schedulesErr.Error())
	case !m.schedulesRead:
		return empty(theme.EmptyReading, "reading the schedules…")
	case len(m.schedules) == 0:
		return empty(theme.EmptyNothing, "nothing is scheduled; n schedules a task")
	}
	room := max(1, height-scheduleHead)
	top := m.scheduleTop(room)
	shown := m.schedules[top:min(top+room, len(m.schedules))]
	var widths [8]int
	heads := append(cronHeads[:], "when", "task", "next")
	for i, h := range heads {
		widths[i] = len(h)
	}
	rows := make([]table.Row, len(shown))
	for i, s := range shown {
		fields := strings.Fields(s.When)
		if len(fields) != 5 {
			fields = make([]string, 5)
		}
		next := m.nextText(s.Next)
		if s.Forgotten {
			next = m.parts.Tone(theme.StatusWarning, "forgotten")
		}
		rows[i] = append(fields, scheduleWords(s.When), scheduleName(s), next)
		for j, cell := range rows[i] {
			widths[j] = max(widths[j], theme.Cells(cell))
		}
	}
	// Each column's cell pads a cell either side. The fields keep their
	// width; the words, the task and the next fire share what is left, the
	// words first while the task keeps a dozen cells.
	rest := max(3, width-2*len(heads)-widths[0]-widths[1]-widths[2]-widths[3]-widths[4])
	widths[7] = min(widths[7], rest/4)
	widths[5] = min(widths[5], max(rest-widths[7]-12, rest/3))
	widths[6] = rest - widths[5] - widths[7]
	cols := make([]table.Column, len(heads))
	for i, h := range heads {
		cols[i] = table.Column{Title: h, Width: max(1, widths[i])}
	}
	t := table.New(table.WithColumns(cols), table.WithRows(rows), table.WithWidth(width), table.WithStyles(m.parts.TableStyles()))
	t.SetHeight(len(rows) + 2)
	t.SetCursor(min(m.scheduleCursor, len(m.schedules)-1) - top)
	return append([]string{header}, strings.Split(t.View(), "\n")...)
}

// clickSchedule is a click on the view's content: on a schedule it selects it.
func (m *Model) clickSchedule(x, y int) {
	box := m.geometry().content
	width, margin := m.scheduleLayout()
	if col := x - box.Min.X - margin; col < 0 || col >= width {
		return
	}
	room := max(1, m.libraryHeight()-scheduleHead)
	row := y - box.Min.Y - scheduleHead
	if i := m.scheduleTop(room) + row; row >= 0 && row < room && i < len(m.schedules) {
		m.scheduleCursor = i
	}
}

// weekdayNames are cron's day of week, 0 and 7 both Sunday.
var weekdayNames = [8]string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}

var monthNames = [13]string{"", "January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}

// scheduleWords is a when in plain language: "every weekday at 09:00", or
// "every 6h". Only the common shapes are put into words; any other field is
// quoted as typed, never guessed at.
func scheduleWords(when string) string {
	f := strings.Fields(when)
	if len(f) != 5 {
		return "every " + when
	}
	return cronDays(f[2], f[3], f[4]) + " " + cronTime(f[0], f[1])
}

func cronTime(minute, hour string) string {
	mi, minuteOK := strconv.Atoi(minute)
	h, hourOK := strconv.Atoi(hour)
	minuteStep, stepped := strings.CutPrefix(minute, "*/")
	hourStep, hoursStepped := strings.CutPrefix(hour, "*/")
	switch {
	case minuteOK == nil && hourOK == nil:
		return fmt.Sprintf("at %02d:%02d", h, mi)
	case minute == "*" && hour == "*":
		return "every minute"
	case minuteOK == nil && hour == "*":
		return fmt.Sprintf("hourly at :%02d", mi)
	case stepped && hour == "*":
		return "every " + minuteStep + " minutes"
	case minuteOK == nil && hoursStepped:
		return fmt.Sprintf("every %s hours at :%02d", hourStep, mi)
	case minuteOK == nil:
		return fmt.Sprintf("at :%02d past hour %s", mi, hour)
	case stepped:
		return "every " + minuteStep + " minutes in hour " + hour
	}
	return "at minute " + minute + " past hour " + hour
}

func cronDays(dom, month, dow string) string {
	d, domErr := strconv.Atoi(dom)
	mo, monthErr := strconv.Atoi(month)
	switch {
	case dom == "*" && month == "*":
		return cronWeekdays(dow)
	case dow != "*":
	case dom == "*" && monthErr == nil && mo >= 1 && mo <= 12:
		return "every day in " + monthNames[mo]
	case domErr == nil && month == "*":
		return fmt.Sprintf("on day %d of every month", d)
	case domErr == nil && monthErr == nil && mo >= 1 && mo <= 12:
		return fmt.Sprintf("every %d %s", d, monthNames[mo])
	}
	return "on day " + dom + " of month " + month + " or weekday " + dow
}

func cronWeekdays(dow string) string {
	day := func(s string) (string, bool) {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > 7 {
			return "", false
		}
		return weekdayNames[n], true
	}
	switch dow {
	case "*":
		return "every day"
	case "1-5":
		return "every weekday"
	case "0,6", "6,0", "6,7", "6-7":
		return "every weekend"
	}
	if from, to, ok := strings.Cut(dow, "-"); ok {
		a, okA := day(from)
		b, okB := day(to)
		if okA && okB {
			return "every " + a + " to " + b
		}
	}
	var names []string
	for _, part := range strings.Split(dow, ",") {
		name, ok := day(part)
		if !ok {
			return "on weekday " + dow
		}
		names = append(names, name)
	}
	return "every " + strings.Join(names, ", ")
}

// nextText is when a schedule fires next, from now.
func (m *Model) nextText(next time.Time) string {
	if next.IsZero() {
		return "-"
	}
	return "in " + domain.ShortDuration(next.Sub(m.now()))
}

// scheduleFormBody is the form, drawn where the library list is: the task,
// its schedule now, the when in theme's text input — in its error state while
// the last enter was refused — and the refusal.
func (m *Model) scheduleFormBody() string {
	f := m.scheduling
	width := max(1, m.width-formLabel)
	heading := "  schedule · "
	if len(f.pick) > 0 {
		heading = "  new schedule · "
	}
	lines := []string{
		m.parts.Heading(theme.Truncate(heading+f.title, m.width)),
	}
	if len(f.pick) > 0 {
		lines = append(lines, m.formLine("task", m.parts.InkStyle().Render(theme.Truncate(f.title, width))+m.parts.Muted(theme.Truncate("  ↑↓ another", max(0, width-theme.Cells(f.title))))))
	}
	if s, ok := m.scheduleOf(f.task); ok {
		lines = append(lines, m.formLine("now", m.parts.InkStyle().Render(theme.Truncate(s.When+" · next "+m.nextText(s.Next), width))))
	} else {
		lines = append(lines, m.formLine("now", m.parts.Muted(theme.Truncate("not scheduled", width))))
	}
	lines = append(lines, m.formLine("when", m.fieldView(f.field, f.err != nil, width)))
	if f.err != nil {
		lines = append(lines, m.formLine("refused", m.parts.Tone(theme.StatusNegative, theme.Truncate(f.err.Error(), width))))
	}
	lines = append(lines, m.formLine("", m.parts.Muted(theme.Truncate("a cron expression such as 0 9 * * 1-5, or an interval such as 6h", width))))
	return strings.Join(padLines(lines, m.libraryHeight()), "\n") + "\n"
}

// scheduleFooter names what enter does now.
func (m *Model) scheduleFooter() string {
	action := "schedule"
	if _, ok := m.scheduleOf(m.scheduling.task); ok && strings.TrimSpace(m.scheduling.field.Value()) == "" {
		action = "unschedule"
	}
	pairs := [][2]string{{"enter", action}, {"esc", "close"}}
	if len(m.scheduling.pick) > 0 {
		pairs = append(pairs, [2]string{"↑↓", "task"})
	}
	return m.keyLine(pairs)
}

// scheduleViewFooter is the view's keys.
func (m *Model) scheduleViewFooter() string {
	return m.keyLine([][2]string{
		{"↑↓", "select"},
		{"enter", "edit"},
		{"n", "new schedule"},
		{"esc", "tasks"},
		{"r", "refresh"},
		{"?", "help"},
	})
}

// scheduleViewHelp is the view's own keys.
func scheduleViewHelp() [][2]string {
	return [][2]string{
		{"↑ / ↓ / wheel / click", "select a schedule"},
		{"n / click new schedule", "schedule a task the library holds and nothing schedules: ↑ / ↓ on the form choose it — asks first"},
		{"enter", "the selected schedule's form; an empty when unschedules it — asks first"},
		{"esc / click tasks", "back to the task list"},
		{"r", "re-read the questions, the library, the queue and the schedules now"},
	}
}
