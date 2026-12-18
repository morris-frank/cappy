package tui

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/charmbracelet/x/ansi"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// now is the board's reference instant. Every timestamp in the fixture is
// expressed relative to it, so the golden frame does not age.
var now = time.Date(2026, 8, 13, 9, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return now.Add(-d) }

// fixture is a board built to exercise every band and every signal the
// renderer can draw, including the three ways a source can be unavailable.
func fixture() domain.Board {
	url := "https://github.com/morris-frank/cappy/pull/218"

	return domain.Board{
		Sources: []domain.SourceState{
			{Name: domain.SourceGit, RefreshedAt: ago(12 * time.Second)},
			{Name: domain.SourceGitHub, RefreshedAt: ago(4 * time.Minute)},
			{Name: domain.SourceAgents, RefreshedAt: ago(3 * time.Second)},
		},
		Repos: []domain.Repo{
			{
				Name:          "acme-example/mario",
				Path:          "/code/acme-example/mario",
				Remote:        &domain.Remote{Owner: "acme-example", Name: "mario"},
				DefaultBranch: "main",
				Activity: domain.Activity{
					Commits: []int{4, 9, 0, 2, 1, 0, 0, 6, 3, 1, 0, 0, 2, 1},
					Last:    ago(90 * time.Minute),
				},
				PullRequests: []domain.PullRequest{
					{
						Number: 221, Title: "Widen the slack capture window",
						URL: "https://github.com/morris-frank/cappy/pull/221", HeadRef: "slack-window",
						State: domain.PROpen, Author: "ada", ReviewRequested: true,
						Review: domain.ReviewRequired, Checks: domain.CheckPassing,
						UpdatedAt: ago(3 * time.Hour),
					},
					{
						Number: 219, Title: "Bump the provider",
						URL: "https://github.com/morris-frank/cappy/pull/219", HeadRef: "provider-bump",
						State: domain.PROpen, Author: "grace",
						Checks: domain.CheckPending, UpdatedAt: ago(20 * time.Hour),
					},
				},
				Branches: []domain.Branch{
					{
						Name: "main", IsDefault: true,
						Head:     domain.Commit{Subject: "docs(plan): remove obsolete plan.md", At: ago(90 * time.Minute)},
						Upstream: &domain.Upstream{Ref: "origin/main", Behind: 2},
						Worktree: &domain.Worktree{Path: "/code/acme-example/mario", Main: true, DirtyKnown: true},
					},
					{
						Name:     "full-status",
						Head:     domain.Commit{Subject: "feat(status): rank the workspace board", At: ago(6 * time.Minute)},
						Upstream: &domain.Upstream{Ref: "origin/full-status", Ahead: 3},
						Worktree: &domain.Worktree{
							Path:  "/code/acme-example/mario/.claude/worktrees/full-status",
							Dirty: 7, DirtyKnown: true,
						},
						Agents: []domain.AgentSession{
							// Measured running, and started a level below the
							// checkout: the two things c exists for.
							{
								Identity:  agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "610a6ecf"},
								Path:      "/code/acme-example/mario/.claude/worktrees/full-status",
								Dir:       "/code/acme-example/mario/.claude/worktrees/full-status/internal",
								ConfigDir: "/p/max 1",
								LastWrite: ago(20 * time.Second), Live: domain.LivenessRunning,
							},
						},
					},
					{
						Name:     "meetings-index",
						Head:     domain.Commit{Subject: "feat(meetings): hosted acceptance", At: ago(30 * time.Hour)},
						Upstream: &domain.Upstream{Ref: "origin/meetings-index"},
						Worktree: &domain.Worktree{Path: "/code/acme-example/mario/.claude/worktrees/meetings-index", DirtyKnown: true},
						// A session that wrote recently and is gone. It must
						// not read as live, and its ink must not be the live
						// one either.
						Agents: []domain.AgentSession{
							{
								Identity:  agentlog.Identity{Harness: agentlog.HarnessCodex, SessionID: "019ff265"},
								Path:      "/code/acme-example/mario/.claude/worktrees/meetings-index",
								LastWrite: ago(3 * time.Hour), Live: domain.LivenessDead,
							},
						},
						PR: &domain.PullRequest{
							Number: 218, Title: "Index the meeting store", URL: url,
							HeadRef: "meetings-index", State: domain.PROpen,
							Review: domain.ReviewChangesRequired, Checks: domain.CheckFailing,
							UpdatedAt: ago(28 * time.Hour),
						},
					},
					{
						Name:     "intake-converge",
						Head:     domain.Commit{Subject: "fix(intake): make two captures converge", At: ago(50 * time.Hour)},
						Upstream: &domain.Upstream{Ref: "origin/intake-converge"},
						PR: &domain.PullRequest{
							Number: 214, Title: "Converge overlapping captures", URL: url,
							HeadRef: "intake-converge", State: domain.PROpen,
							Review: domain.ReviewApproved, Checks: domain.CheckPassing,
							UpdatedAt: ago(40 * time.Hour),
						},
					},
					{
						// Merged, still checked out in a tree cappy cut, and
						// clean: the one shape x removes, and the only reason
						// the fixture carries a worktree under .worktrees.
						Name:     "object-store",
						Head:     domain.Commit{Subject: "feat(meetings): persist behind the object store", At: ago(9 * 24 * time.Hour)},
						Merged:   true,
						Upstream: &domain.Upstream{Ref: "origin/object-store", Gone: true},
						Worktree: &domain.Worktree{
							Path:       "/code/acme-example/mario/.worktrees/object-store",
							DirtyKnown: true,
						},
					},
				},
			},
			{
				Name:          "acme/terraform",
				Path:          "/code/acme/terraform",
				Remote:        &domain.Remote{Owner: "acme", Name: "terraform"},
				DefaultBranch: "main",
				Activity: domain.Activity{
					Commits: []int{0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
					Last:    ago(60 * time.Hour),
				},
				Branches: []domain.Branch{
					{
						Name: "main", IsDefault: true,
						Head:     domain.Commit{Subject: "chore(tf): bump provider", At: ago(60 * time.Hour)},
						Upstream: &domain.Upstream{Ref: "origin/main"},
						Worktree: &domain.Worktree{Path: "/code/acme/terraform", Main: true, DirtyKnown: true},
					},
					{
						Name:     "retire-legacy-bucket",
						Head:     domain.Commit{Subject: "chore(tf): retire the legacy bucket", At: ago(70 * 24 * time.Hour)},
						Upstream: &domain.Upstream{Ref: "origin/retire-legacy-bucket"},
					},
				},
			},
			{
				Name: "acme/atlas",
				Path: "/code/acme/atlas",
				Err:  errUnreadable,
			},
		},
	}
}

var errUnreadable = &readErr{}

type readErr struct{}

