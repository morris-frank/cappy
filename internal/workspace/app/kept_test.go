package app_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workspace/app"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// heldPRs answers only once released, counting how often it was asked.
type heldPRs struct {
	release chan struct{}
	byRepo  map[string][]domain.PullRequest

	mu    sync.Mutex
	asked int
}

func (h *heldPRs) PullRequests(context.Context, []domain.Remote) (map[string][]domain.PullRequest, error) {
	h.mu.Lock()
	h.asked++
	h.mu.Unlock()
	<-h.release
	return h.byRepo, nil
}

func (h *heldPRs) times() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.asked
}

func keptWorkspace(t *testing.T) (string, fakeReader) {
	t.Helper()
	base := workspace(t, "o/repo")
	path := filepath.Join(base, "o", "repo")
	return base, fakeReader{repos: map[string]domain.Repo{path: {
		Remote:   &domain.Remote{Owner: "o", Name: "repo"},
		Branches: []domain.Branch{{Name: "topic", Worktree: &domain.Worktree{Path: path}}},
	}}}
}

// A board read waited on GitHub for every tab it drew. It answers now with
// the reading held, and before the first one with none taken, never with
// none found; the refresh it started lands behind it and is announced.
func TestCollect_ReturnsBeforeThePullRequestSourceAnswers(t *testing.T) {
	base, reader := keptWorkspace(t)
	source := &heldPRs{release: make(chan struct{}), byRepo: map[string][]domain.PullRequest{
		"o/repo": {{Number: 7, HeadRef: "topic", State: domain.PROpen}},
	}}
	landed := make(chan struct{}, 1)
	kept := app.KeepPullRequests(source, func() { landed <- struct{}{} })
	collector := app.NewCollector(reader, fakeCounter{}, app.WithPullRequests(kept))

	done := make(chan domain.Board, 1)
	go func() {
		board, err := collector.Collect(context.Background(), base)
		if err != nil {
			t.Errorf("Collect: %v", err)
		}
		done <- board
	}()
	var board domain.Board
	select {
	case board = <-done:
	case <-time.After(5 * time.Second):
		close(source.release)
		t.Fatal("Collect waited on the pull-request source")
	}
	if state := sourceState(t, board, domain.SourceGitHub); !state.RefreshedAt.IsZero() || state.Err != nil || state.Skipped {
		t.Errorf("GitHub before its first reading = %+v, want not yet read", state)
	}
	if pr := board.Repos[0].Branches[0].PR; pr != nil {
		t.Errorf("PR = %+v before any reading", pr)
	}

	close(source.release)
	select {
	case <-landed:
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh never announced itself")
	}
	board, err := collector.Collect(context.Background(), base)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if state := sourceState(t, board, domain.SourceGitHub); state.RefreshedAt.IsZero() {
		t.Errorf("GitHub after its reading = %+v, want its age", state)
	}
	if pr := board.Repos[0].Branches[0].PR; pr == nil || pr.Number != 7 {
		t.Errorf("PR = %+v, want #7", pr)
	}
}

// One refresh at a time, and none until the reading held is a minute old.
func TestKeptPullRequests_RefreshesOnceAMinuteAtMost(t *testing.T) {
	source := &heldPRs{release: make(chan struct{})}
	landed := make(chan struct{}, 4)
	kept := app.KeepPullRequests(source, func() { landed <- struct{}{} })
	now := time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	app.SetClock(kept, func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	remotes := []domain.Remote{{Owner: "o", Name: "repo"}}

	for range 5 {
		kept.Reading(context.Background(), remotes)
	}
	close(source.release)
	<-landed
	if got := source.times(); got != 1 {
		t.Fatalf("asked %d times while one refresh ran, want 1", got)
	}
	if kept.Reading(context.Background(), remotes); source.times() != 1 {
		t.Errorf("a fresh reading was refreshed")
	}

	mu.Lock()
	now = now.Add(app.PullRequestRefreshAfter + time.Second)
	mu.Unlock()
	kept.Reading(context.Background(), remotes)
	<-landed
	if got := source.times(); got != 2 {
		t.Errorf("asked %d times, want a stale reading refreshed once", got)
	}

	kept.Reading(context.Background(), append(remotes, domain.Remote{Owner: "o", Name: "new"}))
	<-landed
	if got := source.times(); got != 3 {
		t.Errorf("asked %d times, want a remote the reading never asked about to refresh it", got)
	}
}

// recordingPRs answers each remote it is asked about with one pull request
// numbered by how many reads there have been, recording what each read asked.
type recordingPRs struct {
	mu    sync.Mutex
	asked [][]domain.Remote
}

func (r *recordingPRs) PullRequests(_ context.Context, remotes []domain.Remote) (map[string][]domain.PullRequest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, remotes)
	out := map[string][]domain.PullRequest{}
	for _, remote := range remotes {
		out[remote.Owner+"/"+remote.Name] = []domain.PullRequest{{Number: len(r.asked)}}
	}
	return out, nil
}

