package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/workspace/app"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// fakeReader returns a prepared repository per path.
type fakeReader struct {
	repos map[string]domain.Repo
	err   error
}

func (f fakeReader) Read(_ context.Context, path string) (domain.Repo, error) {
	if f.err != nil {
		return domain.Repo{}, f.err
	}
	return f.repos[path], nil
}

type fakeCounter struct {
	counts map[string]int
	err    error
}

func (f fakeCounter) Count(_ context.Context, path string) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	return f.counts[path], nil
}

type fakePRs struct {
	byRepo  map[string][]domain.PullRequest
	err     error
	asked   []domain.Remote
	callLog *int
}

func (f *fakePRs) PullRequests(_ context.Context, remotes []domain.Remote) (map[string][]domain.PullRequest, error) {
	f.asked = remotes
	if f.callLog != nil {
		*f.callLog++
	}
	return f.byRepo, f.err
}

// Reading answers in line: these tests are of what Collect does with a
// reading, and KeptPullRequests' are of when one is taken.
func (f *fakePRs) Reading(ctx context.Context, remotes []domain.Remote) app.PullRequestReading {
	byRepo, err := f.PullRequests(ctx, remotes)
	return app.PullRequestReading{ByRepo: byRepo, At: time.Now(), Err: err}
}

type fakeAgents struct {
	byRoot map[string][]domain.AgentSession
	err    error
}

func (f fakeAgents) Sessions(_ context.Context, _ []string) (map[string][]domain.AgentSession, error) {
	return f.byRoot, f.err
}

// workspace lays out <root>/<slug>/.git for each slug so discovery finds the
// repositories the fakes then answer for.
func workspace(t *testing.T, repos ...string) string {
	t.Helper()
	base := t.TempDir()
	for _, slug := range repos {
		dir := filepath.Join(base, filepath.FromSlash(slug), ".git")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
	}
	return base
}

func sourceState(t *testing.T, board domain.Board, name domain.SourceName) domain.SourceState {
	t.Helper()
	for _, s := range board.Sources {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("board carries no state for source %q", name)
	return domain.SourceState{}
}

func TestCollect_JoinsAllThreeSources(t *testing.T) {
	base := workspace(t, "ada-example/mario")
	path := filepath.Join(base, "ada-example", "mario")
	worktree := filepath.Join(path, ".claude", "worktrees", "topic")

	reader := fakeReader{repos: map[string]domain.Repo{path: {
		Remote:        &domain.Remote{Owner: "ada-example", Name: "mario"},
		DefaultBranch: "main",
		Branches: []domain.Branch{
			{Name: "main", IsDefault: true, Worktree: &domain.Worktree{Path: path, Main: true}},
			{Name: "topic", Worktree: &domain.Worktree{Path: worktree}},
		},
	}}}

	board, err := app.NewCollector(reader,
		fakeCounter{counts: map[string]int{worktree: 4}},
		app.WithPullRequests(&fakePRs{byRepo: map[string][]domain.PullRequest{
			"ada-example/mario": {{Number: 12, HeadRef: "topic", State: domain.PROpen}},
		}}),
		app.WithAgents(fakeAgents{byRoot: map[string][]domain.AgentSession{
			worktree: {{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode}, LastWrite: time.Now()}},
		}}),
	).Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if len(board.Repos) != 1 {
		t.Fatalf("got %d repos, want 1", len(board.Repos))
	}
	repo := board.Repos[0]
	if repo.Slug() != "ada-example/mario" {
		t.Errorf("Slug() = %q", repo.Slug())
	}

	// topic carries all three sources' facts, so it must sort above main.
	topic := repo.Branches[0]
	if topic.Name != "topic" {
		t.Fatalf("first branch = %q, want topic (it is the live one)", topic.Name)
	}
	if topic.Worktree.Dirty != 4 || !topic.Worktree.DirtyKnown {
		t.Errorf("Dirty = %d known=%v, want 4 known", topic.Worktree.Dirty, topic.Worktree.DirtyKnown)
	}
	if topic.PR == nil || topic.PR.Number != 12 {
		t.Errorf("PR = %+v, want #12", topic.PR)
	}
	if len(topic.Agents) != 1 {
		t.Errorf("Agents = %+v, want one session", topic.Agents)
	}
}