func (*readErr) Error() string { return "open /code/acme/atlas/.git: permission denied" }

// stubSource stands in for the application. The golden frame is rendered from
// a seeded board, so nothing here is ever called.
type stubSource struct{}

func (stubSource) Collect(context.Context) (domain.Board, error) { return domain.Board{}, nil }
func (stubSource) Agents(context.Context, []string) (map[string][]domain.AgentSession, error) {
	return nil, nil
}

func newModel(t *testing.T, width, height int) *Model {
	t.Helper()
	return New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(width, height),
	)
}

// TestRenderGolden pins the whole frame. It is the test that would catch a
// column drifting, a band being renamed, or a signal quietly disappearing.
func TestRenderGolden(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	assertGolden(t, "board.txt", frame(m))
}

// TestRenderEverything pins the board once a has widened it past what needs
// the operator: the tidy and quiet rows back, in the same ranked list.
func TestRenderEverything(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	key(m, "a")
	assertGolden(t, "board-everything.txt", frame(m))
}

// TestRenderGlyphs pins the badges under the font, which only a terminal is
// handed: the golden frames above are what a pipe reads.
func TestRenderGlyphs(t *testing.T) {
	t.Parallel()
	m := New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
		WithGlyphs(theme.NerdFont()),
	)
	assertGolden(t, "board-glyphs.txt", frame(m))
}

// TestTheBoardOpensOnWhatNeedsYouAndAShowsEverything is the default and its
// way out: the settled rows are hidden, not gone — the summary counts them and
// a brings them back, and a again goes back to what needs you.
func TestTheBoardOpensOnWhatNeedsYouAndAShowsEverything(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 40)

	got := frame(m)
	for _, settled := range []string{"object-store", "retire-legacy-bucket", "provider-bump"} {
		if strings.Contains(got, settled) {
			t.Errorf("the default board shows %s, which asks nothing of the operator", settled)
		}
	}
	for _, wanted := range []string{"full-status", "meetings-index", "slack-window", "unreadable"} {
		if !strings.Contains(got, wanted) {
			t.Errorf("the default board hides %s, which is live or needs acting on", wanted)
		}
	}
	if !strings.Contains(got, "7 branches") {
		t.Error("the summary stopped counting what the default hides")
	}

	key(m, "a")
	if got := frame(m); !strings.Contains(got, "retire-legacy-bucket") || !strings.Contains(got, "provider-bump") {
		t.Errorf("a did not show everything:\n%s", got)
	}
	key(m, "a")
	if m.view.filter != defaultFilter {
		t.Errorf("a second a left the filter at %v, want what needs you", m.view.filter)
	}
}

// TestAQuietDefaultSaysWhereTheRestIs: an empty default is not an empty
// workspace, and the line that says so names the key.
func TestAQuietDefaultSaysWhereTheRestIs(t *testing.T) {
	t.Parallel()
	b := fixture()
	b.Repos = b.Repos[1:2] // terraform: tidy and quiet only
	m := New(stubSource{}, onRepos, WithBoard(b), WithClock(func() time.Time { return now }), WithSize(100, 32))

	if got := frame(m); !strings.Contains(got, "nothing needs you · a shows everything") {
		t.Errorf("an empty default reads as an empty workspace:\n%s", got)
	}
}

// TestEveryRowIsABadgeARepositoryABranchAndAnAge is the row's shape, with
// styling stripped: the badge first, the repository as GitHub names it, the
// branch, and the age flush against the right edge.
func TestEveryRowIsABadgeARepositoryABranchAndAnAge(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 40)
	key(m, "a")

	for _, tc := range []struct{ badge, repo, branch string }{
		{"running", "acme-example/mario", "full-status"},
		{"failing", "acme-example/mario", "meetings-index"},
		{"behind", "acme-example/mario", "main"},
		{"review", "acme-example/mario", remoteMark + "slack-window"},
		{"merged", "acme-example/mario", "object-store"},
		{"open", "acme-example/mario", remoteMark + "provider-bump"},
		{"stale", "acme/terraform", "retire-legacy-bucket"},
		{"quiet", "acme/terraform", "main"},
		{"error", "acme/atlas", "unreadable"},
	} {
		line := rowLine(t, frame(m), tc.repo, tc.branch)
		fields := strings.Fields(strings.TrimPrefix(strings.TrimPrefix(line, theme.SelectionBar), " "))
		if fields[0] != tc.badge {
			t.Errorf("%s: badge %q, want %q: %q", tc.branch, fields[0], tc.badge, line)
		}
		if got := len([]rune(line)); got != 100 && !strings.HasSuffix(line, fields[len(fields)-1]) {
			t.Errorf("%s: the age is not at the right edge: %q", tc.branch, line)
		}
		if strings.Index(line, tc.repo) > strings.Index(line, strings.TrimPrefix(tc.branch, remoteMark)) {
			t.Errorf("%s: the repository does not come before the branch: %q", tc.branch, line)
		}
	}
}

// TestTheRepositoryIsNamedAsGitHubSpellsItAndLinkedToItsPage: the second
// column is the remote's owner/name — capitals and all — linked to its page,
// and a checkout with no usable origin keeps its place under the root.
func TestTheRepositoryIsNamedAsGitHubSpellsItAndLinkedToItsPage(t *testing.T) {
	t.Parallel()
	b := fixture()
	b.Repos[0].Remote = &domain.Remote{Owner: "morris-frank", Name: "cappy"}
	m := New(stubSource{}, onRepos, WithBoard(b), WithClock(func() time.Time { return now }), WithSize(100, 32))

	if got := frame(m); rowLine(t, got, "morris-frank/cappy", "full-status") == "" {
		t.Fatalf("the repository is not named by its remote:\n%s", got)
	}
	if got := m.Render(); !strings.Contains(got, "\x1b]8;;https://github.com/morris-frank/cappy\a") {
		t.Error("the repository is not linked to its GitHub page")
	}
}

// TestUnknownStaysUnknownOnTheBadge: a session nobody measured is never
// "running", and a tree nobody measured is never "quiet".
func TestUnknownStaysUnknownOnTheBadge(t *testing.T) {
	t.Parallel()
	b := fixture()
	b.Repos[0].Branches[1].Agents[0].Live = domain.LivenessUnknown
	b.Repos[1].Branches[0].Worktree.DirtyKnown = false
	m := New(stubSource{}, onRepos, WithBoard(b), WithClock(func() time.Time { return now }), WithSize(100, 40))
	key(m, "a")

	got := frame(m)
	if line := rowLine(t, got, "acme-example/mario", "full-status"); !strings.Contains(line, "writing") || strings.Contains(line, "running") {
		t.Errorf("an unmeasured session is badged as measured: %q", line)
	}
	if line := rowLine(t, got, "acme/terraform", "main"); !strings.Contains(line, "unknown") {
		t.Errorf("an unmeasured tree is badged as quiet: %q", line)
	}
}

