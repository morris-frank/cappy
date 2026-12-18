package app

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/steptrace"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// PullRequestRefreshAfter is how old a kept pull-request reading may be
// before a board starts the next one behind it.
const PullRequestRefreshAfter = time.Minute

// PullRequestReading is what was last read of the pull requests on a set of
// remotes: the answer, when it was taken, and its failure. A zero At is no
// reading yet, which is not a reading of none.
type PullRequestReading struct {
	ByRepo map[string][]domain.PullRequest
	At     time.Time
	Err    error
}

// KeptPullRequests is a PullRequestSource's last answer, kept across boards.
// GitHub is a rate-limited network round trip and every other source a board
// reads is local, so a board that asked it in line waited on it for every
// tab; a board now draws the reading held at once, and one older than
// PullRequestRefreshAfter, or not covering a remote the board has since
// found, starts a refresh in the background, whose landing refreshed
// announces. MarkStale reads one repository again between those, as a
// webhook delivery asks.
//
// Refreshes are single-flight, one in flight at a time whichever started it,
// by the refreshing flag rather than x/sync's singleflight, whose callers
// wait on the answer where these never do: a repository marked stale while
// one runs is read by the same goroutine once it lands, so a whole reading
// that started before a delivery never overwrites the delivery's.
type KeptPullRequests struct {
	source    PullRequestSource
	refreshed func()
	now       func() time.Time

	mu    sync.Mutex
	last  PullRequestReading
	asked map[string]domain.Remote
	// stale is every repository marked since the last whole read began.
	stale      map[string]bool
	refreshing bool
}

// KeepPullRequests keeps source's readings, calling refreshed, which may be
// nil, each time a new one lands.
func KeepPullRequests(source PullRequestSource, refreshed func()) *KeptPullRequests {
	return &KeptPullRequests{source: source, refreshed: refreshed, now: time.Now}
}

// Reading answers at once with the reading held, starting the next behind it
// where that one is due. The refresh outlives ctx: the next board draws it.
func (k *KeptPullRequests) Reading(ctx context.Context, remotes []domain.Remote) PullRequestReading {
	k.mu.Lock()
	defer k.mu.Unlock()
	freshness := k.freshness(remotes)
	steptrace.Count(ctx, "pullRequests."+freshness)
	if freshness != "hit" {
		k.startRefresh(ctx, remotes, true)
	}
	return k.last
}

// MarkStale reads repo, "owner/name" in any case, again behind the reading
// held, its landing announced as a whole reading's is. A repository the last
// whole reading did not ask about is no board's, so marks nothing and answers
// false; and nothing is patched into a reading that failed or was never
// taken, which the next whole one replaces.
func (k *KeptPullRequests) MarkStale(ctx context.Context, repo string) bool {
	key := lower(repo)
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.asked[key]; !ok {
		return false
	}
	if k.stale == nil {
		k.stale = map[string]bool{}
	}
	k.stale[key] = true
	k.startRefresh(ctx, nil, false)
	return true
}

// freshness names the reading held for remotes, as a request counts it:
// "miss" before any, "stale" when it is old or does not cover them, else
// "hit". k.mu is held.
func (k *KeptPullRequests) freshness(remotes []domain.Remote) string {
	switch {
	case k.last.At.IsZero():
		return "miss"
	case k.now().Sub(k.last.At) > PullRequestRefreshAfter || !k.covers(remotes):
		return "stale"
	default:
		return "hit"
	}
}

func (k *KeptPullRequests) covers(remotes []domain.Remote) bool {
	for _, r := range remotes {
		if _, ok := k.asked[remoteKey(r)]; !ok {
			return false
		}
	}
	return true
}

// startRefresh starts one unless one is in flight, which reads anything
// marked stale meanwhile once it lands. k.mu is held.
func (k *KeptPullRequests) startRefresh(ctx context.Context, remotes []domain.Remote, whole bool) {
	if k.refreshing {
		return
	}
	k.refreshing = true
	go k.refresh(context.WithoutCancel(ctx), append([]domain.Remote(nil), remotes...), whole)
}

