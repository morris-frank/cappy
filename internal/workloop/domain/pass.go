package domain

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
)

// Trigger is what started a pass, recorded on its run as a field rather than
// read back out of the invocation summary: the clock (Scheduled), a task saved
// into the library (OnTask), the chain handing off (Chain), the
// supervisor (Supervisor), or a person typing `cappy-worker loop step` (Manual).
// The run log keeps its own copy of these words, as it does every enum it
// stores; cmd/cappy-worker's pass test holds the two to one list.
type Trigger string

const (
	TriggerScheduled  Trigger = "scheduled"
	TriggerOnTask     Trigger = "on-task"
	TriggerChain      Trigger = "chain"
	TriggerSupervisor Trigger = "supervisor"
	TriggerManual     Trigger = "manual"
)

// Triggers is every trigger, in the order a pass is most often started by.
func Triggers() []Trigger {
	return []Trigger{TriggerScheduled, TriggerOnTask, TriggerChain, TriggerSupervisor, TriggerManual}
}

// Pass is one of the loop's four single-agent passes: the auditor, the
// orchestrator, the integrator and the compactor. A wave is several agents
// chosen from a plan; a pass is one agent named by the schedule, run in the
// shared checkout unless it is Fenced, and that is the whole of the
// difference between the two.
//
// The three of them were `claude -p` invocations in `.claude/work-loop.sh`
// until 2026-09-19, which is why AGENTS.md's one-launch-one-run rule had an
// exception with a verb attached to it: nothing under internal/agentrun saw a
// launch made here, so the shell reported each one afterwards with
// `cappy-worker record-launch`. They are launched through agentrun now and the
// verb is gone; what had to move out of the shell first is this — which agent
// a pass runs, what it may touch, and what it is told.
type Pass struct {
	// Agent is the definition under .claude/agents/ that the pass runs, and
	// the name the pass is asked for by. One word for both, because a second
	// mapping is a second thing to keep true.
	Agent string
	// Tools is the allowlist the agent runs under, in the agent's own
	// spelling. It is a property of the pass and never of the invocation, for
	// the reason an implementing agent's is a constant: an allowlist a caller
	// could widen is an agent given more than the loop was written for. The
	// auditor's lacks Edit — it reads the tree and writes one file; the
	// integrator's adds `gh pr merge`, being the one pass that merges; the
	// other two run under ImplementingTools.
	Tools string
	// PermissionMode, set, overrides the operator's default mode for this
	// pass. Only the integrator's is: auto mode's classifier refused its `gh
	// pr merge` as "Merge Without Review" whatever Tools allowed (2026-10-15),
	// so it runs in "default", where under `-p` Tools is the whole grant. The
	// rest keep the classifier as a guard on their Bash.
	PermissionMode string
	// Scoped is whether this pass reads the one word the schedule may hand it.
	// Only the auditor does, and the word selects a section of its own agent
	// file; the meaning stays there rather than here, which is the same split
	// the rest of the loop is built on — judgement in the agent, mechanism in
	// the machine.
	Scoped bool
	// ReadsLibrary is whether this pass is handed agentrun's saved-task
	// library beside the repository's TASKS file. Only the orchestrator is: it
	// is the pass that turns a task stack into a plan, and the library is the
	// one task list (TASKS#30). What it does with them is its agent file's.
	ReadsLibrary bool
	// ReadsDemand is whether this pass is told demand's reading. The
	// orchestrator is, to plan a refactor lane while demand is low; the
	// integrator is, because it closes a refactor/<slug> pull request still
	// red once demand is no longer low, and that rule needs the reading as a fact.
	ReadsDemand bool
	// ReadsReview is whether this pass is told which library tasks are held
	// for review (savedtask.Task.Review), and nothing else of the library.
	// Only the integrator is: it is the pass that merges, and the one place a
	// held task's pull requests could be merged against its submitter's word.
	ReadsReview bool
	// ReadsWorkspace is whether this pass is handed the launchable members of
	// the workspace. The orchestrator is, because it writes the lane headers a
	// wave scopes by, and a set written against a remembered tree is a lane
	// the wave refuses; the auditor is, because DRIFT has a section per
	// launchable repository, and a repository audited from memory is one a
	// denied line or a new checkout silently moved.
	ReadsWorkspace bool
	// Fenced is whether this pass works in a tree of its own, cut for the
	// checkout's repository under the workspace fence, rather than in the
	// checkout itself. Only the compactor is: it is the one pass that edits
	// in order to open a pull request, and the other three read or merge
	// into the tree the operator is looking at.
	Fenced bool
}