// TestEveryRowFitsTheTerminalItIsReadingOn is the theme's rule for the row
// grid, under both vocabularies and with everything showing.
func TestEveryRowFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	for _, glyphs := range []theme.Glyphs{theme.PlainWords(), theme.NerdFont()} {
		for _, width := range []int{50, 60, 80} {
			m := New(stubSource{}, onRepos, WithBoard(fixture()), WithClock(func() time.Time { return now }),
				WithSize(width, 32), WithGlyphs(glyphs))
			key(m, "a")
			// Every row is selected in turn, so every detail pane — and every
			// set of badges — is measured, not only the first row's.
			for i := range m.rows {
				m.cursor = i
				for _, line := range strings.Split(strings.TrimRight(frame(m), "\n"), "\n") {
					if got := lipgloss.Width(line); got > width {
						t.Errorf("at %d columns a line is %d wide: %q", width, got, line)
					}
				}
			}
		}
	}
}

// rowLine is the list row naming both repo and branch.
func rowLine(t *testing.T, frame, repo, branch string) string {
	t.Helper()
	for _, line := range strings.Split(frame, "\n") {
		if (strings.HasPrefix(line, "  ") || strings.HasPrefix(line, theme.SelectionBar+" ")) &&
			strings.Contains(line, repo+" ") && strings.Contains(line, " "+branch+" ") {
			return line
		}
	}
	t.Errorf("no row for %s %s in:\n%s", repo, branch, frame)
	return ""
}

// TestRenderNarrow proves the board still ranks correctly with no room for the
// detail pane, which is the size a split terminal actually gives it.
// TestRenderConfirm pins the one frame in which the board is asking to delete
// something: the selected row naming the key that applies to it, and the
// question with the path in it where the footer's keys usually are. It is the
// frame worth diffing in review, because it is the only one where the next
// keystroke is destructive.
func TestRenderConfirm(t *testing.T) {
	t.Parallel()
	m := removable(&stubRemover{})

	selectBranch(t, m, "object-store")
	key(m, "x")

	assertGolden(t, "board-confirm.txt", frame(m))
}

func TestRenderNarrow(t *testing.T) {
	t.Parallel()
	m := newModel(t, 80, 18)
	assertGolden(t, "board-narrow.txt", frame(m))
}

func TestRenderTooSmall(t *testing.T) {
	t.Parallel()
	m := newModel(t, 40, 8)
	got := frame(m)
	if !strings.Contains(got, "needs at least") {
		t.Fatalf("expected a size message, got %q", got)
	}
}

// TestRankingPutsLiveWorkFirst asserts the board's central claim: the first
// selectable row is the branch an agent is writing to, and it got there by
// position, not by colour.
func TestRankingPutsLiveWorkFirst(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)

	first := firstLine(frame(m), theme.SelectionBar)
	if !strings.Contains(first, "full-status") || !strings.Contains(first, "running") {
		t.Fatalf("expected the live branch on top, got %q", first)
	}
}

// TestFilterNeedsYouHidesSettledWork proves the filter narrows to what the
// operator opened the board for, and that the summary still says how much was
// hidden.
func TestFilterNeedsYouHidesSettledWork(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	key(m, "a")
	key(m, "f") // all -> needs you

	got := frame(m)
	if strings.Contains(got, "retire-legacy-bucket") {
		t.Fatal("a stale branch survived the needs-you filter")
	}
	if !strings.Contains(got, "full-status") {
		t.Fatal("the dirty, unpushed branch was filtered out")
	}
	if !strings.Contains(got, "7 branches") {
		t.Fatal("the summary stopped reporting the unfiltered total")
	}
}

// TestClickingAChipNarrowsToItsBandAndClickingItAgainClears covers the whole of
// what a clickable chip is. The column is read off the rendered strip rather
// than computed here, so the test fails if the renderer and the click handler
// ever stop agreeing about where a chip sits.
func TestClickingAChipNarrowsToItsBandAndClickingItAgainClears(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)

	col := chipColumn(t, m, "blocked")
	click(m, col, m.summaryLine())

	got := frame(m)
	if !strings.Contains(got, "meetings-index") {
		t.Fatalf("the blocked branch was filtered out by a click on its own chip:\n%s", got)
	}
	if strings.Contains(got, "full-status") {
		t.Fatalf("a live branch survived a click on the blocked chip:\n%s", got)
	}
	if !strings.Contains(got, "showing blocked") {
		t.Fatalf("the summary did not report the narrowing:\n%s", got)
	}

	click(m, col, m.summaryLine())
	if got := frame(m); !strings.Contains(got, "full-status") {
		t.Fatalf("a second click on the same chip did not clear the filter:\n%s", got)
	}
}

// TestAChipClickAndTheFilterKeyDriveOneState is the half that keeps the two
// ways of narrowing from becoming two filters. A band a click selected is a
// value of the same field f cycles, so f backs out of it.
func TestAChipClickAndTheFilterKeyDriveOneState(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)

	click(m, chipColumn(t, m, "act"), m.summaryLine())
	if m.view.filter != filterForBand(domain.BandAct) {
		t.Fatalf("filter = %v, want the act band", m.view.filter)
	}

	press(m, "f")
	if m.view.filter != defaultFilter {
		t.Fatalf("filter = %v after f, want the cycle to start over at what needs you", m.view.filter)
	}
}

// TestARepositoryRowLinksToItsPageOrToItsCheckout pins both targets a heading
// can carry: the GitHub page where cappy parsed a remote, and the checkout
// itself where it could not — a link to a page that may not exist is worse than
// no link at all.
func TestARepositoryRowLinksToItsPageOrToItsCheckout(t *testing.T) {
	t.Parallel()
	got := newModel(t, 100, 32).Render()

	for _, want := range []string{
		"\x1b]8;;https://github.com/acme-example/mario\a",
		"\x1b]8;;file:///code/acme/atlas\a",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the board carries no hyperlink %q", want)
		}
	}
}

// TestNoHyperlinkReachesANonTerminalWriter is theme's rule applied to the one
// escape this board emits that is not a colour. A piped board, a golden frame
// and `status --frame` must carry the name and not the URL behind it.
func TestNoHyperlinkReachesANonTerminalWriter(t *testing.T) {
	t.Parallel()
	got := frame(newModel(t, 100, 32))

	for _, leak := range []string{"\x1b", "github.com", "file://"} {
		if strings.Contains(got, leak) {
			t.Errorf("a hyperlink reached a non-terminal writer (%q):\n%s", leak, got)
		}
	}
}