// The board must still be a board when GitHub is down. An operator opening a
// dashboard because something is wrong is the last person to show nothing to.
func TestCollect_GitHubFailureKeepsTheRestOfTheBoard(t *testing.T) {
	base := workspace(t, "o/repo")
	path := filepath.Join(base, "o", "repo")

	reader := fakeReader{repos: map[string]domain.Repo{path: {
		Remote:   &domain.Remote{Owner: "o", Name: "repo"},
		Branches: []domain.Branch{{Name: "main", Worktree: &domain.Worktree{Path: path}}},
	}}}

	board, err := app.NewCollector(reader, fakeCounter{counts: map[string]int{path: 2}},
		app.WithPullRequests(&fakePRs{err: errors.New("gh: not logged in")}),
	).Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if len(board.Repos) != 1 {
		t.Fatalf("got %d repos, want the board anyway", len(board.Repos))
	}
	if board.Repos[0].Branches[0].Worktree.Dirty != 2 {
		t.Error("local facts were lost along with the GitHub ones")
	}
	if state := sourceState(t, board, domain.SourceGitHub); state.Err == nil {
		t.Error("github source state carries no error; the board would claim these branches have no pull requests")
	}
}

// A source that was never consulted is not a source that answered "nothing".
func TestCollect_AbsentSourcesAreRecordedAsSkipped(t *testing.T) {
	base := workspace(t, "o/repo")
	path := filepath.Join(base, "o", "repo")
	reader := fakeReader{repos: map[string]domain.Repo{path: {
		Branches: []domain.Branch{{Name: "main"}},
	}}}

	board, err := app.NewCollector(reader, fakeCounter{}).
		Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	for _, name := range []domain.SourceName{domain.SourceGitHub, domain.SourceAgents} {
		if state := sourceState(t, board, name); !state.Skipped {
			t.Errorf("%s state = %+v, want skipped", name, state)
		}
	}
}

// No git binary means no measurement at all, and every working tree on the
// board would otherwise be drawn clean.
func TestCollect_EveryTreeFailingIsASourceFailure(t *testing.T) {
	base := workspace(t, "o/repo")
	path := filepath.Join(base, "o", "repo")
	reader := fakeReader{repos: map[string]domain.Repo{path: {
		Branches: []domain.Branch{{Name: "main", Worktree: &domain.Worktree{Path: path}}},
	}}}

	board, err := app.NewCollector(reader, fakeCounter{err: errors.New("git: not found")}).
		Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if state := sourceState(t, board, domain.SourceGit); state.Err == nil {
		t.Error("git source state carries no error when no tree could be measured")
	}
	if wt := board.Repos[0].Branches[0].Worktree; wt.DirtyKnown {
		t.Error("an unmeasured tree was marked as measured")
	}
}

// A squash merge rewrites the branch's commits, so local containment cannot
// see the work landed. The merged pull request is the only evidence there is.
func TestCollect_MergedPullRequestMarksASquashedBranch(t *testing.T) {
	base := workspace(t, "o/repo")
	path := filepath.Join(base, "o", "repo")

	reader := fakeReader{repos: map[string]domain.Repo{path: {
		Remote:   &domain.Remote{Owner: "o", Name: "repo"},
		Branches: []domain.Branch{{Name: "squashed", Merged: false}},
	}}}

	board, err := app.NewCollector(reader, fakeCounter{},
		app.WithPullRequests(&fakePRs{byRepo: map[string][]domain.PullRequest{
			"o/repo": {{Number: 5, HeadRef: "squashed", State: domain.PRMerged}},
		}}),
	).Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if !board.Repos[0].Branches[0].Merged {
		t.Error("Merged = false; a squash-merged branch is a leftover the board must offer to prune")
	}
}

