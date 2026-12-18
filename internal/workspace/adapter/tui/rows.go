package tui

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// rowKind distinguishes what a row is about.
type rowKind int

const (
	// rowRepo is a repository that could not be read: it has no branches to
	// list, and it is a real problem with the workspace, so it is a row of its
	// own rather than an absence.
	rowRepo rowKind = iota
	rowBranch
	// rowPullRequest is an open pull request no local branch mirrors: the
	// remote half of a repository, which the board covers because a review
	// waiting on the operator does not wait any less for being someone else's
	// branch.
	rowPullRequest
	// rowHeading names the status group the rows under it share. It is drawn
	// and never selected: the cursor steps over it, and nothing acts on it.
	rowHeading
)

// row is one printable line of the list. Rows are rebuilt from the board on
// every change of board, filter or sort, which keeps the model's state to the
// few things the operator actually chose and leaves nothing to fall out of
// step.
//
// Under the band sort the list is grouped by status, each group under one
// heading row carrying its count; every other view is one flat list. There
// are still no repository headings: every row names its own repository. The
// per-repository commit sparkline went with those, and a view per repository
// is what would bring it back.
type row struct {
	kind    rowKind
	group   group
	count   int
	repo    *domain.Repo
	branch  *domain.Branch
	pr      *domain.PullRequest
	band    domain.Band
	signals []domain.Signal
	age     time.Time
}

// sortMode is the order rows are presented in.
type sortMode int

const (
	// byBand is the board's own ranking: what wants you most, first.
	byBand sortMode = iota
	// byRecent answers "what has been happening", ignoring urgency.
	byRecent
	// byName is the stable, alphabetical view for finding a known repository.
	byName
)

func (s sortMode) String() string {
	switch s {
	case byRecent:
		return "recent"
	case byName:
		return "name"
	default:
		return "band"
	}
}

func (s sortMode) next() sortMode { return (s + 1) % 3 }

// bandFilter narrows the board to one question at a time.
//
// It can name any single band, not only the ones the f key stops at, because
// the summary's chips are clickable and a chip names a band. Clicking
// "blocked" and being shown live and act as well — which is what mapping it
// onto "needs you" would do — is the board answering a question nobody asked.
// One state either way: a click and a keystroke set the same field, so the two
// can never disagree about what is showing.
type bandFilter int

const (
	showAll bandFilter = iota
	// showActionable is everything from "you owe an action" upwards, which is
	// the set the operator opened the board for and the one filter that is not
	// a single band.
	showActionable
	// showBand is the base of the one-band filters, ordered as domain.Band is
	// so a chip's filter is arithmetic rather than a table that can drift out
	// of step with the summary it is drawn from.
	showBand
)

// filterForBand is the filter that shows band and nothing else.
func filterForBand(band domain.Band) bandFilter { return showBand + bandFilter(band) }

// only reports the single band this filter admits, if it is one of those.
func (f bandFilter) only() (domain.Band, bool) {
	if f < showBand {
		return 0, false
	}
	return domain.Band(f - showBand), true
}

// defaultFilter is what the board opens on and what esc and a second chip
// click return to: the rows with something to act on or something live. A
// workspace's quiet and tidy branches outnumber the rest many times over, and
// a board that opened on all of them opened on a list the operator scrolls
// past; a is one key back to everything, and the summary still counts it.
const defaultFilter = showActionable

// cycle is what the f key walks: four presets rather than one stop per band,
// starting from the default. Nine presses to get back to "all" is not a cycle
// anybody uses, and the bands left out of it are one click away on their own
// chip.
func cycle() []bandFilter {
	return []bandFilter{showActionable, filterForBand(domain.BandLive), filterForBand(domain.BandTidy), showAll}
}

func (f bandFilter) String() string {
	switch {
	case f == showActionable:
		return "needs you"
	case f == filterForBand(domain.BandTidy):
		return "tidy up"
	}
	if band, ok := f.only(); ok {
		return band.Label()
	}
	return "all"
}

// next is the f key's step. A filter a chip click selected and the cycle does
// not stop at starts the cycle over rather than landing somewhere unrelated.
func (f bandFilter) next() bandFilter {
	c := cycle()
	for i, candidate := range c {
		if candidate == f {
			return c[(i+1)%len(c)]
		}
	}
	return c[0]
}

// admits reports whether a branch in band passes this filter.
func (f bandFilter) admits(band domain.Band) bool {
	if f == showActionable {
		return band >= domain.BandAct
	}
	if only, ok := f.only(); ok {
		return band == only
	}
	return true
}

// view is the whole of what the operator has chosen about how to look at the
// board.
type view struct {
	sort   sortMode
	filter bandFilter
	query  string
}

