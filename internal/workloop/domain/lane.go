package domain

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// Repository is one member of the workspace as discovery found it: Name is
// where it sits under the workspace root, slash-separated — the spelling a
// lane's set and the denylist both use — and Checkout is its main checkout on
// this machine, the directory a lane's worktree is cut from and an agent is
// told never to touch.
type Repository struct {
	Name     string
	Checkout string
}

// Lane is what one PLAN lane header says about where its work happens: the
// lane's id, the letter LAUNCH names it by, and the repository set written
// between brackets after its title —
//
//	## Lane S — marks [morris-frank/cappy] (`cmd/*/mark.go`)
//
// — one repository, several, or AllRepositories. The globs after the set are
// relative to each repository in it and are the orchestrator's to read; no
// rule here consumes them, so they are not parsed.
type Lane struct {
	ID    string
	Repos []string
	// Closed is a set-less header whose title ends in `closed` or `closed
	// (…)`: the orchestrator's record of a finished lane, which scopes nothing
	// and which no item may be launched in.
	Closed bool
}

var (
	// ErrUnscoped is a lane header with no repository set. It is an error and
	// never a default: a set that meant "mario" when absent would land every
	// lane written before sets existed in cappy forever, silently.
	ErrUnscoped = errors.New("a lane header names no repository set")
	// ErrUnknownRepository is a set naming a repository the workspace walk
	// did not find. It refuses the lane rather than guessing which one was
	// meant.
	ErrUnknownRepository = errors.New("not a repository the workspace walk found")
)

// laneHeader is a markdown heading of any level whose text starts "Lane <id> —".
var (
	laneHeader = regexp.MustCompile(`^#{1,6}\s+Lane\s+([^\s—]+)\s+—\s*(.*)$`)
	repoSet    = regexp.MustCompile(`\[([^\]]*)\]`)
	closedLane = regexp.MustCompile(`(?:^|[\s:—,])closed(?:\s*\([^)]*\))?\.?$`)
)

// ParseLanes reads every lane header out of PLAN's text. Anything that is not
// a lane header is the orchestrator's prose and is skipped.
//
// A header with no set whose title marks it closed is kept as a closed lane
// rather than refusing the plan, since a finished lane has nothing to scope.
// Any other header it cannot scope fails the whole plan rather than that lane alone:
// the set is looked for before the globs' opening parenthesis, so a header
// with none there, an empty one, `*` beside a name, a name that is not a clean
// path under the root, or two headers for one id are all a PLAN the format
// does not describe, and a wave that launched the rest would be reading the
// file on a guess about what the malformed line meant.
func ParseLanes(plan string) ([]Lane, error) {
	var lanes []Lane
	seen := map[string]bool{}
	for n, line := range strings.Split(plan, "\n") {
		m := laneHeader.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		id, rest := m[1], m[2]
		if i := strings.IndexByte(rest, '('); i >= 0 {
			rest = rest[:i]
		}
		set := repoSet.FindStringSubmatch(rest)
		if set == nil && closedLane.MatchString(strings.TrimSpace(m[2])) {
			if seen[id] {
				return nil, fmt.Errorf("workloop: %s line %d: a second header for lane %s", PlanFile, n+1, id)
			}
			seen[id] = true
			lanes = append(lanes, Lane{ID: id, Closed: true})
			continue
		}
		if set == nil {
			return nil, fmt.Errorf("workloop: %s line %d: lane %s: %w", PlanFile, n+1, id, ErrUnscoped)
		}
		repos, err := parseSet(set[1])
		if err != nil {
			return nil, fmt.Errorf("workloop: %s line %d: lane %s: %w", PlanFile, n+1, id, err)
		}
		if seen[id] {
			return nil, fmt.Errorf("workloop: %s line %d: a second header for lane %s", PlanFile, n+1, id)
		}
		seen[id] = true
		lanes = append(lanes, Lane{ID: id, Repos: repos})
	}
	return lanes, nil
}