// refresh reads remotes whole, or the repositories marked stale, and then
// each marked while it ran, until none is left, announcing every landing.
func (k *KeptPullRequests) refresh(ctx context.Context, remotes []domain.Remote, whole bool) {
	for {
		k.read(ctx, remotes, whole)
		if k.refreshed != nil {
			k.refreshed()
		}
		if k.settled() {
			return
		}
		whole = false
	}
}

// settled ends the refresh in flight where nothing was marked stale while it
// ran, answering whether it did.
func (k *KeptPullRequests) settled() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.stale) > 0 {
		return false
	}
	k.refreshing = false
	return true
}

// read takes one round: what to ask under the lock — remotes whole, else the
// repositories marked stale — clearing the marks either covers, then the
// source outside it, then the answer kept whole or patched in under it.
func (k *KeptPullRequests) read(ctx context.Context, remotes []domain.Remote, whole bool) {
	k.mu.Lock()
	if !whole {
		remotes = k.staleRemotes()
	}
	k.stale = nil
	k.mu.Unlock()

	byRepo, err := k.source.PullRequests(ctx, remotes)

	k.mu.Lock()
	defer k.mu.Unlock()
	if whole {
		k.keep(remotes, byRepo, err)
	} else {
		k.patch(remotes, byRepo, err)
	}
}

// staleRemotes is each repository marked stale. k.mu is held.
func (k *KeptPullRequests) staleRemotes() []domain.Remote {
	remotes := make([]domain.Remote, 0, len(k.stale))
	for key := range k.stale {
		remotes = append(remotes, k.asked[key])
	}
	return remotes
}

// keep replaces the reading held, and what it asked about, with a whole
// one. k.mu is held.
func (k *KeptPullRequests) keep(remotes []domain.Remote, byRepo map[string][]domain.PullRequest, err error) {
	asked := make(map[string]domain.Remote, len(remotes))
	for _, r := range remotes {
		asked[remoteKey(r)] = r
	}
	k.last, k.asked = PullRequestReading{ByRepo: byRepo, At: k.now(), Err: err}, asked
}

// patch writes each of remotes' pull requests into the reading held, keeping
// its At: the whole reading is as old as it was. A failed read patches
// nothing, the next whole one being the safety net. k.mu is held.
func (k *KeptPullRequests) patch(remotes []domain.Remote, byRepo map[string][]domain.PullRequest, err error) {
	if err != nil || k.last.Err != nil || k.last.At.IsZero() {
		return
	}
	patched := make(map[string][]domain.PullRequest, len(k.last.ByRepo))
	maps.Copy(patched, k.last.ByRepo)
	for _, r := range remotes {
		key := remoteKey(r)
		delete(patched, key)
		for got, prs := range byRepo {
			if lower(got) == key {
				patched[key] = prs
			}
		}
	}
	k.last.ByRepo = patched
}

// Stamper says what a reading of the checkout at path reads, as it stands
// now: two equal stamps, each taken before its reading, mean nothing the
// reading reads was written between them. A stamp that is not settled holds
// a time too recent to tell one write from two, and nothing is kept under it.
type Stamper interface {
	Stamp(ctx context.Context, path string) (stamp string, settled bool, err error)
}

// RepoReadingLasts is how long a kept repository reading is drawn while its
// stamp holds. No write is involved: the activity histogram is counted back
// from the wall clock, so a quiet repository's buckets drift on their own.
const RepoReadingLasts = time.Hour

// forgetAfter is how long a kept reading of a path nobody asks about is
// held: a fence removed with its lane is never asked about again.
const forgetAfter = 24 * time.Hour

// KeptRepos is a RepoReader's last reading of each repository, read again
// only when its stamp moves — a commit, a ref moved, a worktree added or
// switched — so a board that changed nowhere reads no repository through
// go-git. The stamp is taken before the read, so a write landing during it
// is read again by the next board.
type KeptRepos struct {
	kept keptByPath[domain.Repo]
}

