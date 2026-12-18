package tui

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// filterLaunches are three launches that differ on every field the line has:
// the harness and pass that ran, the outcome, and when each ended.
func filterLaunches() []Launch {
	claude := recordedLaunch("/code/alpha", "mario agent claude alpha", "work-integrator")
	claude.Session = agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "c1"}
	codex := recordedLaunch("/code/beta", "mario agent codex beta", "")
	codex.Session = agentlog.Identity{Harness: agentlog.HarnessCodex, SessionID: "x1"}
	codex.Failed = true
	codex.FinishedAt = now.Add(-3 * 24 * time.Hour)
	codex.StartedAt = codex.FinishedAt.Add(-time.Hour)
	old := recordedLaunch("/code/gamma", "mario agent claude gamma", "")
	old.Session = agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "c2"}
	old.FinishedAt = now.Add(-10 * 24 * time.Hour)
	old.StartedAt = old.FinishedAt.Add(-time.Hour)
	return []Launch{claude, codex, old}
}

// typeFilter opens the line with / and types line into it.
func typeFilter(m *Model, line string) {
	key(m, "/")
	for _, r := range line {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// listed is the repository each row the list keeps ran in.
func filtered(m *Model) []string {
	var repos []string
	for _, e := range m.sessionEntries() {
		repos = append(repos, e.launch.RepoPath)
	}
	return repos
}

// Each field narrows the list to the rows it names, free text too, terms
// ANDing and a minus negating.
func TestEachFilterFieldNarrowsTheSessions(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		line string
		want []string
	}{
		{"agent:codex", []string{"/code/beta"}},
		{"agent:integrator", []string{"/code/alpha"}},
		{"status:failed", []string{"/code/beta"}},
		{"-status:failed", []string{"/code/alpha", "/code/gamma"}},
		{"gamma", []string{"/code/gamma"}},
		{"agent:claude status:ok", []string{"/code/alpha", "/code/gamma"}},
	} {
		m := runsBoard(t, filterLaunches())
		typeFilter(m, c.line)
		if got := filtered(m); !slices.Equal(got, c.want) {
			t.Errorf("%q kept %v, want %v", c.line, got, c.want)
		}
		if f := frame(m); !strings.Contains(f, "filter") || !strings.Contains(f, "shown") {
			t.Errorf("%q: the line or its count is not drawn:\n%s", c.line, f)
		}
	}
}

// since: takes a day, from its start, or a duration back from now, and a
// negated one keeps what is older.
func TestSinceTakesADateOrADurationBackFromNow(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		line string
		want []string
	}{
		{"since:1d", []string{"/code/alpha"}},
		{"since:2h", []string{"/code/alpha"}},
		{"since:4d", []string{"/code/alpha", "/code/beta"}},
		{"since:2w", []string{"/code/alpha", "/code/beta", "/code/gamma"}},
		{"since:" + now.Add(-3*24*time.Hour).Format(time.DateOnly), []string{"/code/alpha", "/code/beta"}},
		{"-since:4d", []string{"/code/gamma"}},
	} {
		m := runsBoard(t, filterLaunches())
		typeFilter(m, c.line)
		if got := filtered(m); !slices.Equal(got, c.want) {
			t.Errorf("%q kept %v, want %v", c.line, got, c.want)
		}
	}
}

// A field this tab does not have, or a since: that is no date or duration, is
// said in words on the line and narrows nothing, the rest still applying.
func TestAnUnknownOrMalformedTokenIsRefusedInWordsAndNarrowsNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		line, said string
		want       []string
	}{
		{"lab:x", "no field lab: here", []string{"/code/alpha", "/code/beta", "/code/gamma"}},
		{"since:soon", "since:soon is neither a date", []string{"/code/alpha", "/code/beta", "/code/gamma"}},
		{"lab:x agent:codex", "no field lab: here", []string{"/code/beta"}},
	} {
		m := runsBoard(t, filterLaunches(), WithSize(200, 32))
		typeFilter(m, c.line)
		if got := filtered(m); !slices.Equal(got, c.want) {
			t.Errorf("%q kept %v, want %v", c.line, got, c.want)
		}
		if f := frame(m); !strings.Contains(f, c.said) {
			t.Errorf("%q is not refused in words %q:\n%s", c.line, c.said, f)
		}
	}
}

func labels(s []suggestion) []string {
	var out []string
	for _, x := range s {
		out = append(out, x.label)
	}
	return out
}