// TestTruncatingAStyledLineKeepsAHyperlinkWhole covers the trap an OSC 8
// sequence sets for a cut: its payload is a URL, and "github.com" holds an
// 'm', so a cut that measured the escape as text prints the rest of the target
// into the row, and one that dropped its closing sequence links everything
// after it.
func TestTruncatingAStyledLineKeepsAHyperlinkWhole(t *testing.T) {
	t.Parallel()
	line := theme.Hyperlink("https://github.com/acme-example/mario", "acme-example/mario") + "  and more besides"

	got := theme.Truncate(line, 10)
	if plain := ansi.Strip(got); strings.Contains(plain, "github.com") || theme.Cells(got) > 10 {
		t.Fatalf("the cut leaked the hyperlink into the text: %q", got)
	}
	if !strings.HasSuffix(got, "\x1b]8;;\x1b\\") {
		t.Fatalf("the cut left the hyperlink open: %q", got)
	}
}

// TestQueryMatchesPullRequestNumber covers the search reaching past the branch
// name into what the row shows.
func TestQueryMatchesPullRequestNumber(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	press(m, "/")
	for _, key := range []string{"2", "1", "8"} {
		press(m, key)
	}

	got := frame(m)
	if !strings.Contains(got, "meetings-index") {
		t.Fatal("searching for a pull request number did not find its branch")
	}
	if strings.Contains(got, "intake-converge") {
		t.Fatal("the search matched a branch with a different pull request")
	}
}

// TestUnknownIsNotAbsent is the honesty test. With GitHub skipped, a branch
// with no pull request must not be reported as having none.
//
// It is also what the freshness strip's removal had to survive: the durations
// went and this did not, so a source that is off or failed is still named in
// the header beside a board drawn without it.
func TestUnknownIsNotAbsent(t *testing.T) {
	t.Parallel()
	board := fixture()
	board.SetSource(domain.SourceState{Name: domain.SourceGitHub, Skipped: true})

	m := New(stubSource{}, onRepos,
		WithBoard(board),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
	)

	got := frame(m)
	if !strings.Contains(got, "github off") {
		t.Fatal("the header did not report the skipped source")
	}
	if !strings.Contains(got, "the GitHub source is off") {
		t.Fatalf("a branch with no pull request claimed it had none:\n%s", got)
	}
}

// TestTheHeaderIsTheBoardsOwnChrome covers the two halves of what the header
// became. It names this binary, because `cappy launch` prints no banner
// above the board and this line is the only place the tool says what it is;
// and it carries no freshness reading for a source that is answering, because
// three durations nobody acts on were most of the width the title needs.
//
// The fixture's three sources are all healthy, so a healthy board's header is
// the title and nothing else.
func TestTheHeaderIsTheBoardsOwnChrome(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)

	header := strings.Split(frame(m), "\n")[0]
	if !strings.Contains(header, "Cappy-worker") {
		t.Errorf("header = %q, want it to name this binary", header)
	}
	for _, stale := range []string{"git now", "github 4m", "agents now"} {
		if strings.Contains(header, stale) {
			t.Errorf("header = %q, want no freshness reading for an answering source (%q)", header, stale)
		}
	}
}

// TestTwoScopesAreNotBrandedInOneInk: the repository column is the scope's
// own brand, so two repositories from two configured owners must not share a
// colour, and an owner nobody configured is drawn as any other.
func TestTwoScopesAreNotBrandedInOneInk(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORTERM", "truecolor")
	m := New(stubSource{}, onRepos, WithBoard(fixture()), WithClock(func() time.Time { return now }), WithSize(100, 32),
		WithScopes([]theme.Scope{{Owner: "jdoe", Ink: "peer1"}, {Owner: "acme", Ink: "accent"}}))
	// The owner's ink is the name's first escape.
	ink := func(repo *domain.Repo) string {
		return strings.SplitN(m.parts.RepoName(repoLabel(repo), 40), "m", 2)[0]
	}

	mine := ink(&domain.Repo{Name: "jdoe/mario"})
	theirs := ink(&domain.Repo{Name: "acme/mario"})
	if mine == theirs {
		t.Errorf("two scopes were inked alike (%q)", mine)
	}
	if remote := ink(&domain.Repo{Name: "elsewhere/mario", Remote: &domain.Remote{Owner: "Acme", Name: "mario"}}); remote != theirs {
		t.Errorf("a remote's owner did not decide the brand (%q, want %q)", remote, theirs)
	}
	if other := ink(&domain.Repo{Name: "globex/mario"}); other == mine || other == theirs {
		t.Errorf("an unconfigured owner was branded (%q)", other)
	}
}

// TestARemotePullRequestIsARowOfItsOwn is the board covering the repository
// rather than this checkout. Neither of these two pull requests has a branch
// here, and until they were rows the operator's own dashboard could not show
// a review somebody was waiting on.
func TestARemotePullRequestIsARowOfItsOwn(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	key(m, "a")
	got := frame(m)

	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, "slack-window") && !strings.Contains(line, "review") {
			t.Errorf("a review requested of the operator is not badged as one: %q", line)
		}
	}
	selectPullRequest(t, m, "221")
	if got := frame(m); !strings.Contains(got, "act · #221 review requested · by ada") {
		t.Errorf("the detail does not carry the row's band and reasons:\n%s", got)
	}

	// A review requested of the operator is their move; a colleague's own open
	// pull request is not, and ranking it as one would empty the band of
	// meaning.
	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, "provider-bump") && !strings.Contains(line, "open") {
			t.Errorf("a pull request nobody asked the operator about is not merely open: %q", line)
		}
	}
}

// The mark is what says "not a branch of this checkout" once styling is gone,
// which is every piped board, every NO_COLOR terminal and this frame.
func TestARemoteRowIsDistinguishableWithStylingStripped(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	key(m, "a")
	got := frame(m)

	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, "slack-window") && !strings.Contains(line, remoteMark) {
			t.Errorf("a remote pull request reads as a local branch: %q", line)
		}
		if strings.Contains(line, "intake-converge") && strings.Contains(line, remoteMark) {
			t.Errorf("a local branch is marked as remote: %q", line)
		}
	}
}

// o opens a pull request, so a row that already has one is not a row it acts
// on: that pull request is the pane's badge.
func TestOIgnoresARowThatAlreadyHasAPullRequest(t *testing.T) {
	t.Parallel()
	var opened string
	m := New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
		WithOpener(func(url string) error { opened = url; return nil }),
	)

	press(m, "/")
	for _, key := range []string{"2", "2", "1"} {
		press(m, key)
	}
	press(m, "enter") // leave the filter prompt, keeping the query
	press(m, "o")
	press(m, "esc")
	selectBranch(t, m, "intake-converge")
	press(m, "o")

	if opened != "" {
		t.Errorf("opened %q on rows that already have a pull request", opened)
	}
}

