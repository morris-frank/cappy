package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// Definitions answers with the definition a pass's agent is to follow.
//
// A port and not an os.ReadFile in the use case, because which copy answers is
// a deployment fact: a checkout has the definitions on disk and a binary
// somebody copied to another machine has only the copy it was built with. The
// precedence between the two, and the refusal when a named override cannot be
// read, are the adapter's.
type Definitions interface {
	Definition(ctx context.Context, pass domain.Pass, project string) (domain.Definition, error)
}

// SavedTasks answers with agentrun's saved-task library, read and never
// written: a pass is handed what somebody saved, and nothing here imports a
// task into the library or removes one.
type SavedTasks interface {
	SavedTasks(ctx context.Context) ([]domain.SavedTask, error)
}

// library reads the saved tasks for a pass that is handed them. A library that
// could not be read, or that nothing bound, is said in the prompt rather than
// refusing the pass: TASKS is still there to plan from, and a source that was
// not consulted is not a source that found nothing.
func (s Service) library(ctx context.Context) domain.Library {
	if s.Tasks == nil {
		return domain.Library{Unread: "no library is bound to this pass"}
	}
	tasks, err := s.Tasks.SavedTasks(ctx)
	if err != nil {
		return domain.Library{Unread: err.Error()}
	}
	return domain.Library{Tasks: tasks}
}

// PacingReader and Refills are what demand is read from beside the library:
// the pacing state, the supervisor's ledger and its last refill, read only.
type PacingReader interface {
	Read(ctx context.Context) (domain.Pacing, error)
}

type Refills interface {
	Flights(ctx context.Context) ([]domain.Flight, error)
	LastRefill(ctx context.Context) (domain.Refilled, error)
}

// demand reads LowDemandAt's facts for a pass told demand, the library among them. A fact
// unread is the reading's Unread, said as unknown, rather than handed to
// LowDemandAt, which would answer it as not low.
func (s Service) demand(ctx context.Context, lib domain.Library) domain.Demand {
	var unread []string
	if lib.Unread != "" {
		unread = append(unread, "the saved-task library")
	}
	f := domain.DemandFacts{TasksRead: true, CeilingRead: true, RunningRead: true}
	for _, t := range lib.Tasks {
		if t.Demands() {
			f.Created = append(f.Created, t.Created)
		}
	}
	now := s.now()
	if s.Pacing == nil {
		unread = append(unread, "no pacing state is bound to this pass")
	} else if p, err := s.Pacing.Read(ctx); err != nil {
		unread = append(unread, err.Error())
	} else {
		gate := p.GateAt(now)
		f.Gate = &gate
	}
	if s.Refills == nil {
		unread = append(unread, "no refill record is bound to this pass")
	} else {
		flights, err := s.Refills.Flights(ctx)
		if err != nil {
			unread = append(unread, err.Error())
		}
		for _, fl := range flights {
			if fl.Live {
				f.Running++
			}
		}
		_, f.Tripped = domain.Tripped(flights, now)
		refill, err := s.Refills.LastRefill(ctx)
		switch {
		case err != nil:
			unread = append(unread, err.Error())
		case refill.Cap <= 0:
			unread = append(unread, "no refill has recorded a cap")
		default:
			f.Refill, f.Cap = &refill, refill.Cap
		}
	}
	if len(unread) > 0 {
		return domain.Demand{Unread: strings.Join(unread, "; ")}
	}
	return domain.LowDemandAt(f, now)
}

// Branches answers with a repository's default branch on origin, the ref a
// lane's tree in it would be cut from.
type Branches interface {
	DefaultBranch(ctx context.Context, repo domain.Repository) (string, error)
}

// workspace lists the members a pass may plan in: the walk, minus what deny
// names. A walk that failed or that nothing bound is said in the prompt rather
// than refusing the pass, for library's reason; a branch that could not be read
// is that member's alone to lack.
func (s Service) workspace(ctx context.Context, deny domain.Denylist) domain.Workspace {
	if s.Members == nil {
		return domain.Workspace{Unread: "no workspace walk is bound to this pass"}
	}
	found, err := s.Members.Members(ctx)
	if err != nil {
		return domain.Workspace{Unread: err.Error()}
	}
	var ws domain.Workspace
	for _, repo := range found {
		if deny.Refusal(repo.Name) != nil {
			continue
		}
		member := domain.Launchable{Name: repo.Name}
		if s.Branches != nil {
			member.DefaultBranch, _ = s.Branches.DefaultBranch(ctx, repo)
		}
		ws.Members = append(ws.Members, member)
	}
	return ws
}