// The tools each kind of launch runs under. Two lists and not three, because
// the orchestrator and the integrator do the same kind of work on the tree:
// they drive git and gh and they edit what they find.
const (
	readAndWriteOneFile = "Bash,Read,Grep,Glob,Write"
	// ImplementingTools is what an agent working a lane runs under. It lives
	// here beside the passes' lists so that widening any of them is one review
	// of one file, rather than a constant in a command and a constant in a
	// domain that nobody reads together.
	ImplementingTools = "Bash,Read,Grep,Glob,Write,Edit"
)

// The two passes the chain runs itself, as opposed to the audit, which only
// the clock does.
const (
	PassOrchestrator = "work-orchestrator"
	PassIntegrator   = "work-integrator"
	// PassCompactor keeps AGENTS.md under its line budget; the clock runs
	// it, after the audit whose DRIFT it cross-checks against.
	PassCompactor = "agreement-compactor"
)

// passes is the whole set, keyed by agent. It is an enumeration and not a
// directory read: a file dropped into .claude/agents/ is not a thing the
// schedule may launch unattended, and deciding that by what exists on disk
// would make adding an agent definition an act rather than a proposal.
var passes = map[string]Pass{
	"contract-drift": {Agent: "contract-drift", Tools: readAndWriteOneFile, Scoped: true, ReadsWorkspace: true},
	PassOrchestrator: {Agent: PassOrchestrator, Tools: ImplementingTools, ReadsLibrary: true, ReadsDemand: true, ReadsWorkspace: true},
	PassIntegrator:   {Agent: PassIntegrator, Tools: ImplementingTools + ",Bash(gh pr merge *)", PermissionMode: "default", ReadsDemand: true, ReadsReview: true},
	PassCompactor:    {Agent: PassCompactor, Tools: ImplementingTools, Fenced: true},
}

// FenceBranch is the branch a fenced pass's tree is cut on: the pass and the
// night, so a second run on the same day resumes the first's tree rather than
// cutting a second (app's fence). Refusing it was the rule until 2026-10-19,
// and the nightly run and the one a boost's end owes collided on it.
func (p Pass) FenceBranch(now time.Time) string {
	return "loop/" + p.Agent + "-" + now.Format("2006-01-02")
}

// PassOf names one of the four, reporting false for anything else.
func PassOf(agent string) (Pass, bool) {
	p, ok := passes[agent]
	return p, ok
}

// PassAgents lists what may be launched as a pass, sorted, for the one place a
// refusal has to say what it would have accepted.
func PassAgents() []string {
	return slices.Sorted(maps.Keys(passes))
}

// AgentDir is where this repository keeps its agent definitions. A constant
// because two things read it — the resolver that looks for a file there and
// the refusal that names one — and a path spelled twice is a path that moves
// once.
const AgentDir = ".claude/agents"

// File is the definition this pass runs, under the given checkout.
func (p Pass) File(project string) string {
	return path.Join(project, AgentDir, p.Agent+".md")
}

// Definition is what a pass's agent is to follow, and how it will reach it.
// Exactly one of the two is set: Path is a file the agent opens for itself,
// Text the words the prompt has to carry because there is no file to open.
//
// Which it is, is a deployment fact and not a rule — a checkout has the
// definitions on disk, a copied binary has only the copy it was built with —
// so the reading of it lives in an adapter and only the answer reaches here.
type Definition struct {
	Path string
	Text string
}

