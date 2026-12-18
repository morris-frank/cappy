package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/theme"
	queryapp "github.com/morris-frank/cappy/internal/query/app"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The sessions tab's filter line: / opens it above the list, and what it
// holds narrows the list under the filter grammar internal/query/app parses,
// over this tab's own three fields and free text. A suggestion menu under it
// offers a field at a token boundary and a field's values after its colon,
// fed by an Index built in-process from the rows the board already holds:
// no worker route is asked and nothing is written.
//
// A token the line cannot use — a field this tab does not have, a since: that
// is neither a date nor a duration — is said in words on the line, and that
// token alone narrows nothing; the rest still apply. Silently dropping it
// would read as a filter that held, and emptying the list would read as no
// session matching.
//
// cmd+k is not here, and not because it was forgotten: a terminal keeps the
// command key for itself and delivers no key event for it, so a binding on it
// would be a binding nobody can press.

// The fields, canonical names; runFilterFields is what may be typed for each.
const (
	fieldAgent  = "agent"
	fieldStatus = "status"
	fieldSince  = "since"
)

// runFilterSyntax is the line's one field list, in the order the menu offers
// it and ? lists it: each field with an example the line accepts and what it
// narrows by. The parser's map, the menu, the placeholder, a refusal's words
// and the help are all read from it, so none can name a field another lacks.
var runFilterSyntax = []struct{ field, example, says string }{
	{fieldAgent, "agent:claude", "the harness that ran it, or the loop pass"},
	{fieldStatus, "status:failed", "the badge the row draws, running, ok, failed, skipped or unknown"},
	{fieldSince, "since:3d", "last moved since a day, 2026-10-30, or a duration back, 2h"},
}

var runFilterFields = func() map[string]string {
	fields := make(map[string]string, len(runFilterSyntax))
	for _, f := range runFilterSyntax {
		fields[f.field] = f.field
	}
	return fields
}()

// runFilterFieldOrder is the order the menu offers the fields in.
var runFilterFieldOrder = func() []string {
	order := make([]string, len(runFilterSyntax))
	for i, f := range runFilterSyntax {
		order[i] = f.field
	}
	return order
}()

// runFilterTokens is the fields as typed, agent: status: since:.
func runFilterTokens() []string {
	tokens := make([]string, len(runFilterFieldOrder))
	for i, f := range runFilterFieldOrder {
		tokens[i] = f + ":"
	}
	return tokens
}

// runFilterHelp is ?'s reference for the line: one row per field the parser
// accepts, its example and what it narrows by, and free text last.
func runFilterHelp() [][2]string {
	rows := make([][2]string, 0, len(runFilterSyntax)+1)
	for _, f := range runFilterSyntax {
		rows = append(rows, [2]string{"  " + f.example, f.says})
	}
	return append(rows, [2]string{"  words -words", "free text, matching repository, branch and summary; a minus negates any token"})
}

// filterMenuMax is how many suggestions the menu draws at once.
const filterMenuMax = 5

// runFilter is the line's state. focused is the line taking keys; the line is
// drawn while it is focused or holds anything, so a filter in force is never
// invisible. dismissed is the menu put away by esc, until the line changes.
type runFilter struct {
	input     textinput.Model
	focused   bool
	dismissed bool
	choice    int
}

// filterFor is the line read, with what it refused said once each.
type filterFor struct {
	terms   []queryapp.Term
	cutoffs map[int]time.Time
	refused []string
}

// parseRunFilter reads line against now: every term the grammar understood
// that this tab can apply, and in words every one it cannot.
func parseRunFilter(line string, now time.Time) filterFor {
	parsed := queryapp.Parse(line, runFilterFields)
	f := filterFor{cutoffs: map[int]time.Time{}}
	for _, t := range parsed.Unknown {
		f.refused = append(f.refused, "no field "+t.Field+": here, only "+strings.Join(runFilterTokens(), ", "))
	}
	for _, t := range parsed.Terms {
		if t.Field == fieldSince {
			cutoff, err := sinceCutoff(t.Value, now)
			if err != nil {
				f.refused = append(f.refused, err.Error())
				continue
			}
			f.cutoffs[len(f.terms)] = cutoff
		}
		f.terms = append(f.terms, t)
	}
	return f
}