// build flattens a board into one ranked list of rows under the current view.
func build(board *domain.Board, v view, now time.Time, policy domain.Policy) []row {
	var kept []entry
	for i := range board.Repos {
		repo := &board.Repos[i]

		// An unreadable repository has no branches to filter, and it is a
		// real problem with the workspace, so it keeps its row whenever the
		// operator has not narrowed the board past it.
		if repo.Err != nil {
			if v.filter.admits(domain.BandBlocked) && matches(v.query, repo.Slug(), repoLabel(repo)) {
				kept = append(kept, entry{repo: repo})
			}
			continue
		}

		for j := range repo.Branches {
			branch := &repo.Branches[j]
			band := branch.Band(now, policy)
			if !v.filter.admits(band) {
				continue
			}
			if !matchesBranch(v.query, repo, branch, now, policy) {
				continue
			}
			kept = append(kept, entry{repo: repo, branch: branch})
		}

		for j := range repo.PullRequests {
			pr := &repo.PullRequests[j]
			if !v.filter.admits(pr.Band()) {
				continue
			}
			if !matchesPullRequest(v.query, repo, pr) {
				continue
			}
			kept = append(kept, entry{repo: repo, pr: pr})
		}
	}

	sort.SliceStable(kept, func(i, j int) bool {
		return lessEntry(kept[i], kept[j], v.sort, now, policy)
	})

	rows := make([]row, 0, len(kept))
	for _, e := range kept {
		switch {
		case e.pr != nil:
			rows = append(rows, row{
				kind: rowPullRequest, repo: e.repo, pr: e.pr,
				band: e.pr.Band(), signals: e.pr.Signals(), age: e.pr.UpdatedAt,
			})
		case e.branch != nil:
			rows = append(rows, row{
				kind: rowBranch, repo: e.repo, branch: e.branch,
				band:    e.branch.Band(now, policy),
				signals: e.branch.Signals(now, policy),
				age:     e.branch.Activity(),
			})
		default:
			rows = append(rows, row{
				kind: rowRepo, repo: e.repo, band: domain.BandBlocked, age: e.repo.Activity.Last,
			})
		}
	}
	return rows
}

// group is the status a row is listed under while the board sorts by band,
// in the order the groups are drawn. A row goes to the first group it fits.
type group int

const (
	groupRunning group = iota
	groupDirty
	groupWaiting
	groupGone
	groupMerged
	// groupOther is every row fitting none of the five — blocked, quiet, an
	// unreadable repository — kept in a group of its own rather than dropped.
	groupOther
)

func (g group) String() string {
	return [...]string{"running", "dirty", "waiting", "gone", "merged", "other"}[g]
}

// groupOf is the first group r fits: an agent live on the branch, work that
// has not left the machine, work in somebody else's hands, an upstream gone,
// and a merged branch still local.
func groupOf(r row) group {
	has := func(kinds ...domain.SignalKind) bool {
		for _, s := range r.signals {
			for _, k := range kinds {
				if s.Kind == k {
					return true
				}
			}
		}
		return false
	}
	switch {
	case has(domain.SignalAgentLive):
		return groupRunning
	case has(domain.SignalDirty, domain.SignalUnpushed):
		return groupDirty
	case r.band == domain.BandWaiting:
		return groupWaiting
	case has(domain.SignalUpstreamGone):
		return groupGone
	case has(domain.SignalMerged):
		return groupMerged
	default:
		return groupOther
	}
}

// grouped is rows under their status headings when the view sorts by band and
// shows more than one band; every other view keeps build's flat list. The
// partition is stable, so rows within a group keep the band sort's order, and
// an empty group has no heading.
func grouped(rows []row, v view) []row {
	if _, one := v.filter.only(); v.sort != byBand || one || len(rows) == 0 {
		return rows
	}
	var groups [groupOther + 1][]row
	for _, r := range rows {
		g := groupOf(r)
		groups[g] = append(groups[g], r)
	}
	out := make([]row, 0, len(rows)+len(groups))
	for g, members := range groups {
		if len(members) == 0 {
			continue
		}
		out = append(out, row{kind: rowHeading, group: group(g), count: len(members)})
		out = append(out, members...)
	}
	return out
}

// repoLabel is the name a row gives its repository: the GitHub owner/name
// where cappy parsed a remote off the checkout — morris-frank/cappy, spelled the
// way GitHub spells it — and the repository's place under the workspace root
// where it could not, which is the most cappy knows about a checkout with no
// usable origin.
func repoLabel(repo *domain.Repo) string {
	if remote := repo.Remote; remote != nil && remote.Owner != "" && remote.Name != "" {
		return remote.Owner + "/" + remote.Name
	}
	return repo.Slug()
}