// KeepRepos keeps reader's readings under stamp's.
func KeepRepos(reader RepoReader, stamp Stamper) *KeptRepos {
	return &KeptRepos{kept: keptByPath[domain.Repo]{
		name: "repos", read: reader.Read, stamp: stamp, now: time.Now, lasts: RepoReadingLasts, clone: cloneRepo,
	}}
}

func (k *KeptRepos) Read(ctx context.Context, path string) (domain.Repo, error) {
	return k.kept.reading(ctx, path)
}

// KeptTrees is a TreeCounter's last count of each working tree, counted again
// only when its stamp moves: a file under it written, the index, or HEAD.
type KeptTrees struct {
	kept keptByPath[int]
}

// KeepTrees keeps counter's counts under stamp's.
func KeepTrees(counter TreeCounter, stamp Stamper) *KeptTrees {
	return &KeptTrees{kept: keptByPath[int]{
		name: "trees", read: counter.Count, stamp: stamp, now: time.Now, clone: func(n int) int { return n },
	}}
}

func (k *KeptTrees) Count(ctx context.Context, path string) (int, error) {
	return k.kept.reading(ctx, path)
}

// keptByPath holds one reading per path under the stamp taken before it. A
// failed read, a stamp that failed, and one not settled keep nothing.
type keptByPath[T any] struct {
	name  string // what a request's counts call it
	read  func(context.Context, string) (T, error)
	stamp Stamper
	now   func() time.Time
	lasts time.Duration // zero: as long as the stamp holds
	clone func(T) T

	mu   sync.Mutex
	held map[string]heldReading[T]
}

type heldReading[T any] struct {
	stamp string
	value T
	at    time.Time
	asked time.Time
}

func (k *keptByPath[T]) reading(ctx context.Context, path string) (T, error) {
	stamp, settled, stampErr := k.stamp.Stamp(ctx, path)
	now := k.now()
	if value, ok := k.hit(path, stamp, stampErr, now); ok {
		steptrace.Count(ctx, k.name+".hit")
		return value, nil
	}
	steptrace.Count(ctx, k.name+".miss")

	value, err := k.read(ctx, path)

	k.mu.Lock()
	defer k.mu.Unlock()
	if err != nil || stampErr != nil || !settled {
		delete(k.held, path)
		return value, err
	}
	k.keep(path, stamp, value, now)
	return value, nil
}

// hit answers a copy of path's reading held where stamp, taken without
// error, is still its stamp and it has not outlasted lasts, noting it asked.
func (k *keptByPath[T]) hit(path, stamp string, stampErr error, now time.Time) (T, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	held, ok := k.held[path]
	if !ok || stampErr != nil || held.stamp != stamp || (k.lasts != 0 && now.Sub(held.at) >= k.lasts) {
		var zero T
		return zero, false
	}
	held.asked = now
	k.held[path] = held
	return k.clone(held.value), true
}

// keep holds a copy of value as path's reading under stamp, forgetting each
// reading nobody asked about for forgetAfter. k.mu is held.
func (k *keptByPath[T]) keep(path, stamp string, value T, now time.Time) {
	if k.held == nil {
		k.held = map[string]heldReading[T]{}
	}
	for other, h := range k.held {
		if now.Sub(h.asked) > forgetAfter {
			delete(k.held, other)
		}
	}
	k.held[path] = heldReading[T]{stamp: stamp, value: k.clone(value), at: now, asked: now}
}

// cloneRepo copies what a board writes into a repository after reading it —
// its branches' fields and each worktree's count — so the board drawn never
// writes into the reading held.
func cloneRepo(repo domain.Repo) domain.Repo {
	repo.Branches = append([]domain.Branch(nil), repo.Branches...)
	for i := range repo.Branches {
		if wt := repo.Branches[i].Worktree; wt != nil {
			copied := *wt
			repo.Branches[i].Worktree = &copied
		}
	}
	return repo
}