// o on a pushed branch with no pull request opens GitHub's page for opening
// one, from the branch's upstream.
func TestOOpensAPullRequestForAPushedBranchWithoutOne(t *testing.T) {
	t.Parallel()
	var opened string
	m := New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
		WithOpener(func(url string) error { opened = url; return nil }),
	)

	key(m, "a")
	selectBranch(t, m, "retire-legacy-bucket")
	press(m, "o")

	if want := "https://github.com/acme/terraform/compare/retire-legacy-bucket?expand=1"; opened != want {
		t.Errorf("opened %q, want %q", opened, want)
	}
}

// The footer offers o and w only on a row they would act on: o where the
// branch is pushed and has no pull request, w where it has no worktree.
func TestTheFooterOffersOAndWOnlyWhereTheirTargetIsAbsent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		branch   string
		openPR   bool
		worktree bool
	}{
		{"full-status", true, false},
		{"intake-converge", false, true},
		{"meetings-index", false, false},
		{"retire-legacy-bucket", true, true},
		{"object-store", false, false},
	} {
		m := boardWith(&stubCreator{path: "/somewhere"})
		key(m, "a")
		selectBranch(t, m, tc.branch)
		footer := ansi.Strip(m.footer())
		if got := strings.Contains(footer, "open PR"); got != tc.openPR {
			t.Errorf("%s: footer offers o %v, want %v: %q", tc.branch, got, tc.openPR, footer)
		}
		if got := strings.Contains(footer, "worktree"); got != tc.worktree {
			t.Errorf("%s: footer offers w %v, want %v: %q", tc.branch, got, tc.worktree, footer)
		}
	}
}

// With GitHub off the board carries no remote rows at all, and it still draws.
// An empty remote and an unasked one are the same picture only if the board is
// allowed to say which it is — the header does, the rows must not invent one.
func TestTheBoardDrawsWithNoGitHubSource(t *testing.T) {
	t.Parallel()
	board := fixture()
	for i := range board.Repos {
		board.Repos[i].PullRequests = nil
	}
	board.SetSource(domain.SourceState{Name: domain.SourceGitHub, Skipped: true})

	m := New(stubSource{}, onRepos,
		WithBoard(board),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
	)

	got := frame(m)
	if !strings.Contains(got, "github off") {
		t.Error("the header did not report the skipped source")
	}
	if strings.Contains(got, remoteMark) {
		t.Errorf("a remote row was drawn with nothing consulted:\n%s", got)
	}
	if !strings.Contains(got, "full-status") {
		t.Errorf("the local half of the board stopped drawing:\n%s", got)
	}
}

// frame renders the board the way a command does: through the theme's writer,
// which strips styling for a destination that is not a terminal. That is what
// makes a golden frame a claim about layout, and it exercises the same path
// "mario status --frame" writes through.
func frame(m *Model) string {
	var buf bytes.Buffer
	w := theme.NewWriter(&buf)
	if _, err := io.WriteString(w, m.Render()); err != nil {
		panic(err)
	}
	return buf.String()
}

// press drives one printable keystroke through the model, which is the only
// entry point the dashboard has and so the only one worth testing through.
func press(m *Model, key string) {
	r := []rune(key)[0]
	m.Update(tea.KeyPressMsg{Code: r, Text: key})
}

// click drives one left click at a cell, which is the board's other entry
// point and the only one a mouse has.
func click(m *Model, x, y int) {
	m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
}

// chipColumn is where the rendered summary strip actually put a chip. Read off
// the frame rather than recomputed, so a test clicks where an operator would.
func chipColumn(t *testing.T, m *Model, label string) int {
	t.Helper()

	summary := strings.Split(frame(m), "\n")[m.summaryLine()]
	col := strings.Index(summary, label)
	if col < 0 {
		t.Fatalf("the summary strip has no %q chip: %q", label, summary)
	}
	return col
}

func firstLine(frame, prefix string) string {
	for _, line := range strings.Split(frame, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			return line
		}
	}
	return ""
}

// trimTrailing strips the right-hand padding off every line.
//
// Not cosmetic: the repository's pre-commit hooks strip trailing whitespace
// from every committed file, so a golden frame that kept its padding would be
// rewritten out from under this test on the very commit that added it. The
// frame's claim is about columns and content, and neither is carried by the
// spaces after the last character. The tour snapshot is normalised the same way
// and for the same reason.
func trimTrailing(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	return strings.Join(lines, "\n")
}

// assertGolden compares against testdata, rewriting it under UPDATE_GOLDEN=1.
func assertGolden(t *testing.T, name, got string) {
	t.Helper()

	got = trimTrailing(got)

	path := filepath.Join("testdata", name)
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		return
	}

	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (rerun with UPDATE_GOLDEN=1 to create it): %v", err)
	}
	if got != string(want) {
		t.Errorf("frame differs from %s\n--- want ---\n%s\n--- got ---\n%s", path, want, got)
	}
}

// stubCreator stands in for the one thing the board does that writes.
type stubCreator struct {
	repo, branch string
	path         string
	err          error
}

func (c *stubCreator) Create(_ context.Context, repo, branch string) (string, error) {
	c.repo, c.branch = repo, branch
	return c.path, c.err
}

// boardWith builds the fixture board wired with a creator, which is the one
// configuration in which w does anything.
func boardWith(creator WorktreeCreator) *Model {
	return New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
		WithWorktreeCreator(creator),
	)
}

// arrowKeys are the named keys key sends by name, the board's navigation.
var arrowKeys = map[string]rune{"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight}

// key drives exactly one keystroke, which is what a finger does. press sends
// two, which is harmless for a key that toggles and is not for one that writes.
func key(m *Model, k string) {
	if code, ok := arrowKeys[k]; ok {
		m.Update(tea.KeyPressMsg{Code: code})
		return
	}
	m.Update(tea.KeyPressMsg{Code: []rune(k)[0], Text: k})
}

// selectBranch puts the cursor on a named branch by stepping the way an
// operator does, so the test moves through the board rather than around it.
func selectBranch(t *testing.T, m *Model, name string) {
	t.Helper()

	key(m, "g")
	for i := 0; i < len(m.rows); i++ {
		if row, ok := m.selected(); ok && row.branch != nil && row.branch.Name == name {
			return
		}
		key(m, "down")
	}
	t.Fatalf("no row for branch %q", name)
}

// A branch that exists only as a ref was enter's dead end. w is the answer,
// and it ends the board the same way enter does: on a path the shell cds into.
func TestCuttingAWorktreeForABranchThatHasNone(t *testing.T) {
	t.Parallel()
	creator := &stubCreator{path: "/code/acme-example/mario/.worktrees/intake-converge"}
	m := boardWith(creator)

	selectBranch(t, m, "intake-converge")
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})

	if creator.repo != "/code/acme-example/mario" || creator.branch != "intake-converge" {
		t.Errorf("created for %q %q, want the selected row's repository and branch", creator.repo, creator.branch)
	}
	if m.Chosen() != creator.path {
		t.Errorf("chose %q, want the new worktree %q", m.Chosen(), creator.path)
	}
	if cmd == nil {
		t.Error("the board did not quit on the worktree it cut")
	}
	if m.err != nil {
		t.Errorf("unexpected error: %v", m.err)
	}
}

