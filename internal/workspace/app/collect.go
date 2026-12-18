// Package app holds workspace's use case: walk the workspace root for git
// repositories, ask each source what it knows about them, and assemble a
// board. There is one workspace and it enumerates no members — configuration
// declares a root and which sources are enabled in it, and everything else is
// observed. Like internal/workspace as a whole this is read-only, so there is
// no writer port here, only readers.
package app

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/gitdir"
	"github.com/morris-frank/cappy/internal/platform/steptrace"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The ports the board is assembled from. Each is declared here, beside its
// consumer, and each corresponds to one independently-refreshable source: the
// local git walk, the working-tree measurement that goes with it, GitHub, and
// the local agent transcripts.
type (
	// RepoReader reports one repository's branches, worktrees and recent
	// commit activity. It reports no working-tree dirtiness; see TreeCounter.
	RepoReader interface {
		Read(ctx context.Context, path string) (domain.Repo, error)
	}

	// TreeCounter reports how many paths in a working tree differ from HEAD.
	TreeCounter interface {
		Count(ctx context.Context, path string) (int, error)
	}

	// PullRequestSource reports the pull requests on a set of remotes, keyed
	// by "owner/name" folded to lower case.
	PullRequestSource interface {
		PullRequests(ctx context.Context, remotes []domain.Remote) (map[string][]domain.PullRequest, error)
	}

	// PullRequestReader answers at once with what it last read of the pull
	// requests on a set of remotes, never waiting on the source behind it;
	// KeptPullRequests is the one a board reads.
	PullRequestReader interface {
		Reading(ctx context.Context, remotes []domain.Remote) PullRequestReading
	}

	// AgentSource reports recent local coding-agent sessions, keyed by the
	// root each belongs to.
	AgentSource interface {
		Sessions(ctx context.Context, roots []string) (map[string][]domain.AgentSession, error)
	}
)

// Collector assembles a Board from the sources it was given.
//
// Any source may be nil, and a nil source is recorded on the board as skipped
// rather than quietly producing nothing. That distinction is the whole reason
// Board carries SourceState: a branch with no pull request and a branch cappy
// never asked about look identical on a row, and only the board footer can
// tell them apart.
type Collector struct {
	repos  RepoReader
	trees  TreeCounter
	prs    PullRequestReader
	agents AgentSource

	// workers bounds how many repositories are read at once. The work is a
	// mix of syscalls and object decoding, so it scales with cores but is
	// capped: a workspace refresh must not starve whatever the operator is
	// actually running.
	workers int
}

// CollectorOption configures a Collector.
type CollectorOption func(*Collector)

// WithPullRequests attaches a GitHub reading.
func WithPullRequests(source PullRequestReader) CollectorOption {
	return func(c *Collector) { c.prs = source }
}

// WithAgents attaches a local coding-agent source.
func WithAgents(source AgentSource) CollectorOption {
	return func(c *Collector) { c.agents = source }
}