// RunPass runs one of the loop's four single-agent passes — the auditor, the
// orchestrator, the integrator, the compactor — and returns when the agent has
// ended. A Fenced pass runs in a tree cut for it under the workspace fence;
// every other pass runs in the shared checkout.
//
// An unfenced pass cuts no worktree, and that is a rule rather than a
// convenience: an auditor reads the tree the operator is actually looking at,
// and an integrator merges into it. A pass that worked in a worktree would be
// reporting on a copy. The compactor is the exception because it edits to
// open a pull request, and an edit in the shared checkout is an edit under
// the operator's hands.
//
// Blocking, for Agents' reason: one launch writes one run at the moment it
// ends, and a caller that returned first would owe a record nothing would
// write. Its error is the agent's own exit error, so a caller can exit on it —
// a failed pass planned nothing, audited nothing or integrated nothing, and
// the schedule reads that.
func (s Service) RunPass(ctx context.Context, agent, scope string) error {
	switch {
	case s.Project == "":
		return fmt.Errorf("workloop: refusing to run a pass with no checkout to run it in")
	case s.Root == "":
		return fmt.Errorf("workloop: refusing to run a pass with no workspace root to find the loop's files at")
	case s.Agents == nil:
		return fmt.Errorf("workloop: refusing to run a pass that cannot start an agent")
	case s.Definitions == nil:
		return fmt.Errorf("workloop: refusing to run a pass that cannot read an agent definition")
	}
	pass, ok := domain.PassOf(agent)
	if !ok {
		return fmt.Errorf("workloop: %q is not a pass; the loop's passes are %s",
			agent, strings.Join(domain.PassAgents(), ", "))
	}
	deny, err := s.launchable(ctx)
	if err != nil {
		return err
	}
	// Read before launching: a pass whose definition could not be resolved is
	// an agent that would be told to read a file that is not there, and the
	// run it wrote would record a session that did nothing.
	def, err := s.Definitions.Definition(ctx, pass, s.Project)
	if err != nil {
		return err
	}
	var lib domain.Library
	var demand domain.Demand
	if pass.ReadsLibrary || pass.ReadsDemand || pass.ReadsReview {
		lib = s.library(ctx)
	}
	if pass.ReadsDemand {
		demand = s.demand(ctx, lib)
	}
	var ws domain.Workspace
	if pass.ReadsWorkspace {
		ws = s.workspace(ctx, deny)
	}
	workDir := s.Project
	if pass.Fenced {
		if workDir, err = s.fence(ctx, pass); err != nil {
			return err
		}
	}
	return s.Agents.Run(ctx, Launch{
		About:   pass.Agent,
		WorkDir: workDir,
		Prompt:  pass.Prompt(def, workDir, s.Root, scope, lib, ws, demand),
		Tools:   pass.Tools,
		Trigger: s.Trigger,

		PermissionMode: pass.PermissionMode,
	})
}

// fence cuts a Fenced pass's one tree, for the checkout's repository as the
// workspace walk would name it, on the pass's branch for tonight.
func (s Service) fence(ctx context.Context, pass domain.Pass) (string, error) {
	if s.Worktrees == nil {
		return "", fmt.Errorf("workloop: refusing to run %s with no way to cut its fenced tree", pass.Agent)
	}
	rel, err := filepath.Rel(s.Root, s.Project)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("workloop: refusing to fence %s for %s, which is not under the workspace root %s", pass.Agent, s.Project, s.Root)
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	repo := domain.Repository{Name: filepath.ToSlash(rel), Checkout: s.Project}
	branch := pass.FenceBranch(now())
	exists, err := s.Worktrees.Exists(ctx, repo, branch)
	if err != nil {
		return "", err
	}
	if !exists {
		dir, _, err := s.Worktrees.Create(ctx, branch, []domain.Repository{repo})
		return dir, err
	}
	// An earlier run tonight cut it: its tree is resumed, as a stalled lane's
	// is, and a branch with none is refused, as Resumable refuses one.
	dir, found, err := s.Worktrees.Fenced(ctx, branch, []domain.Repository{repo})
	if err != nil {
		return "", err
	}
	if len(found) == 0 {
		return "", fmt.Errorf("workloop: %s already exists in %s with no fenced worktree to resume", branch, repo.Name)
	}
	return dir, nil
}