// A branch already checked out somewhere is enter's case. w must not cut a
// second tree for it, because the first one is where the operator's work is.
func TestWIgnoresABranchThatAlreadyHasAWorktree(t *testing.T) {
	t.Parallel()
	creator := &stubCreator{path: "/somewhere/else"}
	m := boardWith(creator)

	selectBranch(t, m, "full-status")
	key(m, "w")

	if creator.branch != "" {
		t.Errorf("cut a second worktree for %q", creator.branch)
	}
	if m.Chosen() != "" {
		t.Errorf("quit on %q, want the board still standing", m.Chosen())
	}
}

// A creation that fails leaves the board up and says so where m.err already
// draws. Crashing out of a dashboard loses the very rows that explain why.
func TestAFailedWorktreeIsReportedOnTheBoard(t *testing.T) {
	t.Parallel()
	creator := &stubCreator{err: errUnreadable}
	m := boardWith(creator)

	selectBranch(t, m, "intake-converge")
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})

	if len(answers(t, cmd)) != 0 {
		t.Error("the board quit on a creation that failed")
	}
	if m.Chosen() != "" {
		t.Errorf("chose %q after a failure", m.Chosen())
	}
	if !strings.Contains(frame(m), errUnreadable.Error()) {
		t.Errorf("the failure never reached the footer:\n%s", frame(m))
	}
}

// The board is read-only until something is wired in to write, and a board
// built without a creator says nothing and does nothing on w.
func TestWDoesNothingWithNoCreatorWired(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)

	selectBranch(t, m, "intake-converge")
	key(m, "w")

	if m.Chosen() != "" || m.err != nil {
		t.Errorf("chose %q, err %v, want neither", m.Chosen(), m.err)
	}
}

// The affordance has to be legible on the row it applies to, with styling
// stripped — the footer's w says the key exists, not that this row is one of
// the rows it means something on.
func TestTheDetailPaneSaysABranchHasNoWorktree(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)

	selectBranch(t, m, "intake-converge")
	if got := frame(m); !strings.Contains(got, "no worktree — w cuts one") {
		t.Errorf("the detail pane did not offer the worktree:\n%s", got)
	}

	selectBranch(t, m, "full-status")
	if got := frame(m); strings.Contains(got, "no worktree") {
		t.Errorf("a branch with a worktree was offered one:\n%s", got)
	}
}

// stubRemover stands in for the one thing the board does that deletes.
type stubRemover struct {
	repo, path string
	calls      int
	err        error
}

func (r *stubRemover) Remove(_ context.Context, repo, path string) error {
	r.calls++
	r.repo, r.path = repo, path
	return r.err
}

// removable builds the fixture board wired to remove, which is the one
// configuration in which x does anything.
func removable(remover WorktreeRemover) *Model {
	m := New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
		WithWorktreeRemover(remover),
	)
	// x's one shape is tidy, which the default hides: a is how an operator
	// reaches it, and so is how these tests do.
	key(m, "a")
	return m
}

// The first act. x deletes nothing — it asks, and the question carries the
// path, because the path is the whole of what the operator is checking.
func TestXAsksBeforeRemovingAndNamesThePath(t *testing.T) {
	t.Parallel()
	remover := &stubRemover{}
	m := removable(remover)

	selectBranch(t, m, "object-store")
	key(m, "x")

	if remover.calls != 0 {
		t.Fatal("the worktree was removed on the first keystroke")
	}
	got := frame(m)
	if !strings.Contains(got, "remove /code/acme-example/mario/.worktrees/object-store?") {
		t.Errorf("the confirmation did not name the path:\n%s", got)
	}
}

// The second act, answered. The removal reaches the adapter with the row's own
// repository and worktree, and the board stays up on what is left.
func TestTheConfirmedRemovalReachesTheAdapter(t *testing.T) {
	t.Parallel()
	remover := &stubRemover{}
	m := removable(remover)

	selectBranch(t, m, "object-store")
	key(m, "x")
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})

	if remover.calls != 1 {
		t.Fatalf("removed %d times, want 1", remover.calls)
	}
	if remover.repo != "/code/acme-example/mario" ||
		remover.path != "/code/acme-example/mario/.worktrees/object-store" {
		t.Errorf("removed %q in %q, want the selected row's own", remover.path, remover.repo)
	}
	if m.Declined() {
		t.Error("a removal that went ahead still reports a decline")
	}
	if cmd == nil {
		t.Error("the board did not refresh after deleting a worktree it was drawing")
	}
	if m.err != nil {
		t.Errorf("unexpected error: %v", m.err)
	}
}

// Declining deletes nothing, leaves the board standing, and is the command's
// outcome: exit 3 reaches the operator through Declined.
func TestDecliningRemovesNothingAndIsTheCommandsOutcome(t *testing.T) {
	t.Parallel()
	remover := &stubRemover{}
	m := removable(remover)

	selectBranch(t, m, "object-store")
	key(m, "x")
	key(m, "n")

	if remover.calls != 0 {
		t.Fatal("a declined removal still deleted a worktree")
	}
	if !m.Declined() {
		t.Error("the decline is not the command's outcome")
	}
	if m.confirming.open() {
		t.Error("the confirmation is still open after an answer")
	}
	if got := frame(m); strings.Contains(got, "remove /code") {
		t.Errorf("the question is still on the footer:\n%s", got)
	}
}

// Any key but y is a decline, because the safe answer is the one a mistyped
// keystroke gives.
func TestOnlyYRemoves(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"n", "esc", "q", "j"} {
		remover := &stubRemover{}
		m := removable(remover)

		selectBranch(t, m, "object-store")
		key(m, "x")
		m.Update(tea.KeyPressMsg{Code: []rune(k)[0], Text: k})

		if remover.calls != 0 {
			t.Errorf("%q removed the worktree", k)
		}
		if !m.Declined() {
			t.Errorf("%q was not read as a decline", k)
		}
	}
}