// SavedTask is the kernel's saved task, as a pass is told it: the very value
// agentrun's library holds, not a copy of its fields. A done task carries its
// PullRequest, and the prompt marks it with that and drops its words.
type SavedTask = savedtask.Task

// Library is what a pass is told about the saved-task library: the tasks it
// holds, or why they could not be read. Unread set is a library nobody could
// read, which is never the same claim as one holding nothing.
type Library struct {
	Tasks  []SavedTask
	Unread string
}

// section is the library as the prompt carries it. Tasks only and no
// instruction about them: what the orchestrator does with a saved task is its
// agent file's to say, and a sentence here would be a second instruction.
func (l Library) section() string {
	if l.Unread != "" {
		return "The saved-task library could not be read (" + l.Unread + "); its tasks are unknown, not absent."
	}
	if len(l.Tasks) == 0 {
		return "The saved-task library holds no tasks."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The saved-task library holds %d task(s), read-only here:", len(l.Tasks))
	for _, t := range l.Tasks {
		if t.PullRequest != "" {
			fmt.Fprintf(&b, "\n\n- %s: %s\n  done by %s", t.ID, t.Title, t.PullRequest)
			continue
		}
		fmt.Fprintf(&b, "\n\n- %s: %s%s\n  %s", t.ID, t.Title, marks(t),
			strings.ReplaceAll(strings.TrimSpace(t.Prompt), "\n", "\n  "))
	}
	return b.String()
}

// marks is a task's idle and review flags as the library section carries
// them, after its title, and nothing for a task with neither.
func marks(t SavedTask) string {
	var m []string
	if t.Idle {
		m = append(m, "idle")
	}
	if t.Review {
		m = append(m, "review")
	}
	if len(m) == 0 {
		return ""
	}
	return " [" + strings.Join(m, ", ") + "]"
}

// reviewSection is the library as the integrator is told it: the ids of the
// tasks held for review and none of their words, for Library.section's
// reason. Unread is said as unknown, never as none held.
func (l Library) reviewSection() string {
	if l.Unread != "" {
		return "Which library tasks are held for review could not be read (" + l.Unread + "); unknown, not none."
	}
	var held []string
	for _, t := range l.Tasks {
		if t.Review && !t.IsDone() {
			held = append(held, t.ID)
		}
	}
	if len(held) == 0 {
		return "No library task is held for review."
	}
	return "Library tasks held for review, whose pull requests a person merges: " + strings.Join(held, ", ") + "."
}

// section is demand as the prompt carries it, a reading and no instruction
// about it, for Library.section's reason. Unread is said as unknown, never as
// not low: LowDemandAt's not-low covers an unread fact, and the prompt must not.
func (d Demand) section() string {
	switch {
	case d.Unread != "":
		return "Whether demand is low could not be read (" + d.Unread + "); it is unknown, not low or not low."
	case d.Low:
		return fmt.Sprintf("Demand is low, %d slot(s) free.", d.Free)
	default:
		return "Demand is not low."
	}
}

// Launchable is one repository a lane may name: its name as the workspace walk
// spells it and a lane's set must, and its default branch on origin, which is
// what a lane's tree in it is cut from. An empty DefaultBranch is one nothing
// could read, said as such rather than guessed.
type Launchable struct {
	Name, DefaultBranch string
}

// Workspace is what a pass is told about the repositories it may plan in: the
// walk's members minus the denied, or why they could not be listed. Unread
// set is a walk that did not happen, never a workspace with nothing in it.
type Workspace struct {
	Members []Launchable
	Unread  string
}

// section is the workspace as the prompt carries it, members only and no
// instruction about them: scoping a lane is the orchestrator's agent file's
// and sectioning DRIFT the auditor's, for Library.section's reason. A denied
// repository is not named at all.
//
// What the definitions do with it, stated here so the split is findable:
// work-orchestrator.md scopes each lane to the smallest set holding the
// change, justifies anything wider than one repository in the lane's own
// line, writes cappy work as [morris-frank/cappy], uses `*` only for a genuinely
// workspace-wide change and never out of uncertainty, and judges overlap
// between lanes per (repository, glob). work-integrator.md merges per
// repository and calls a lane done only when every pull request in its set is
// merged or deliberately abandoned. contract-drift.md reads each repository
// against its own AGENTS.md and the workspace root's for what applies to all,
// gives one with none a one-line section saying it is not audited, and heads
// each DRIFT section with the repository, its scope and the default-branch
// commit it was reviewed to, so an incremental pass re-audits only
// repositories whose default branch moved since their own section and carries
// the rest forward with their dates — which is how it stays one nightly pass.
func (w Workspace) section() string {
	if w.Unread != "" {
		return "The workspace's repositories could not be listed (" + w.Unread + "); which are launchable is unknown, not empty."
	}
	if len(w.Members) == 0 {
		return "The workspace holds no launchable repository."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The workspace's launchable repositories, %d, each as its path under the workspace root and with its default branch:", len(w.Members))
	for _, m := range w.Members {
		branch := m.DefaultBranch
		if branch == "" {
			branch = "default branch unreadable"
		}
		fmt.Fprintf(&b, "\n- %s (%s)", m.Name, branch)
	}
	return b.String()
}

// Prompt is what the pass's agent is handed: your definition, and the checkout
// it is for. It is deliberately the thinnest prompt cappy writes — everything
// a pass actually decides lives in the definition, so a sentence added here
// would be a second instruction competing with a file somebody maintains.
//
// A definition with no file behind it is carried in the prompt instead of
// named by it. The prompt says so, because "read this path" and "here are the
// words" are the same instruction reaching the agent two ways, and an agent
// told to read a file that is not there is a pass that fails on a path rather
// than on its work.
//
// scope is the one word the schedule may pass through, and it is ignored for a
// pass that does not read one rather than being refused: the word is a
// selection inside an agent file, and a pass that stopped because it was handed
// a hint it had no use for would be a scheduled pass failing on a detail of its
// own prompt.
//
// lib, ws and demand are ignored for a pass that does not read them, for
// scope's reason.
//
// root is where the loop's files are, said to every pass because every pass
// reads or writes one of them, and said as a location rather than as an
// instruction: what a pass does with DRIFT or PLAN is its definition's. The
// prompt still names the checkout — cappy — as the repository.
func (p Pass) Prompt(def Definition, project, root, scope string, lib Library, ws Workspace, demand Demand) string {
	prompt := fmt.Sprintf(
		"Follow the %s agent definition below exactly, for the repository at %s. "+
			"Do only what it describes; there is no copy of it in that checkout, so these words are the whole of it.",
		p.Agent, project)
	if def.Path != "" {
		prompt = fmt.Sprintf(
			"Read %s and follow it exactly, for the repository at %s. Do only what that file describes.",
			def.Path, project)
	}
	prompt += " The loop's files — " + strings.Join(LoopFiles(), ", ") + " — are at " + root + ", not in that checkout."
	if p.Scoped && strings.TrimSpace(scope) != "" {
		prompt += " Your scope for this pass is: " + strings.TrimSpace(scope) + "."
	}
	if p.ReadsLibrary {
		prompt += "\n\n" + lib.section()
	}
	if p.ReadsDemand {
		prompt += "\n\n" + demand.section()
	}
	if p.ReadsReview {
		prompt += "\n\n" + lib.reviewSection()
	}
	if p.ReadsWorkspace {
		prompt += "\n\n" + ws.section()
	}
	// The words come last, after every instruction about them: a sentence
	// following a definition somebody wrote in Markdown is a sentence read
	// after several pages of somebody else's headings.
	if def.Path == "" {
		prompt += "\n\n" + strings.TrimSpace(def.Text)
	}
	return prompt
}
