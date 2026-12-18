package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// TestEveryTabNamesARepositoryThroughThemesRenderer: wherever a tab draws an
// owner/repo — the repos tab's rows and detail, the cockpit's local work, the
// sessions tab's rows, the tasks tab's questions and pull requests — it is
// theme's RepoName, owner and name each in its ink, and no tab draws one of
// its own.
func TestEveryTabNamesARepositoryThroughThemesRenderer(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORTERM", "truecolor")
	scopes := WithScopes([]theme.Scope{{Owner: "acme", Ink: "accent"}})
	named := func(m *Model, slug string) string { return m.parts.RepoName(slug, theme.Cells(slug)) }
	// The frame is composited cell by cell, which re-spells escapes, so each
	// tab is asked for the line it hands the frame.

	m := New(stubSource{}, onRepos, WithBoard(fixture()), WithClock(func() time.Time { return now }), WithSize(160, 40), scopes)
	cols := m.columnsFor(m.width, []*domain.Repo{&m.board.Repos[0]})
	for _, r := range m.rows {
		if r.repo == nil {
			continue
		}
		label := repoLabel(r.repo)
		if line := m.gridLine(m.cells(r, cols)); !strings.Contains(line, m.parts.RepoName(label, cols.repo)) {
			t.Errorf("the repos tab's row does not name %s through RepoName: %q", label, line)
		}
	}
	if head, _ := m.branchDetail(m.rows[firstBranch(t, m)]); !strings.Contains(head, named(m, "acme-example/mario")) {
		t.Errorf("the detail pane does not name its repository through RepoName: %q", head)
	}

	cockpit := cockpitBoard(t, 160, 40, scopes)
	if line, _ := cockpit.cockpitLocalWork(156); !strings.Contains(line, cockpit.parts.RepoNameAlone("acme-example/mario", 99)) {
		t.Errorf("the cockpit's local work does not name its repository through theme: %q", line)
	}

	sessions := waveBoard(t, WithSize(160, 40), scopes)
	agents := sessions.sessions()
	if len(agents) == 0 {
		t.Fatal("the fixture has no session")
	}
	if line := sessions.runningLine(agents[0], cols); !strings.Contains(line, sessions.parts.RepoName("acme-example/mario", cols.repo)) {
		t.Errorf("the sessions tab does not name its repository through RepoName: %q", line)
	}
	launch := Launch{RepoPath: "/code/acme-example/mario", Branch: "full-status", FinishedAt: now}
	if line := sessions.runsLine(launch, sessions.launchRepo(launch), cols); !strings.Contains(line, sessions.parts.RepoName("acme-example/mario", cols.repo)) {
		t.Errorf("the sessions tab's launch does not name its repository through RepoName: %q", line)
	}

	tasks := questionsBoard(t, &stubQuestions{list: openQuestions()}, 160, 40, scopes)
	for _, q := range openQuestions()[:2] {
		if line := tasks.questionLine(q, 160); !strings.Contains(line, named(tasks, q.Scope)) {
			t.Errorf("the tasks tab does not name %s through RepoName: %q", q.Scope, line)
		}
		if head := tasks.openQuestionLines(q, 160)[0]; head != named(tasks, q.Scope) {
			t.Errorf("the question's preview does not name %s through RepoName: %q", q.Scope, head)
		}
	}
	pr := savedTask("ship it", TaskDone)
	pr.PullRequest = "https://github.com/morris-frank/cappy/pull/5"
	if line := tasks.libraryLine(pr, 160, false); !strings.Contains(line, named(tasks, "morris-frank/cappy")) {
		t.Errorf("the tasks tab's pull request does not name its repository through RepoName: %q", line)
	}

	// Nothing else may brand a repository: the renderer is the one way.
	files, _ := filepath.Glob("*.go")
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "ScopeStyle(") || strings.Contains(string(src), "repoStyle(") {
			t.Errorf("%s draws a repository's name in a style of its own", file)
		}
	}
}

// firstBranch is the index of the board's first branch row.
func firstBranch(t *testing.T, m *Model) int {
	t.Helper()
	for i, r := range m.rows {
		if r.kind == rowBranch {
			return i
		}
	}
	t.Fatal("the board has no branch row")
	return 0
}