// sinceCutoff is since:'s value as the instant a row must be at or after: a
// day, 2026-10-30, from its start in now's zone, or a duration back from now —
// 90m, 2h, 3d, 1w, or anything time.ParseDuration reads.
func sinceCutoff(value string, now time.Time) (time.Time, error) {
	if day, err := time.ParseInLocation(time.DateOnly, value, now.Location()); err == nil {
		return day, nil
	}
	if n := len(value); n > 1 {
		unit := map[byte]time.Duration{'d': 24 * time.Hour, 'w': 7 * 24 * time.Hour}[value[n-1]]
		if count, err := strconv.Atoi(value[:n-1]); err == nil && unit > 0 && count > 0 {
			return now.Add(-time.Duration(count) * unit), nil
		}
	}
	if d, err := time.ParseDuration(value); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("since:%s is neither a date, 2026-10-30, nor a duration back from now, 2h or 3d", value)
}

// keeps reports whether e satisfies every term the line could apply: free
// text against what the row draws, a field against its values, since: against
// when the row last moved — a row with no time is never said to be since
// anything, nor before it.
func (f filterFor) keeps(e sessionEntry, repo *domain.Repo) bool {
	values := entryValues(e)
	for i, t := range f.terms {
		var hit bool
		switch t.Field {
		case "":
			hit = queryapp.Fuzzy(t.Value, entryText(e, repo))
		case fieldSince:
			at := entryTime(e)
			if at.IsZero() {
				return false
			}
			hit = !at.Before(f.cutoffs[i])
		default:
			for _, v := range values[t.Field] {
				if queryapp.Fuzzy(t.Value, v) {
					hit = true
					break
				}
			}
		}
		if hit == t.Negated {
			return false
		}
	}
	return true
}

// entryValues are a row's agent: and status: values: the harness that ran it
// and, for a loop pass, the agent definition; the badge the row draws, and
// skipped where the rotation passed somebody over.
func entryValues(e sessionEntry) map[string][]string {
	if e.session != nil {
		status := "running"
		if e.session.live != domain.LivenessRunning {
			status = runlogapp.WordUnknown
		}
		return map[string][]string{fieldAgent: {e.session.kind}, fieldStatus: {status}}
	}
	l := e.launch
	agent := []string{harnessName(l.Session.Harness), l.LoopPass}
	status := []string{runlogapp.OutcomeWord(l.Failed)}
	if l.Skipped != "" {
		status = append(status, "skipped")
	}
	return map[string][]string{fieldAgent: agent, fieldStatus: status}
}

// harnessName is a harness as the board's rows name one, as
// domain.AgentSession.Agent does; empty where the run recorded none.
func harnessName(h agentlog.Harness) string {
	return domain.AgentSession{Identity: agentlog.Identity{Harness: h}}.Agent()
}

// entryText is what free text matches: the row's repository, branch, what it
// was and what it opened, and whom it was for.
func entryText(e sessionEntry, repo *domain.Repo) string {
	var parts []string
	if repo != nil {
		parts = append(parts, repo.Name)
	}
	if e.session != nil {
		s := e.session
		parts = append(parts, s.branch, s.kind, s.pullRequest)
	} else {
		l := e.launch
		parts = append(parts, l.Branch, l.Summary, l.PullRequest, l.LoopPass, l.Owner, l.Skipped)
	}
	return strings.Join(parts, " ")
}

// entryTime is when the row last moved: a session's last write, a launch's end.
func entryTime(e sessionEntry) time.Time {
	if e.session != nil {
		return e.session.lastWrite
	}
	return e.launch.FinishedAt
}

// entryRepo is the row's repository as the list names it.
func (m *Model) entryRepo(e sessionEntry) *domain.Repo {
	if e.session != nil {
		return e.session.repo
	}
	return m.launchRepo(e.launch)
}