// The same branch name reused after its pull request merged is live work, not
// a leftover. Local commits the remote has not seen are the evidence.
func TestCollect_ReusedBranchIsNotReportedMerged(t *testing.T) {
	base := workspace(t, "o/repo")
	path := filepath.Join(base, "o", "repo")

	reader := fakeReader{repos: map[string]domain.Repo{path: {
		Remote: &domain.Remote{Owner: "o", Name: "repo"},
		Branches: []domain.Branch{
			{Name: "reused", Upstream: &domain.Upstream{Ahead: 3}},
		},
	}}}

	board, err := app.NewCollector(reader, fakeCounter{},
		app.WithPullRequests(&fakePRs{byRepo: map[string][]domain.PullRequest{
			"o/repo": {{Number: 5, HeadRef: "reused", State: domain.PRMerged}},
		}}),
	).Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if board.Repos[0].Branches[0].Merged {
		t.Error("Merged = true for a branch with unpushed commits; that work would be offered up for pruning")
	}
}

// A branch reopened after a merge has two pull requests. The open one is the
// one the operator is being asked about.
func TestCollect_OpenPullRequestWinsOverASettledOne(t *testing.T) {
	base := workspace(t, "o/repo")
	path := filepath.Join(base, "o", "repo")
	old := time.Now().Add(-72 * time.Hour)

	reader := fakeReader{repos: map[string]domain.Repo{path: {
		Remote:   &domain.Remote{Owner: "o", Name: "repo"},
		Branches: []domain.Branch{{Name: "topic"}},
	}}}

	board, err := app.NewCollector(reader, fakeCounter{},
		app.WithPullRequests(&fakePRs{byRepo: map[string][]domain.PullRequest{
			"o/repo": {
				{Number: 9, HeadRef: "topic", State: domain.PRClosed, UpdatedAt: time.Now()},
				{Number: 4, HeadRef: "topic", State: domain.PROpen, UpdatedAt: old},
			},
		}}),
	).Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if pr := board.Repos[0].Branches[0].PR; pr == nil || pr.Number != 4 {
		t.Errorf("PR = %+v, want the open #4", pr)
	}
}

// Forty repositories must be one question, not forty.
func TestCollect_AsksGitHubOnceForTheWholeWorkspace(t *testing.T) {
	base := workspace(t, "o/one", "o/two", "o/three")
	calls := 0
	prs := &fakePRs{byRepo: map[string][]domain.PullRequest{}, callLog: &calls}

	reader := fakeReader{repos: map[string]domain.Repo{}}
	for _, name := range []string{"one", "two", "three"} {
		path := filepath.Join(base, "o", name)
		reader.repos[path] = domain.Repo{Remote: &domain.Remote{Owner: "o", Name: name}}
	}

	if _, err := app.NewCollector(reader, fakeCounter{}, app.WithPullRequests(prs)).
		Collect(context.Background(), base); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if calls != 1 {
		t.Errorf("asked GitHub %d times, want 1", calls)
	}
	if len(prs.asked) != 3 {
		t.Errorf("asked about %d remotes, want 3", len(prs.asked))
	}
}

// One awkward repository must not hide the rest of the workspace.
func TestCollect_UnreadableRepositoryKeepsItsRow(t *testing.T) {
	base := workspace(t, "o/broken")

	board, err := app.NewCollector(fakeReader{err: errors.New("not a repository")}, fakeCounter{}).
		Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if len(board.Repos) != 1 {
		t.Fatalf("got %d repos, want the unreadable one to keep its row", len(board.Repos))
	}
	if board.Repos[0].Err == nil {
		t.Error("Repo.Err = nil for a repository that could not be read")
	}
	if board.Repos[0].Slug() != "o/broken" {
		t.Errorf("Slug() = %q, want o/broken; the row must still name itself", board.Repos[0].Slug())
	}
}

// Ctrl-C halfway through a large workspace is the operator leaving, not a
// repository being awkward.
func TestCollect_CancellationIsAnError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := app.NewCollector(fakeReader{}, fakeCounter{}).
		Collect(ctx, workspace(t, "o/repo")); err == nil {
		t.Error("Collect() = nil error on a cancelled context")
	}
}