func (r *recordingPRs) reads() [][]domain.Remote {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]domain.Remote(nil), r.asked...)
}

// A webhook delivery reads exactly its one repository again, patched into
// the reading held without making the whole reading look younger; a
// repository no reading asked about marks nothing.
func TestKeptPullRequests_MarkStaleReadsExactlyThatRepository(t *testing.T) {
	source := &recordingPRs{}
	landed := make(chan struct{}, 4)
	kept := app.KeepPullRequests(source, func() { landed <- struct{}{} })
	remotes := []domain.Remote{{Owner: "o", Name: "a"}, {Owner: "o", Name: "b"}}

	if kept.MarkStale(context.Background(), "o/a") {
		t.Error("a repository was marked stale before any reading asked about it")
	}
	kept.Reading(context.Background(), remotes)
	<-landed
	before := kept.Reading(context.Background(), remotes)

	if kept.MarkStale(context.Background(), "o/elsewhere") {
		t.Error("a repository the board does not hold was marked stale")
	}
	if !kept.MarkStale(context.Background(), "O/A") {
		t.Fatal("MarkStale refused a repository the reading holds")
	}
	<-landed

	reads := source.reads()
	if len(reads) != 2 || len(reads[1]) != 1 || reads[1][0] != remotes[0] {
		t.Fatalf("reads = %v, want the whole reading and then o/a alone", reads)
	}
	after := kept.Reading(context.Background(), remotes)
	if got := after.ByRepo["o/a"]; len(got) != 1 || got[0].Number != 2 {
		t.Errorf("o/a = %+v, want the second read's", got)
	}
	if got := after.ByRepo["o/b"]; len(got) != 1 || got[0].Number != 1 {
		t.Errorf("o/b = %+v, want the first read's, untouched", got)
	}
	if !after.At.Equal(before.At) {
		t.Errorf("At moved from %v to %v: one repository read again is not a whole reading", before.At, after.At)
	}
}

// steppedPRs says on asking each time it is asked, and answers none found
// once released, one release per read.
type steppedPRs struct {
	asking  chan struct{}
	release chan struct{}
}

func (s *steppedPRs) PullRequests(context.Context, []domain.Remote) (map[string][]domain.PullRequest, error) {
	s.asking <- struct{}{}
	<-s.release
	return nil, nil
}

// A repository marked stale while a whole reading is out is read again by
// the same refresh once that one lands, each landing announced.
func TestKeptPullRequests_ReadsARepositoryMarkedWhileARefreshRuns(t *testing.T) {
	source := &steppedPRs{asking: make(chan struct{}), release: make(chan struct{})}
	landed := make(chan struct{}, 4)
	kept := app.KeepPullRequests(source, func() { landed <- struct{}{} })
	remotes := []domain.Remote{{Owner: "o", Name: "a"}}
	step := func(ch chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal(what)
		}
	}
	read := func(what string) {
		t.Helper()
		step(source.asking, what)
		source.release <- struct{}{}
		step(landed, what+" never landed")
	}

	kept.Reading(context.Background(), remotes)
	read("the first reading was never asked")

	kept.Reading(context.Background(), append(remotes, domain.Remote{Owner: "o", Name: "b"}))
	step(source.asking, "a reading missing a remote was never refreshed")
	if !kept.MarkStale(context.Background(), "o/a") {
		t.Fatal("MarkStale refused a repository the reading holds")
	}
	source.release <- struct{}{}
	step(landed, "the whole reading never landed")
	read("o/a, marked while the whole reading ran, was never read again")
}

// stamps answers each path's stamp as set, counting nothing.
type stamps struct {
	mu      sync.Mutex
	by      map[string]string
	settled bool
	err     error
}

func (s *stamps) Stamp(_ context.Context, path string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.by[path], s.settled, s.err
}

func (s *stamps) set(path, stamp string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.by[path] = stamp
}

// countingReader answers one repository with a worktree, counting its reads.
type countingReader struct {
	mu    sync.Mutex
	reads int
}