// allSessionEntries is every row the tab could list, before the line narrows.
func (m *Model) allSessionEntries() []sessionEntry {
	sessions := m.sessions()
	entries := make([]sessionEntry, 0, len(sessions)+len(m.launches))
	for i := range sessions {
		entries = append(entries, sessionEntry{session: &sessions[i]})
	}
	for _, launch := range m.launches {
		entries = append(entries, sessionEntry{launch: launch})
	}
	return entries
}

// runFilterIndex is the discovery index over the rows the board holds now,
// built per use and kept nowhere.
func (m *Model) runFilterIndex() queryapp.Index {
	entries := m.allSessionEntries()
	records := make([]map[string][]string, len(entries))
	for i, e := range entries {
		records[i] = entryValues(e)
	}
	return queryapp.NewIndex([]string{fieldAgent, fieldStatus}, records)
}

// suggestion is one menu row: what it reads as, and what replaces the token
// under the cursor when it is taken.
type suggestion struct {
	label, insert string
}

// typedToken is the token the cursor ends, and where it starts in the line's
// runes; inQuote is a cursor inside an open quote, where nothing is offered.
func typedToken(line []rune, pos int) (start int, token string, inQuote bool) {
	before := line[:pos]
	if strings.Count(string(before), `"`)%2 == 1 {
		return 0, "", true
	}
	start = pos
	for start > 0 && before[start-1] != ' ' && before[start-1] != '\t' {
		start--
	}
	return start, string(before[start:]), false
}

// suggestions are what the menu offers for the token under the cursor: the
// fields at a token boundary or while a field name is typed, a field's values
// once its colon is, each fuzzy-matched against what is typed so far.
func (m *Model) suggestions() []suggestion {
	in := m.runFilter.input
	_, token, inQuote := typedToken([]rune(in.Value()), in.Position())
	if inQuote {
		return nil
	}
	sign := ""
	if rest, ok := strings.CutPrefix(token, "-"); ok {
		sign, token = "-", rest
	}
	name, partial, valued := strings.Cut(token, ":")
	if !valued {
		var out []suggestion
		for _, f := range runFilterFieldOrder {
			if queryapp.Fuzzy(name, f) {
				out = append(out, suggestion{label: f + ":", insert: sign + f + ":"})
			}
		}
		return out
	}
	field, known := runFilterFields[strings.ToLower(name)]
	if !known {
		return nil
	}
	var values []string
	if field == fieldSince {
		for _, v := range []string{"1h", "1d", "7d", m.now().Format(time.DateOnly)} {
			if queryapp.Fuzzy(partial, v) {
				values = append(values, v)
			}
		}
	} else {
		values, _ = m.runFilterIndex().Suggest(field, partial)
	}
	var out []suggestion
	for _, v := range values {
		if v == partial {
			continue
		}
		typed := (queryapp.Term{Field: name, Value: v}).String()
		out = append(out, suggestion{label: v, insert: sign + typed + " "})
	}
	return out
}

// menu is the suggestions the menu shows now: none while dismissed or with
// the line not focused.
func (m *Model) menu() []suggestion {
	if !m.runFilter.focused || m.runFilter.dismissed {
		return nil
	}
	return m.suggestions()
}

// openRunFilter is /: the line takes the keys, its menu offering the fields.
func (m *Model) openRunFilter() {
	m.runFilter.focused, m.runFilter.dismissed, m.runFilter.choice = true, false, 0
	m.runFilter.input.Focus()
	m.runFilter.input.CursorEnd()
}