// The rule is domain.RemovableWorktree's and the board merely reports it —
// every reason it can refuse for is tested there. What this asserts is that the
// board asks it at all, on every row it could be pressed on, and that the
// refusal reaches the operator rather than being a key that silently does
// nothing: a dirty live branch, a blocked one, the repository's own checkout,
// and a tidy branch with nothing checked out.
func TestXRefusesEverythingButATidyWorktreeCappyCut(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ branch, want string }{
		{"full-status", "not tidying"},
		{"meetings-index", "not tidying"},
		{"main", "not tidying"},
		{"retire-legacy-bucket", "nothing is checked out"},
	} {
		remover := &stubRemover{}
		m := removable(remover)

		selectBranch(t, m, tc.branch)
		key(m, "x")

		if remover.calls != 0 {
			t.Fatalf("%s: a refused row was removed anyway", tc.branch)
		}
		if m.confirming.open() {
			t.Errorf("%s: a refused row was asked about", tc.branch)
		}
		if m.err == nil || !strings.Contains(m.err.Error(), tc.want) {
			t.Errorf("%s: refusal was %v, want it to say %q", tc.branch, m.err, tc.want)
		}
	}
}

// A removal that fails leaves the board up and says so where m.err already
// draws, exactly as a failed creation does. Crashing out of a dashboard loses
// the rows that explain why.
func TestAFailedRemovalIsReportedOnTheBoard(t *testing.T) {
	t.Parallel()
	remover := &stubRemover{err: errUnreadable}
	m := removable(remover)

	selectBranch(t, m, "object-store")
	key(m, "x")
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})

	if len(answers(t, cmd)) != 0 {
		t.Error("the board refreshed after a removal that never happened")
	}
	if !strings.Contains(frame(m), errUnreadable.Error()) {
		t.Errorf("the failure never reached the footer:\n%s", frame(m))
	}
	if m.Declined() {
		t.Error("a failure was recorded as a decline")
	}
}

// The board is read-only until something is wired in to delete, and a board
// built without a remover says nothing and asks nothing on x.
func TestXDoesNothingWithNoRemoverWired(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	key(m, "a")

	selectBranch(t, m, "object-store")
	key(m, "x")

	if m.confirming.open() || m.err != nil {
		t.Errorf("asked about %+v, err %v, want neither", m.confirming, m.err)
	}
}

// The affordance is on the row it applies to, with styling stripped — the
// footer's x says the key exists, not that this row is one of the few it means
// anything on.
func TestTheDetailPaneOffersTheRemovalOnlyWhereItApplies(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	key(m, "a")

	selectBranch(t, m, "object-store")
	if got := frame(m); !strings.Contains(got, "x removes /code/acme-example/mario/.worktrees/object-store") {
		t.Errorf("the detail pane did not offer the removal:\n%s", got)
	}

	selectBranch(t, m, "full-status")
	if got := frame(m); strings.Contains(got, "x removes") {
		t.Errorf("a dirty worktree was offered for removal:\n%s", got)
	}
}

// badgeLine is the pane's badge line in a piped frame, or "" where none is
// drawn.
func badgeLine(m *Model) string {
	for _, line := range strings.Split(frame(m), "\n") {
		if strings.HasPrefix(line, "go to") {
			return line
		}
	}
	return ""
}

// TestThePaneOffersABadgeOnlyForATargetTheRowHas: a badge that did nothing
// when clicked would read as the board being broken.
func TestThePaneOffersABadgeOnlyForATargetTheRowHas(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	key(m, "a")

	selectBranch(t, m, "full-status")
	if got, want := badgeLine(m), "go to            resume       cd worktree  "; got != want {
		t.Errorf("a Claude session with no pull request: %q, want %q", got, want)
	}

	// A codex session in the worktree itself: the session line would only
	// repeat the worktree's, so it is not a second badge.
	selectBranch(t, m, "meetings-index")
	if got, want := badgeLine(m), "go to         PR #218    cd worktree  "; got != want {
		t.Errorf("a pull request and a worktree: %q, want %q", got, want)
	}

	for i := 0; i < len(m.rows); i++ {
		m.cursor = i
		r, _ := m.selected()
		if r.kind == rowRepo && badgeLine(m) != "" {
			t.Errorf("an unreadable repository has nowhere to go and drew %q", badgeLine(m))
		}
		if r.kind == rowPullRequest && badgeLine(m) != "go to         PR #"+strconv.Itoa(r.pr.Number) {
			t.Errorf("a pull request with nothing checked out drew %q", badgeLine(m))
		}
	}
}

// TestThePullRequestBadgeIsAHyperlinkToThePageOOpens, so the terminal's own
// click and the board's o cannot disagree.
func TestThePullRequestBadgeIsAHyperlinkToThePageOOpens(t *testing.T) {
	t.Parallel()
	m := newModel(t, 100, 32)
	selectBranch(t, m, "meetings-index")

	if want := "\x1b]8;;https://github.com/morris-frank/cappy/pull/218\x1b\\"; !strings.Contains(m.detail(), want) {
		t.Errorf("the pane carries no hyperlink to the pull request:\n%q", m.detail())
	}
}

// TestClickingABadgeGoesWhereItSays: the pull request opens as o opens it,
// and a command ends the board on that one line, as c does — the resume line
// spelled as agentrun's Notice footer spells it.
func TestClickingABadgeGoesWhereItSays(t *testing.T) {
	t.Parallel()
	var opened string
	build := func() *Model {
		return New(stubSource{}, onRepos, WithBoard(fixture()), WithClock(func() time.Time { return now }),
			WithSize(100, 32), WithOpener(func(url string) error { opened = url; return nil }))
	}
	clickOn := func(m *Model, label string) {
		t.Helper()
		col := strings.Index(badgeLine(m), label)
		if col < 0 {
			t.Fatalf("no %q badge in %q", label, badgeLine(m))
		}
		click(m, col, m.badgeLineY())
	}

	m := build()
	selectBranch(t, m, "meetings-index")
	clickOn(m, "PR #218")
	if opened != "https://github.com/morris-frank/cappy/pull/218" || m.Copied() != "" {
		t.Errorf("the pull request badge opened %q and copied %q", opened, m.Copied())
	}

	m = build()
	selectBranch(t, m, "full-status")
	clickOn(m, "resume")
	if want := "cd /code/acme-example/mario/.claude/worktrees/full-status/internal && CLAUDE_CONFIG_DIR='/p/max 1' claude -r 610a6ecf"; m.Copied() != want {
		t.Errorf("the resume badge ended on %q, want %q", m.Copied(), want)
	}

	m = build()
	selectBranch(t, m, "full-status")
	clickOn(m, "cd worktree")
	if want := "cd /code/acme-example/mario/.claude/worktrees/full-status"; m.Copied() != want {
		t.Errorf("the worktree badge ended on %q, want %q", m.Copied(), want)
	}

	// A codex session below its worktree is a cd session badge of its own.
	codexBelow := fixture()
	for i := range codexBelow.Repos[0].Branches {
		if b := &codexBelow.Repos[0].Branches[i]; b.Name == "meetings-index" {
			b.Agents[0].Dir = b.Worktree.Path + "/internal"
		}
	}
	m = New(stubSource{}, onRepos, WithBoard(codexBelow), WithClock(func() time.Time { return now }), WithSize(100, 32))
	selectBranch(t, m, "meetings-index")
	clickOn(m, "cd session")
	if want := "cd /code/acme-example/mario/.claude/worktrees/meetings-index/internal"; m.Copied() != want {
		t.Errorf("the session badge ended on %q, want %q", m.Copied(), want)
	}

	// With a focus port wired, a cd badge opens a shell there as enter does,
	// and copies nothing.
	for _, tc := range []struct{ branch, label, dir string }{
		{"full-status", "cd worktree", "/code/acme-example/mario/.claude/worktrees/full-status"},
		{"meetings-index", "cd session", "/code/acme-example/mario/.claude/worktrees/meetings-index/internal"},
	} {
		opener := &stubOpener{}
		m = openerBoard(opener, codexBelow, 100)
		selectBranch(t, m, tc.branch)
		col := strings.Index(badgeLine(m), tc.label)
		if col < 0 {
			t.Fatalf("no %q badge in %q", tc.label, badgeLine(m))
		}
		_, cmd := m.Update(clickAt(col, m.badgeLineY()))
		run(t, m, cmd)
		if len(opener.dirs) != 1 || opener.dirs[0] != tc.dir || m.Copied() != "" {
			t.Errorf("the %s badge opened %q and copied %q, want %q opened", tc.label, opener.dirs, m.Copied(), tc.dir)
		}
	}
}