func (c *countingReader) Read(_ context.Context, path string) (domain.Repo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	return domain.Repo{Path: path, Branches: []domain.Branch{{Name: "main", Worktree: &domain.Worktree{Path: path}}}}, nil
}

func (c *countingReader) times() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

type countingCounter struct{ countingReader }

func (c *countingCounter) Count(ctx context.Context, path string) (int, error) {
	_, _ = c.Read(ctx, path)
	return 3, nil
}

// A board read went through go-git for every repository every time. An
// unchanged stamp now answers the reading held, a moved one reads again, and
// a stamp that is unsettled or failed keeps nothing.
func TestKeptRepos_ReadsARepositoryAgainOnlyWhenItsStampMoves(t *testing.T) {
	reader := &countingReader{}
	stamp := &stamps{by: map[string]string{"/r": "a"}, settled: true}
	kept := app.KeepRepos(reader, stamp)
	read := func() {
		t.Helper()
		if repo, err := kept.Read(context.Background(), "/r"); err != nil || repo.Path != "/r" {
			t.Fatalf("Read = %+v, %v", repo, err)
		}
	}

	read()
	read()
	if got := reader.times(); got != 1 {
		t.Fatalf("read %d times under one stamp, want 1", got)
	}
	stamp.set("/r", "b")
	read()
	if got := reader.times(); got != 2 {
		t.Fatalf("read %d times after the stamp moved, want 2", got)
	}

	stamp.settled = false
	stamp.set("/r", "c")
	read()
	read()
	if got := reader.times(); got != 4 {
		t.Fatalf("read %d times under an unsettled stamp, want every time (4)", got)
	}

	stamp.settled, stamp.err = true, errors.New("unreadable")
	read()
	read()
	if got := reader.times(); got != 6 {
		t.Errorf("read %d times with no stamp, want every time (6)", got)
	}
}

// The board writes counts, pull requests and merges into the rows it is
// handed; none of it may reach the reading held for the next board.
func TestKeptRepos_ABoardWritesNothingIntoTheReadingHeld(t *testing.T) {
	kept := app.KeepRepos(&countingReader{}, &stamps{by: map[string]string{"/r": "a"}, settled: true})
	first, _ := kept.Read(context.Background(), "/r")
	first.Branches[0].Worktree.Dirty, first.Branches[0].Worktree.DirtyKnown = 9, true
	first.Branches[0].Merged = true

	second, _ := kept.Read(context.Background(), "/r")
	if wt := second.Branches[0].Worktree; wt.DirtyKnown || wt.Dirty != 0 || second.Branches[0].Merged {
		t.Errorf("held reading = %+v, %+v: a board's writes reached it", second.Branches[0], *wt)
	}
}

// The activity histogram is counted back from the wall clock, so a reading
// is read again once RepoReadingLasts old, its stamp unmoved.
func TestKeptRepos_ReadsAgainOnceItsActivityIsStale(t *testing.T) {
	reader := &countingReader{}
	kept := app.KeepRepos(reader, &stamps{by: map[string]string{"/r": "a"}, settled: true})
	now := time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC)
	app.SetRepoClock(kept, func() time.Time { return now })

	_, _ = kept.Read(context.Background(), "/r")
	now = now.Add(app.RepoReadingLasts - time.Minute)
	_, _ = kept.Read(context.Background(), "/r")
	if got := reader.times(); got != 1 {
		t.Fatalf("read %d times within RepoReadingLasts, want 1", got)
	}
	now = now.Add(2 * time.Minute)
	_, _ = kept.Read(context.Background(), "/r")
	if got := reader.times(); got != 2 {
		t.Errorf("read %d times past RepoReadingLasts, want 2", got)
	}
}

// Counting a working tree was the board's slowest step; an unmoved stamp now
// answers the count held, at any age.
func TestKeptTrees_CountsATreeAgainOnlyWhenItsStampMoves(t *testing.T) {
	counter := &countingCounter{}
	stamp := &stamps{by: map[string]string{"/w": "a"}, settled: true}
	kept := app.KeepTrees(counter, stamp)

	for range 3 {
		if n, err := kept.Count(context.Background(), "/w"); n != 3 || err != nil {
			t.Fatalf("Count = %d, %v", n, err)
		}
	}
	if got := counter.times(); got != 1 {
		t.Fatalf("counted %d times under one stamp, want 1", got)
	}
	stamp.set("/w", "b")
	_, _ = kept.Count(context.Background(), "/w")
	if got := counter.times(); got != 2 {
		t.Errorf("counted %d times after the stamp moved, want 2", got)
	}
}