// NewCollector builds a Collector over the two local sources, which are the
// only ones without which there is no board at all.
func NewCollector(repos RepoReader, trees TreeCounter, opts ...CollectorOption) *Collector {
	c := &Collector{repos: repos, trees: trees, workers: min(runtime.NumCPU(), 8)}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Collect walks the workspace root and assembles the board.
//
// Only cancellation and an unreadable directory fail the call. Every other
// failure is recorded and the board is returned anyway: an operator looking at
// a dashboard because something is wrong is the last person who should be
// shown nothing because something is wrong.
func (c *Collector) Collect(ctx context.Context, root string) (domain.Board, error) {
	if err := ctx.Err(); err != nil {
		return domain.Board{}, err
	}

	endDiscover := steptrace.Step(ctx, "discover")
	found, err := discover(root)
	if err != nil {
		endDiscover()
		return domain.Board{}, err
	}
	found = dedupeWorktrees(found)
	endDiscover()

	endRead := steptrace.Step(ctx, "readRepos")
	board := domain.Board{Repos: c.readRepos(ctx, found)}
	endRead()
	if err := ctx.Err(); err != nil {
		return domain.Board{}, err
	}

	// The three sources write disjoint fields of the rows — a worktree's
	// count, a branch's pull request, a branch's sessions — so they are asked
	// at once, and the board costs the slowest of them rather than their sum;
	// GitHub answers with the reading it holds, so it is never the slowest.
	var git, prs, agents domain.SourceState
	var wg sync.WaitGroup
	wg.Go(func() {
		defer steptrace.Step(ctx, "countTrees")()
		git = domain.SourceState{Name: domain.SourceGit, RefreshedAt: time.Now(), Err: c.countTrees(ctx, board.Repos)}
	})
	wg.Go(func() {
		defer steptrace.Step(ctx, "pullRequests")()
		prs = c.attachPullRequests(ctx, board.Repos)
	})
	wg.Go(func() {
		defer steptrace.Step(ctx, "agents")()
		agents = c.attachAgents(ctx, board.Repos)
	})
	wg.Wait()
	board.Sources = append(board.Sources, git, prs, agents)

	board.Sort(time.Now(), domain.DefaultPolicy())
	return board, nil
}

// Sessions is the agent sessions of every working tree under root, flattened:
// Collect's walk and repository read, with no tree measured and no pull
// request asked for, which is what a session poll would otherwise pay a board
// for. A collector with no agent source consulted none, and says so.
func (c *Collector) Sessions(ctx context.Context, root string) ([]domain.AgentSession, error) {
	if c.agents == nil {
		return nil, errors.New("no agent session source is attached")
	}
	found, err := discover(root)
	if err != nil {
		return nil, err
	}
	var roots []string
	for _, repo := range c.readRepos(ctx, dedupeWorktrees(found)) {
		for _, branch := range repo.Branches {
			if branch.Worktree != nil {
				roots = append(roots, branch.Worktree.Path)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	byRoot, err := c.agents.Sessions(ctx, roots)
	if err != nil {
		return nil, err
	}
	var out []domain.AgentSession
	for _, root := range roots {
		out = append(out, byRoot[root]...)
	}
	return out, nil
}

// dedupeWorktrees collapses discovered directories that share a git identity
// — a main checkout and its linked worktrees, found as separate sibling
// directories — into the single entry the board should read once.
// RepoReader.Read already reports every branch in the shared repository
// regardless of which one of its worktrees opens it (go-git resolves refs
// through the shared object store), so reading each sibling directory
// separately would draw the board the same branch list once per worktree
// instead of once per repository.
//
// discover() itself is left alone. It answers "what is here", which is a fact
// about the filesystem; which of those directories are the same repository is
// a fact about git, and the board is where the two are joined.
func dedupeWorktrees(found []discovered) []discovered {
	byIdentity := map[string]discovered{}
	for _, d := range found {
		key, err := gitdir.CommonDir(d.path)
		if err != nil {
			// An unusual .git layout: keep the directory under its own path
			// rather than dropping it from the board.
			key = d.path
		}
		if current, seen := byIdentity[key]; !seen || preferredDiscovered(d, current, key) {
			byIdentity[key] = d
		}
	}

	out := make([]discovered, 0, len(byIdentity))
	for _, d := range byIdentity {
		out = append(out, d)
	}
	return out
}

// preferredDiscovered reports whether candidate should represent a shared
// identity over current: the main checkout — whose path is always
// commonDir's parent — wins, and otherwise the lexicographically first path
// wins so the choice is deterministic across refreshes.
func preferredDiscovered(candidate, current discovered, commonDir string) bool {
	mainPath := filepath.Dir(commonDir)
	if candidate.path == mainPath {
		return true
	}
	if current.path == mainPath {
		return false
	}
	return candidate.path < current.path
}

// readRepos reads every discovered repository, bounded to c.workers at a time.
// A repository that cannot be read keeps its row with Err set, because one
// awkward repository must not hide the rest of the workspace.
func (c *Collector) readRepos(ctx context.Context, found []discovered) []domain.Repo {
	repos := make([]domain.Repo, len(found))

	var wg sync.WaitGroup
	slots := make(chan struct{}, c.workers)

	for i, d := range found {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()

			repo, err := c.repos.Read(ctx, d.path)
			repo.Name, repo.Path = d.name, d.path
			if err != nil {
				repo.Err = err
			}
			repos[i] = repo
		}()
	}
	wg.Wait()

	return repos
}

// countTrees measures every working tree on the board, concurrently.
//
// One tree that fails is left unmeasured and does not fail the source — a
// checkout on a disconnected network volume is somebody's ordinary Tuesday.
// Every tree failing is a different claim: it means the measurement itself is
// unavailable — every count timed out, or no repository would open — and
// saying so is what stops such a board drawing forty clean working trees.
func (c *Collector) countTrees(ctx context.Context, repos []domain.Repo) error {
	var trees []*domain.Worktree
	for i := range repos {
		for j := range repos[i].Branches {
			if wt := repos[i].Branches[j].Worktree; wt != nil {
				trees = append(trees, wt)
			}
		}
	}
	if len(trees) == 0 {
		return nil
	}

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		failures int
		first    error
		slots    = make(chan struct{}, c.workers)
	)

	for _, wt := range trees {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()

			n, err := c.trees.Count(ctx, wt.Path)

			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures++
				if first == nil {
					first = err
				}
				return
			}
			wt.Dirty, wt.DirtyKnown = n, true
		}()
	}
	wg.Wait()

	if failures == len(trees) {
		return first
	}
	return nil
}