// handleRunFilterKey is the keymap while the line has focus: every printable
// key is text. Up and down move through the menu; enter takes its choice, or
// with no menu gives the list the keys, the filter still in force. esc backs
// out of one thing: the menu first, then the line, which it clears.
func (m *Model) handleRunFilterKey(msg tea.KeyPressMsg, key string) (tea.Model, tea.Cmd) {
	menu := m.menu()
	switch key {
	case "esc":
		if len(menu) > 0 {
			m.runFilter.dismissed = true
			return m, nil
		}
		m.runFilter.input.SetValue("")
		m.closeRunFilter()
		return m, m.refilter()
	case "down":
		if len(menu) > 0 {
			m.runFilter.choice = (m.runFilter.choice + 1) % min(len(menu), filterMenuMax)
			return m, nil
		}
		m.closeRunFilter()
		return m, nil
	case "up":
		if len(menu) > 0 {
			n := min(len(menu), filterMenuMax)
			m.runFilter.choice = (m.runFilter.choice + n - 1) % n
		}
		return m, nil
	case "enter":
		if len(menu) > 0 {
			m.complete(menu[min(m.runFilter.choice, len(menu)-1)])
			return m, m.refilter()
		}
		m.closeRunFilter()
		return m, nil
	}
	before := m.runFilter.input.Value()
	m.runFilter.input, _ = m.runFilter.input.Update(msg)
	if m.runFilter.input.Value() == before {
		return m, nil
	}
	m.runFilter.dismissed, m.runFilter.choice = false, 0
	return m, m.refilter()
}

// complete replaces the token under the cursor with s.
func (m *Model) complete(s suggestion) {
	in := &m.runFilter.input
	line, pos := []rune(in.Value()), in.Position()
	start, _, _ := typedToken(line, pos)
	// The cursor is a rune offset into the value, not a width, so it is the
	// length of the completed runes rather than a measure in cells.
	next := append(slices.Clip(line[:start]), []rune(s.insert)...)
	in.SetValue(string(next) + string(line[pos:]))
	in.SetCursor(len(next))
	m.runFilter.dismissed, m.runFilter.choice = false, 0
}

// closeRunFilter gives the list the keys; what the line holds stays in force.
func (m *Model) closeRunFilter() {
	m.runFilter.focused = false
	m.runFilter.input.Blur()
}

// clearRunFilter is esc from the list with a filter in force.
func (m *Model) clearRunFilter() tea.Cmd {
	m.runFilter.input.SetValue("")
	return m.refilter()
}

// refilter puts the selection back on the list the line now leaves, and reads
// the transcript of the row it lands on.
func (m *Model) refilter() tea.Cmd {
	m.runsCursor, m.previewOffset = 0, 0
	return m.resyncTranscript()
}

// runFilterShown reports whether the line is drawn.
func (m *Model) runFilterShown() bool {
	return m.runFilter.focused || m.runFilter.input.Value() != ""
}

// runFilterLines are the line and, under it, the menu: theme's text input
// after the word filter, what it refused in words beside it, and the menu's
// rows, the choice under theme's selection.
func (m *Model) runFilterLines(width int) []string {
	if !m.runFilterShown() {
		return nil
	}
	const label = "  filter "
	in := m.runFilter.input
	in.Placeholder = strings.Join(runFilterTokens(), " ") + " or words"
	refused := parseRunFilter(in.Value(), m.now()).refused
	said := ""
	if len(refused) > 0 {
		said = " " + m.parts.Tone(theme.StatusWarning, strings.Join(refused, "; "))
	}
	in.SetWidth(max(1, min(theme.Cells(in.Value())+1, width-len(label)-theme.Cells(in.Prompt)-1)))
	if in.Value() == "" {
		in.SetWidth(max(1, width-len(label)-theme.Cells(in.Prompt)-1))
	}
	lines := []string{theme.Truncate(m.parts.Heading(label)+in.View()+said, width)}
	menu := m.menu()
	bar, text := m.parts.SelectedStyles()
	for i, s := range menu[:min(len(menu), filterMenuMax)] {
		pad := strings.Repeat(" ", len(label)-1)
		row := pad + " " + m.parts.Muted(s.label)
		if i == m.runFilter.choice {
			row = pad + bar.Render(theme.SelectionBar) + text.Render(s.label)
		}
		lines = append(lines, theme.Truncate(row, width))
	}
	return lines
}

// runFilterHeight is how many rows the line and its menu take.
func (m *Model) runFilterHeight() int { return len(m.runFilterLines(m.width)) }