// Two sibling directories under an owner can be the same repository — a main
// checkout and a `git worktree add` sibling rather than a nested one — and
// each carries the shared repository's full branch list. Reading both would
// draw the board the same branches twice; the collector must dedupe them to
// the one entry that identifies the main checkout.
func TestCollect_SiblingWorktreesCollapseToOneRepo(t *testing.T) {
	base := t.TempDir()
	mainPath := filepath.Join(base, "o", "repo")
	sidePath := filepath.Join(base, "o", "repo-side")

	mainGit := filepath.Join(mainPath, ".git")
	private := filepath.Join(mainGit, "worktrees", "side")
	if err := os.MkdirAll(private, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(private, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatalf("WriteFile commondir: %v", err)
	}
	if err := os.MkdirAll(sidePath, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sidePath, ".git"), []byte("gitdir: "+private+"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile .git: %v", err)
	}

	reader := fakeReader{repos: map[string]domain.Repo{
		mainPath: {Branches: []domain.Branch{{Name: "main"}, {Name: "side"}}},
	}}

	board, err := app.NewCollector(reader, fakeCounter{}).Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(board.Repos) != 1 {
		t.Fatalf("got %d repos, want 1 — sibling worktrees of the same repository must collapse to one row", len(board.Repos))
	}
	if len(board.Repos[0].Branches) != 2 {
		t.Errorf("got %d branches, want 2 (one repo read once, not once per worktree)", len(board.Repos[0].Branches))
	}
}

func TestCollect_EmptyRootIsNotAnError(t *testing.T) {
	board, err := app.NewCollector(fakeReader{}, fakeCounter{}).
		Collect(context.Background(), filepath.Join(t.TempDir(), "not-checked-out"))
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(board.Repos) != 0 {
		t.Errorf("got %d repos, want none", len(board.Repos))
	}
}

// The board's rows used to cover this checkout and not the repository: a pull
// request whose head ref nothing local mirrors was fetched in the same batch
// and dropped. A colleague's work, and the operator's own opened from another
// machine, are exactly that shape.
func TestCollect_APullRequestWithNoLocalBranchBecomesARepositoryRow(t *testing.T) {
	base := workspace(t, "o/repo")
	path := filepath.Join(base, "o", "repo")

	reader := fakeReader{repos: map[string]domain.Repo{path: {
		Remote:   &domain.Remote{Owner: "o", Name: "repo"},
		Branches: []domain.Branch{{Name: "mine"}},
	}}}

	board, err := app.NewCollector(reader, fakeCounter{},
		app.WithPullRequests(&fakePRs{byRepo: map[string][]domain.PullRequest{
			"o/repo": {
				{Number: 1, HeadRef: "mine", State: domain.PROpen, UpdatedAt: time.Now()},
				{
					Number: 2, HeadRef: "theirs", State: domain.PROpen, Author: "ada",
					ReviewRequested: true, UpdatedAt: time.Now(),
				},
				{Number: 3, HeadRef: "landed", State: domain.PRMerged, UpdatedAt: time.Now()},
			},
		}}),
	).Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	repo := board.Repos[0]
	if len(repo.PullRequests) != 1 || repo.PullRequests[0].Number != 2 {
		t.Fatalf("PullRequests = %+v, want only the open #2 nothing local mirrors", repo.PullRequests)
	}
	if pr := repo.Branches[0].PR; pr == nil || pr.Number != 1 {
		t.Errorf("the branch's own pull request = %+v, want #1 still attached", pr)
	}
	if band := repo.PullRequests[0].Band(); band != domain.BandAct {
		t.Errorf("Band = %v for a review requested of the operator, want act", band)
	}
}

// A source that was not consulted is not a source that found nothing: with gh
// unavailable the repository must carry no remote rows at all, so the board
// draws an unknown rather than an empty remote.
func TestCollect_AFailedGitHubSourceLeavesNoRemotePullRequests(t *testing.T) {
	base := workspace(t, "o/repo")
	path := filepath.Join(base, "o", "repo")

	reader := fakeReader{repos: map[string]domain.Repo{path: {
		Remote:   &domain.Remote{Owner: "o", Name: "repo"},
		Branches: []domain.Branch{{Name: "mine"}},
	}}}

	board, err := app.NewCollector(reader, fakeCounter{},
		app.WithPullRequests(&fakePRs{err: errors.New("gh: not logged in")}),
	).Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if prs := board.Repos[0].PullRequests; len(prs) != 0 {
		t.Errorf("PullRequests = %+v with GitHub unavailable, want none", prs)
	}
	if state := sourceState(t, board, domain.SourceGitHub); state.Err == nil {
		t.Error("the GitHub source state carries no error, so an empty remote reads as a consulted one")
	}
}