func parseSet(text string) ([]string, error) {
	var repos []string
	for _, name := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if name == AllRepositories {
			repos = append(repos, name)
			continue
		}
		clean := path.Clean(name)
		if path.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "*") {
			return nil, fmt.Errorf("%q is not a repository path relative to the workspace root", name)
		}
		repos = append(repos, clean)
	}
	switch {
	case len(repos) == 0:
		return nil, ErrUnscoped
	case len(repos) > 1 && containsAll(repos):
		return nil, fmt.Errorf("%s is every launchable repository and names nothing beside itself", AllRepositories)
	}
	return repos, nil
}

func containsAll(repos []string) bool {
	for _, r := range repos {
		if r == AllRepositories {
			return true
		}
	}
	return false
}

// ClosedLanes is the ids of the closed headers ParseLanes skipped, for the
// wave to say it skipped them.
func ClosedLanes(lanes []Lane) []string {
	var ids []string
	for _, lane := range lanes {
		if lane.Closed {
			ids = append(ids, lane.ID)
		}
	}
	return ids
}

// LaneOf finds the header LAUNCH's lane column names. The column is the id,
// and "Lane J" is read as J, because both spellings are what an agent writes.
// A closed lane is not found, so an item naming one is refused as an item
// whose lane has no header.
func LaneOf(lanes []Lane, id string) (Lane, bool) {
	id = laneID(id)
	for _, lane := range lanes {
		if lane.ID == id && !lane.Closed {
			return lane, true
		}
	}
	return Lane{}, false
}

// Scope resolves the lane's set against what the workspace walk found and
// what the denylist refuses, through Denylist.Expand so `*` means the one
// thing it means everywhere: the launchable set, never a denied repository.
// A named repository the walk did not find refuses the lane, as does a denied
// one; `*` over a workspace with nothing launchable does too, since a lane
// that could launch nowhere is not a lane that finished.
func (l Lane) Scope(deny Denylist, members []Repository) ([]Repository, error) {
	byName := make(map[string]Repository, len(members))
	names := make([]string, 0, len(members))
	for _, m := range members {
		byName[m.Name] = m
		names = append(names, m.Name)
	}
	var scope []Repository
	added := map[string]bool{}
	for _, target := range l.Repos {
		if _, found := byName[target]; target != AllRepositories && !found {
			return nil, fmt.Errorf("workloop: lane %s: %s: %w", l.ID, target, ErrUnknownRepository)
		}
		expanded, err := deny.Expand(target, names)
		if err != nil {
			return nil, fmt.Errorf("workloop: lane %s: %w", l.ID, err)
		}
		for _, name := range expanded {
			if !added[name] {
				added[name] = true
				scope = append(scope, byName[name])
			}
		}
	}
	if len(scope) == 0 {
		return nil, fmt.Errorf("workloop: lane %s: no launchable repository in the workspace", l.ID)
	}
	return scope, nil
}

// Waiting is the lanes whose finished item waits for the integrator, and only
// their own next items wait with them: every other lane, in the same
// repository too, refills while the integrator works, because the
// orchestrator plans lanes file-disjoint and the integrator's merge sequence,
// not the refill, keeps merge order. Holding the waiting lane's repositories
// was the rule until 2026-10-05; every lane being cappy's, one exit emptied
// every slot for the length of an integration.
type Waiting map[string]bool

// WaitingFor is the waiting lanes, by the id LAUNCH and the ledger name them
// by, in either spelling LaneOf reads.
func WaitingFor(waiting []string) Waiting {
	w := Waiting{}
	for _, id := range waiting {
		w[laneID(id)] = true
	}
	return w
}

// Holds is whether lane has a finished item waiting for an integration.
func (w Waiting) Holds(lane string) bool {
	return w[laneID(lane)]
}

func laneID(id string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(id), "Lane "))
}