// attachPullRequests attaches the reading held, its age the source's: a
// reading not yet taken is a zero RefreshedAt and attaches nothing, which the
// board draws as not yet read rather than as no pull requests.
func (c *Collector) attachPullRequests(ctx context.Context, repos []domain.Repo) domain.SourceState {
	state := domain.SourceState{Name: domain.SourceGitHub}
	if c.prs == nil {
		state.Skipped, state.RefreshedAt = true, time.Now()
		return state
	}

	remotes := make([]domain.Remote, 0, len(repos))
	index := map[string][]int{}
	for i := range repos {
		remote := repos[i].Remote
		if remote == nil {
			continue
		}
		key := remoteKey(*remote)
		if _, seen := index[key]; !seen {
			remotes = append(remotes, *remote)
		}
		index[key] = append(index[key], i)
	}

	reading := c.prs.Reading(ctx, remotes)
	state.RefreshedAt = reading.At
	if reading.Err != nil || reading.At.IsZero() {
		state.Err = reading.Err
		return state
	}

	for key, positions := range index {
		for _, i := range positions {
			attachPullRequests(&repos[i], reading.ByRepo[key])
		}
	}
	return state
}

// attachPullRequests matches each branch to the pull request opened from it,
// and keeps the open ones no branch matched as rows of the repository's own.
//
// The leftovers used to be dropped, which made the board a view of this
// checkout rather than of the repository: a colleague's pull request, or one
// the operator opened from another machine, was fetched in the same batch and
// thrown away. Nothing local can stand in for them — there is no ref, no
// worktree and no upstream here — so they hang off the repository.
func attachPullRequests(repo *domain.Repo, prs []domain.PullRequest) {
	repo.PullRequests = nil
	if len(prs) == 0 {
		return
	}

	byHead := map[string]domain.PullRequest{}
	for _, pr := range prs {
		best, seen := byHead[pr.HeadRef]
		if !seen || betterPullRequest(pr, best) {
			byHead[pr.HeadRef] = pr
		}
	}

	local := map[string]bool{}
	for i := range repo.Branches {
		local[repo.Branches[i].Name] = true
	}
	for head, pr := range byHead {
		// Only open ones: a merged or closed pull request with no local branch
		// is work that is over in a checkout that never had it, which is
		// nothing for the operator to do.
		if pr.State != domain.PROpen || local[head] {
			continue
		}
		repo.PullRequests = append(repo.PullRequests, pr)
	}
	// Map iteration is unordered and the board repaints every few seconds, so
	// the order is made total here rather than left to reshuffle under the
	// operator's cursor.
	sort.Slice(repo.PullRequests, func(i, j int) bool {
		a, b := repo.PullRequests[i], repo.PullRequests[j]
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		return a.Number < b.Number
	})

	for i := range repo.Branches {
		branch := &repo.Branches[i]
		pr, ok := byHead[branch.Name]
		if !ok {
			continue
		}
		prCopy := pr
		branch.PR = &prCopy

		// A squash merge rewrites the branch's commits, so local containment
		// cannot see that the work landed; the merged pull request is the only
		// evidence. Local commits the remote has never seen mean the branch
		// has been picked up again since, so the old merge no longer describes
		// it.
		reused := branch.Upstream != nil && branch.Upstream.Ahead > 0
		if pr.State == domain.PRMerged && !reused {
			branch.Merged = true
		}
	}
}

// betterPullRequest prefers an open pull request over a settled one, and
// otherwise the more recently updated — a branch reopened after a merge has
// two, and the live one is the one the operator cares about.
func betterPullRequest(candidate, current domain.PullRequest) bool {
	if openness := boolRank(candidate.State == domain.PROpen) - boolRank(current.State == domain.PROpen); openness != 0 {
		return openness > 0
	}
	return candidate.UpdatedAt.After(current.UpdatedAt)
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (c *Collector) attachAgents(ctx context.Context, repos []domain.Repo) domain.SourceState {
	state := domain.SourceState{Name: domain.SourceAgents, RefreshedAt: time.Now()}
	if c.agents == nil {
		state.Skipped = true
		return state
	}

	var roots []string
	for i := range repos {
		for j := range repos[i].Branches {
			if wt := repos[i].Branches[j].Worktree; wt != nil {
				roots = append(roots, wt.Path)
			}
		}
	}

	byRoot, err := c.agents.Sessions(ctx, roots)
	if err != nil {
		state.Err = err
		return state
	}

	for i := range repos {
		for j := range repos[i].Branches {
			branch := &repos[i].Branches[j]
			if branch.Worktree == nil {
				continue
			}
			branch.Agents = byRoot[branch.Worktree.Path]
		}
	}
	return state
}

// remoteKey folds the coordinate the way the GitHub source keys its results:
// GitHub resolves an owner case-insensitively but answers with its own
// capitalisation, so an exact-match lookup finds nothing.
func remoteKey(r domain.Remote) string {
	return lower(r.Owner) + "/" + lower(r.Name)
}

// lower folds ASCII, which is the whole of the GitHub name character set.
func lower(s string) string {
	out := []byte(s)
	for i, b := range out {
		if b >= 'A' && b <= 'Z' {
			out[i] = b + ('a' - 'A')
		}
	}
	return string(out)
}