// barrier answers only once all three sources are being asked at once, and
// fails each that waited a second for the others.
type barrier struct {
	all    chan struct{}
	arrive func()
}

func newBarrier(n int) barrier {
	var arrived sync.WaitGroup
	arrived.Add(n)
	b := barrier{all: make(chan struct{})}
	b.arrive = arrived.Done
	go func() { arrived.Wait(); close(b.all) }()
	return b
}

func (b barrier) meet() error {
	b.arrive()
	select {
	case <-b.all:
		return nil
	case <-time.After(time.Second):
		return errors.New("asked alone")
	}
}

func (b barrier) Count(context.Context, string) (int, error) { return 1, b.meet() }

func (b barrier) PullRequests(context.Context, []domain.Remote) (map[string][]domain.PullRequest, error) {
	return nil, b.meet()
}

func (b barrier) Reading(ctx context.Context, remotes []domain.Remote) app.PullRequestReading {
	byRepo, err := b.PullRequests(ctx, remotes)
	return app.PullRequestReading{ByRepo: byRepo, At: time.Now(), Err: err}
}

func (b barrier) Sessions(context.Context, []string) (map[string][]domain.AgentSession, error) {
	return nil, b.meet()
}

// The worker's board read cost the git count, GitHub and the agent sessions
// added together; they touch different fields, so they are asked at once.
func TestCollect_AsksItsSourcesAtOnce(t *testing.T) {
	base := workspace(t, "ada-example/mario")
	path := filepath.Join(base, "ada-example", "mario")
	reader := fakeReader{repos: map[string]domain.Repo{path: {
		Remote:   &domain.Remote{Owner: "ada-example", Name: "mario"},
		Branches: []domain.Branch{{Name: "main", Worktree: &domain.Worktree{Path: path, Main: true}}},
	}}}
	b := newBarrier(3)
	board, err := app.NewCollector(reader, b, app.WithPullRequests(b), app.WithAgents(b)).Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	for _, s := range board.Sources {
		if s.Err != nil {
			t.Errorf("%s was %v: the sources were asked one after another", s.Name, s.Err)
		}
	}
}

// countedTrees counts how often a tree was measured.
type countedTrees struct{ calls *int }

func (c countedTrees) Count(context.Context, string) (int, error) {
	*c.calls++
	return 0, nil
}

// Sessions reads every worktree's agent sessions and measures no tree and asks
// GitHub nothing: it is the poll that must not cost a board.
func TestSessions_ReadsTheAgentsAloneAcrossTheWorktrees(t *testing.T) {
	base := workspace(t, "ada-example/mario")
	path := filepath.Join(base, "ada-example", "mario")
	worktree := filepath.Join(path, ".claude", "worktrees", "topic")
	reader := fakeReader{repos: map[string]domain.Repo{path: {
		Remote: &domain.Remote{Owner: "ada-example", Name: "mario"},
		Branches: []domain.Branch{
			{Name: "main", IsDefault: true, Worktree: &domain.Worktree{Path: path, Main: true}},
			{Name: "topic", Worktree: &domain.Worktree{Path: worktree}},
		},
	}}}
	var counted, asked int
	sessions, err := app.NewCollector(reader, countedTrees{calls: &counted},
		app.WithPullRequests(&fakePRs{callLog: &asked}),
		app.WithAgents(fakeAgents{byRoot: map[string][]domain.AgentSession{
			worktree: {{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "s"}}},
		}}),
	).Sessions(context.Background(), base)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	if len(sessions) != 1 || sessions[0].SessionID != "s" {
		t.Errorf("sessions = %+v, want the topic worktree's one", sessions)
	}
	if counted != 0 || asked != 0 {
		t.Errorf("measured %d trees and asked GitHub %d times, want neither", counted, asked)
	}

	if _, err := app.NewCollector(reader, countedTrees{calls: &counted},
		app.WithAgents(fakeAgents{err: errors.New("registry unreadable")}),
	).Sessions(context.Background(), base); err == nil {
		t.Error("a failed session source answered no error, as if it had found nothing")
	}
}