// The menu offers the fields at a token boundary and while a name is typed,
// and a field's values from the rows held once its colon is, fuzzy-matched.
func TestTheMenuSuggestsFieldsAndTheirValues(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		line string
		want []string
	}{
		{"", []string{"agent:", "status:", "since:"}},
		{"gamma ", []string{"agent:", "status:", "since:"}},
		{"st", []string{"status:"}},
		{"agent:", []string{"claude", "codex", "work-integrator"}},
		{"agent:cdx", []string{"codex"}},
		{"-status:f", []string{"failed"}},
		{"lab:", nil},
	} {
		m := runsBoard(t, filterLaunches())
		typeFilter(m, c.line)
		if got := labels(m.menu()); !slices.Equal(got, c.want) {
			t.Errorf("%q suggests %v, want %v", c.line, got, c.want)
		}
	}
}

// Down and enter take a suggestion: a field leaves its colon for a value, and
// a value completes the token and narrows.
func TestArrowsAndEnterComplete(t *testing.T) {
	t.Parallel()
	m := runsBoard(t, filterLaunches())
	typeFilter(m, "")
	key(m, "down")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.runFilter.input.Value(); got != "status:" {
		t.Fatalf("the second field completed to %q, want status:", got)
	}
	key(m, "down")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.runFilter.input.Value(); got != "status:ok " {
		t.Fatalf("the second value completed to %q, want status:ok", got)
	}
	if got := filtered(m); !slices.Equal(got, []string{"/code/alpha", "/code/gamma"}) {
		t.Errorf("the completed filter kept %v", got)
	}
}

// esc backs out of one thing: the menu, then the line, cleared, and never
// quits the board.
func TestEscDismissesTheMenuBeforeTheLine(t *testing.T) {
	t.Parallel()
	m := runsBoard(t, filterLaunches())
	typeFilter(m, "agent:co")
	if len(m.menu()) == 0 {
		t.Fatal("no menu to dismiss")
	}

	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if len(m.menu()) != 0 || !m.runFilter.focused || m.runFilter.input.Value() != "agent:co" {
		t.Fatalf("the first esc did not dismiss the menu alone: menu %v, focused %t, line %q",
			labels(m.menu()), m.runFilter.focused, m.runFilter.input.Value())
	}
	if cmd != nil {
		if _, quit := cmd().(tea.QuitMsg); quit {
			t.Fatal("esc quit the board")
		}
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.runFilter.focused || m.runFilter.input.Value() != "" || len(filtered(m)) != 3 {
		t.Errorf("the second esc did not close and clear the line: focused %t, line %q, %d listed",
			m.runFilter.focused, m.runFilter.input.Value(), len(filtered(m)))
	}
	if strings.Contains(frame(m), "filter agent") {
		t.Error("a cleared line is still drawn")
	}
}

// Enter with no menu gives the list the keys, the filter still in force, and
// esc from the list then clears it.
func TestEnterKeepsTheFilterAndEscFromTheListClearsIt(t *testing.T) {
	t.Parallel()
	m := runsBoard(t, filterLaunches())
	typeFilter(m, "gamma")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.runFilter.focused || len(filtered(m)) != 1 {
		t.Fatalf("enter: focused %t, %d listed; want the list's keys and one row", m.runFilter.focused, len(filtered(m)))
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if len(filtered(m)) != 3 {
		t.Errorf("esc from the list left %d rows, want the filter cleared", len(filtered(m)))
	}
}

// ? on the sessions tab lists the filter line's syntax: one row per field the
// parser accepts, and no other, each with an example the line takes without a
// refusal and that narrows by that field.
func TestTheSessionsHelpListsExactlyTheFieldsTheLineAccepts(t *testing.T) {
	t.Parallel()
	m := runsBoard(t, filterLaunches(), WithSize(200, 60))
	key(m, "?")
	help := m.help()
	listed := map[string]bool{}
	for _, row := range runFilterHelp() {
		example := strings.TrimSpace(row[0])
		if !strings.Contains(help, row[0]) {
			t.Errorf("the sessions help does not list %q:\n%s", example, help)
		}
		f := parseRunFilter(example, now)
		if len(f.refused) > 0 {
			t.Errorf("the help's example %q is refused: %v", example, f.refused)
		}
		for _, term := range f.terms {
			if term.Field != "" {
				listed[term.Field] = true
			}
		}
	}
	if len(listed) != len(runFilterFields) {
		t.Errorf("the help's examples name the fields %v, the parser accepts %v", listed, runFilterFields)
	}
	for field := range runFilterFields {
		if !listed[field] {
			t.Errorf("the parser accepts %s:, which the help gives no example of", field)
		}
	}
	// No other field token appears in the help's filter rows.
	token := regexp.MustCompile(`\b([a-z]+):`)
	for _, row := range runFilterHelp() {
		for _, match := range token.FindAllStringSubmatch(row[0]+" "+row[1], -1) {
			if _, ok := runFilterFields[match[1]]; !ok {
				t.Errorf("the help names %s:, which the parser does not accept: %v", match[1], row)
			}
		}
	}
}