// onRepos opens a board on the repos tab rather than the cockpit, for a test
// about the repos tab itself.
var onRepos Option = func(m *Model) { m.screen = screenBoard }

// showTab turns to the named tab by the digit the strip numbers it with, as
// an operator would, so a test reads the same whatever the strip's order. On
// the tasks tab the find field takes a digit as text, so down gives the list
// focus first, as an operator would.
func showTab(m *Model, name string) {
	leaveTaskFind(m)
	for i, tb := range tabs {
		if tb.name == name {
			key(m, string(rune('1'+i)))
			return
		}
	}
	panic("no tab named " + name)
}

// leaveTaskFind gives the tasks tab's list focus when its find field has it,
// so the next key is a key and not text.
func leaveTaskFind(m *Model) {
	if m.screen == screenTasks && !m.taskListFocus {
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
}

// TestTheLegendIsEachBandsMarkAndCountRightAligned: under the font a band is
// its mark and its count, without it the word and the count; the legend ends
// at the line's edge, and where it will not fit it is cut before the totals.
func TestTheLegendIsEachBandsMarkAndCountRightAligned(t *testing.T) {
	t.Parallel()
	for _, glyphs := range []theme.Glyphs{theme.PlainWords(), theme.NerdFont()} {
		for _, width := range []int{50, 60, 80, 100} {
			m := New(stubSource{}, onRepos, WithBoard(fixture()), WithClock(func() time.Time { return now }),
				WithSize(width, 32), WithGlyphs(glyphs))
			key(m, "a")
			box, ok := m.controlsBox()
			if !ok {
				continue
			}
			line := strings.TrimRight(ansi.Cut(ansi.Strip(strings.Split(frame(m), "\n")[m.summaryLine()]), box.Min.X, box.Max.X), " ")
			width := box.Dx()

			if got := lipgloss.Width(line); got > width {
				t.Errorf("at %d columns the summary is %d wide: %q", width, got, line)
			}
			if !strings.HasPrefix(line, "3 repos · 7 branches") {
				t.Errorf("at %d columns the legend cost the totals: %q", width, line)
			}
			chips := m.chips(box.Min.X, width)
			if len(chips) == 0 {
				continue
			}
			if last := chips[len(chips)-1]; last.col+last.width != box.Max.X {
				t.Errorf("at %d columns the legend is not right-aligned: %q", width, line)
			}
			for _, c := range chips {
				want := glyphs.Band(c.band.Label()) + " "
				if !strings.Contains(line, want) {
					t.Errorf("at %d columns the legend has no %q: %q", width, want, line)
				}
			}
			if glyphs == theme.NerdFont() && strings.Contains(line, "live") {
				t.Errorf("under the font the legend spells a band out: %q", line)
			}
		}
	}
}

// TestAWideBranchNameKeepsTheAgeAtTheRightEdge: a column is padded in cells,
// never runes. A branch named in wide characters — CJK, an emoji — counted as
// one column a rune pushed the age past the edge on its own row alone, and the
// cut then ate it.
func TestAWideBranchNameKeepsTheAgeAtTheRightEdge(t *testing.T) {
	t.Parallel()
	b := fixture()
	b.Repos[0].Branches[0].Name = "修正-テキスト"
	m := New(stubSource{}, onRepos, WithBoard(b), WithClock(func() time.Time { return now }), WithSize(100, 32))
	key(m, "a")

	var wide, plain string
	for _, line := range strings.Split(frame(m), "\n") {
		switch {
		case strings.Contains(line, "修正-テキスト"):
			wide = line
		case strings.Contains(line, " meetings-index "):
			plain = line
		}
	}
	if wide == "" || plain == "" {
		t.Fatalf("no row for the wide branch or its neighbour:\n%s", frame(m))
	}
	if got, want := lipgloss.Width(wide), lipgloss.Width(plain); got != want {
		t.Errorf("the wide branch's row is %d cells and its neighbour's %d:\n%q\n%q", got, want, wide, plain)
	}
	if strings.HasSuffix(strings.TrimRight(wide, " "), "…") {
		t.Errorf("the wide branch's row lost its age to the cut: %q", wide)
	}
}

// GitHub is read behind the board, so the reading drawn may be old, and
// before the first there is none: a stale reading says its age, and none yet
// is not yet read, never no pull requests.
func TestAStalePullRequestReadingIsDrawnWithItsAge(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		at            time.Time
		badge, absent string
	}{
		{"stale", ago(12 * time.Minute), "github 12m old", "none, as of 12m ago"},
		{"not yet read", time.Time{}, "github not yet read", "not yet read"},
	} {
		board := fixture()
		board.SetSource(domain.SourceState{Name: domain.SourceGitHub, RefreshedAt: c.at})
		m := New(stubSource{}, onRepos,
			WithBoard(board),
			WithClock(func() time.Time { return now }),
			WithSize(100, 32),
		)
		got := frame(m)
		if !strings.Contains(got, c.badge) {
			t.Errorf("%s: the header did not say %q:\n%s", c.name, c.badge, got)
		}
		if !strings.Contains(got, c.absent) {
			t.Errorf("%s: a branch with no pull request did not say %q:\n%s", c.name, c.absent, got)
		}
	}
}