// entry is one thing that survived the filter: a branch, a pull request with
// no local branch, or an unreadable repository that is only its own row.
type entry struct {
	repo   *domain.Repo
	branch *domain.Branch
	pr     *domain.PullRequest
}

// band, activity and name are what the sort compares, whichever kind of entry
// it is holding — so a remote pull request ranks among branches rather than
// being appended after them.
func (e entry) band(now time.Time, policy domain.Policy) domain.Band {
	switch {
	case e.pr != nil:
		return e.pr.Band()
	case e.branch != nil:
		return e.branch.Band(now, policy)
	default:
		return domain.BandBlocked
	}
}

func (e entry) activity() time.Time {
	switch {
	case e.pr != nil:
		return e.pr.UpdatedAt
	case e.branch != nil:
		return e.branch.Activity()
	default:
		return e.repo.Activity.Last
	}
}

func (e entry) name() string {
	switch {
	case e.pr != nil:
		return e.pr.HeadRef
	case e.branch != nil:
		return e.branch.Name
	default:
		return ""
	}
}

func lessEntry(a, b entry, mode sortMode, now time.Time, policy domain.Policy) bool {
	switch mode {
	case byName:
		if a.repo.Slug() != b.repo.Slug() {
			return a.repo.Slug() < b.repo.Slug()
		}
		return a.name() < b.name()
	case byRecent:
		if aa, ba := a.activity(), b.activity(); !aa.Equal(ba) {
			return aa.After(ba)
		}
	default:
		if ab, bb := a.band(now, policy), b.band(now, policy); ab != bb {
			return ab > bb
		}
		if aa, ba := a.activity(), b.activity(); !aa.Equal(ba) {
			return aa.After(ba)
		}
	}

	// Always broken the same way, so equal rows never swap places between
	// repaints of a board that redraws every few seconds.
	if a.repo.Slug() != b.repo.Slug() {
		return a.repo.Slug() < b.repo.Slug()
	}
	if a.name() != b.name() {
		return a.name() < b.name()
	}
	// A branch and the pull request opened from a same-named ref elsewhere
	// still need an order; the local one is the operator's own and goes first.
	return a.branch != nil && b.branch == nil
}

// matchesBranch tests the query against everything the operator can see on the
// row, so searching for "218" finds the pull request and searching for
// "checks" finds what is failing.
func matchesBranch(query string, repo *domain.Repo, branch *domain.Branch, now time.Time, policy domain.Policy) bool {
	if query == "" {
		return true
	}

	haystack := []string{repo.Slug(), repoLabel(repo), branch.Name}
	if pr := branch.PR; pr != nil {
		haystack = append(haystack, pr.Title, "#"+strconv.Itoa(pr.Number), string(pr.State))
	}
	if branch.Head.Subject != "" {
		haystack = append(haystack, branch.Head.Subject)
	}
	for _, s := range branch.Signals(now, policy) {
		haystack = append(haystack, s.Text)
	}
	for _, agent := range branch.Agents {
		haystack = append(haystack, agent.Agent())
	}

	return matches(query, haystack...)
}

// matchesPullRequest tests the query against a remote pull request's row,
// which carries an author where a branch row carries a worktree.
func matchesPullRequest(query string, repo *domain.Repo, pr *domain.PullRequest) bool {
	if query == "" {
		return true
	}

	haystack := []string{
		repo.Slug(), repoLabel(repo), pr.HeadRef, pr.Title,
		"#" + strconv.Itoa(pr.Number), string(pr.State), pr.Author,
	}
	for _, s := range pr.Signals() {
		haystack = append(haystack, s.Text)
	}
	return matches(query, haystack...)
}

// matches is a plain case-insensitive substring test across every field.
// Deliberately not fuzzy: on a board where a wrong row can send the operator
// to prune the wrong branch, a filter that quietly matches something adjacent
// is worse than one that finds nothing.
func matches(query string, fields ...string) bool {
	if query == "" {
		return true
	}
	needle := strings.ToLower(query)
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), needle) {
			return true
		}
	}
	return false
}

// tally counts what the board ranks, per band, for the summary strip: every
// branch and every remote pull request. A chip has to count what clicking it
// shows, or the strip and the list disagree about how much there is.
func tally(board *domain.Board, now time.Time, policy domain.Policy) (counts map[domain.Band]int, branches, prs int) {
	counts = map[domain.Band]int{}
	for i := range board.Repos {
		for j := range board.Repos[i].Branches {
			counts[board.Repos[i].Branches[j].Band(now, policy)]++
			branches++
		}
		for j := range board.Repos[i].PullRequests {
			counts[board.Repos[i].PullRequests[j].Band()]++
			prs++
		}
	}
	return counts, branches, prs
}
