package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/app"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// A pass runs in the shared checkout and cuts nothing. That is what separates
// it from a lane and it is a rule rather than a convenience: an auditor reads
// the tree the operator is looking at and an integrator merges into it, so a
// pass in a worktree would be reporting on a copy.
func TestAPassRunsInTheSharedCheckoutAndCutsNoWorktree(t *testing.T) {
	started := &agents{}
	cut := &trees{existing: map[string]bool{}}
	service := app.Service{Project: "/srv/mario", Root: "/srv", Agents: started, Worktrees: cut, Definitions: onDisk{}, Deny: denylist("")}

	if err := service.RunPass(context.Background(), "contract-drift", "full"); err != nil {
		t.Fatalf("RunPass() error = %v, want nil", err)
	}
	if len(started.ran) != 1 {
		t.Fatalf("started %d agents, want 1", len(started.ran))
	}
	launch := started.ran[0]
	if launch.WorkDir != "/srv/mario" {
		t.Errorf("ran in %q, want the shared checkout", launch.WorkDir)
	}
	if len(cut.cut) != 0 {
		t.Errorf("a pass cut %v", cut.cut)
	}
	// The allowlist is the pass's own, and the run says which pass this was —
	// three passes recorded as one harness are three lines nobody can tell
	// apart.
	if launch.Tools != "Bash,Read,Grep,Glob,Write" {
		t.Errorf("Tools = %q, want the auditor's", launch.Tools)
	}
	if launch.About != "contract-drift" {
		t.Errorf("About = %q, want the pass's agent", launch.About)
	}
	if !strings.Contains(launch.Prompt, "full") {
		t.Errorf("prompt = %q, want the scope in it", launch.Prompt)
	}
}

// Anything that is not one of the three is refused before an agent is started,
// and the refusal says what there is: the caller is a schedule, and a typo
// that launched something would be a session nobody asked for.
func TestSomethingThatIsNotAPassStartsNothing(t *testing.T) {
	started := &agents{}
	service := app.Service{Project: "/srv/mario", Root: "/srv", Agents: started, Definitions: onDisk{}}

	err := service.RunPass(context.Background(), "work-inventor", "")
	if err == nil {
		t.Fatal("RunPass() error = nil, want a refusal")
	}
	for _, want := range domain.PassAgents() {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to name %q", err, want)
		}
	}
	if len(started.ran) != 0 {
		t.Errorf("a refused pass started %+v", started.ran)
	}
}

// A pass with nothing to launch it is a refusal and never a quiet success: the
// launch that would have written the run is the whole of the evidence the pass
// happened.
func TestAPassWithNoLauncherOrNoCheckoutIsRefused(t *testing.T) {
	if err := (app.Service{Project: "/srv/mario", Root: "/srv", Definitions: onDisk{}}).RunPass(context.Background(), "contract-drift", ""); err == nil {
		t.Error("a pass with no launcher succeeded")
	}
	if err := (app.Service{Root: "/srv", Agents: &agents{}, Definitions: onDisk{}}).RunPass(context.Background(), "contract-drift", ""); err == nil {
		t.Error("a pass with no checkout succeeded")
	}
	if err := (app.Service{Project: "/srv/mario", Root: "/srv", Agents: &agents{}}).RunPass(context.Background(), "contract-drift", ""); err == nil {
		t.Error("a pass with nothing to read its definition succeeded")
	}
	if err := (app.Service{Project: "/srv/mario", Agents: &agents{}, Definitions: onDisk{}}).RunPass(context.Background(), "contract-drift", ""); err == nil {
		t.Error("a pass with no workspace root to find the loop's files at succeeded")
	}
}

// A definition that could not be resolved starts nothing. The agent would
// otherwise be launched to read words nobody found, and the run it wrote would
// record a session that did nothing.
func TestAPassWhoseDefinitionCannotBeReadStartsNothing(t *testing.T) {
	started := &agents{}
	service := app.Service{Project: "/srv/mario", Root: "/srv", Agents: started, Definitions: noDefinition{}, Deny: denylist("")}

	if err := service.RunPass(context.Background(), "contract-drift", ""); err == nil {
		t.Fatal("RunPass() error = nil, want the resolver's refusal")
	}
	if len(started.ran) != 0 {
		t.Errorf("a pass with no definition started %+v", started.ran)
	}
}

// A saved task reaches the orchestrator: the library is the one task list
// (TASKS#30), so the pass that turns a stack into a plan is handed it beside
// TASKS rather than left to find it.
func TestASavedTaskReachesTheOrchestratorPass(t *testing.T) {
	started := &agents{}
	saved := library{tasks: []domain.SavedTask{{ID: "fix-the-flake", Title: "Fix the flake", Prompt: "the race in queue_test"}}}
	service := app.Service{Project: "/srv/mario", Root: "/srv", Agents: started, Definitions: onDisk{}, Tasks: saved, Deny: denylist("")}

	if err := service.RunPass(context.Background(), domain.PassOrchestrator, ""); err != nil {
		t.Fatalf("RunPass() error = %v, want nil", err)
	}
	if len(started.ran) != 1 {
		t.Fatalf("started %d agents, want 1", len(started.ran))
	}
	for _, want := range []string{"fix-the-flake", "Fix the flake", "the race in queue_test"} {
		if !strings.Contains(started.ran[0].Prompt, want) {
			t.Errorf("prompt = %q, want it to carry %q", started.ran[0].Prompt, want)
		}
	}

	// And only the orchestrator: the other two passes have no use for a stack.
	other := &agents{}
	service.Agents = other
	if err := service.RunPass(context.Background(), domain.PassIntegrator, ""); err != nil {
		t.Fatalf("RunPass() error = %v, want nil", err)
	}
	if strings.Contains(other.ran[0].Prompt, "fix-the-flake") {
		t.Errorf("the integrator was handed the library: %q", other.ran[0].Prompt)
	}
	if other.ran[0].PermissionMode != "default" || started.ran[0].PermissionMode != "" {
		t.Errorf("modes = %q (integrator), %q (orchestrator); want the pass's own to reach the launch", other.ran[0].PermissionMode, started.ran[0].PermissionMode)
	}
}

// A task `cappy-worker backlog finish` marked reaches the orchestrator as done with
// the pull request that finished it, and without its words, so the pass skips
// it rather than planning it again.
func TestADoneSavedTaskIsMarkedDoneWithItsPullRequest(t *testing.T) {
	started := &agents{}
	saved := library{tasks: []domain.SavedTask{
		{ID: "fix-the-flake", Title: "Fix the flake", Prompt: "the race in queue_test", PullRequest: "https://github.com/morris-frank/cappy/pull/7"},
		{ID: "open-task", Title: "Open task", Prompt: "still to do"},
	}}
	service := app.Service{Project: "/srv/mario", Root: "/srv", Agents: started, Definitions: onDisk{}, Tasks: saved, Deny: denylist("")}

	if err := service.RunPass(context.Background(), domain.PassOrchestrator, ""); err != nil {
		t.Fatalf("RunPass() error = %v, want nil", err)
	}
	prompt := started.ran[0].Prompt
	if !strings.Contains(prompt, "fix-the-flake: Fix the flake\n  done by https://github.com/morris-frank/cappy/pull/7") {
		t.Errorf("prompt = %q, want the done task marked done by its pull request", prompt)
	}
	if strings.Contains(prompt, "the race in queue_test") {
		t.Errorf("prompt = %q, carries a done task's words as if it were still to plan", prompt)
	}
	if !strings.Contains(prompt, "still to do") || strings.Contains(prompt, "open-task: Open task\n  done by") {
		t.Errorf("prompt = %q, want the open task carried with its words and not marked done", prompt)
	}
}

// A library that could not be read is said to the orchestrator and is never
// drawn as an empty one: "no saved tasks" would read as a quiet week, and the
// pass would plan as though nothing had been written down.
func TestAnUnreadableLibraryIsSaidRatherThanReadAsEmpty(t *testing.T) {
	for name, tasks := range map[string]app.SavedTasks{
		"refused": library{err: errors.New("permission denied")},
		"unbound": nil,
	} {
		t.Run(name, func(t *testing.T) {
			started := &agents{}
			service := app.Service{Project: "/srv/mario", Root: "/srv", Agents: started, Definitions: onDisk{}, Tasks: tasks, Deny: denylist("")}
			if err := service.RunPass(context.Background(), domain.PassOrchestrator, ""); err != nil {
				t.Fatalf("RunPass() error = %v, want the pass to run on TASKS", err)
			}
			prompt := started.ran[0].Prompt
			if !strings.Contains(prompt, "could not be read") || strings.Contains(prompt, "holds no tasks") {
				t.Errorf("prompt = %q, want an unread library and not an empty one", prompt)
			}
		})
	}

	// The empty library is its own answer, and it is not the unread one.
	started := &agents{}
	service := app.Service{Project: "/srv/mario", Root: "/srv", Agents: started, Definitions: onDisk{}, Tasks: library{}, Deny: denylist("")}
	if err := service.RunPass(context.Background(), domain.PassOrchestrator, ""); err != nil {
		t.Fatalf("RunPass() error = %v", err)
	}
	if !strings.Contains(started.ran[0].Prompt, "holds no tasks") {
		t.Errorf("prompt = %q, want an empty library said as empty", started.ran[0].Prompt)
	}
}

type library struct {
	tasks []domain.SavedTask
	err   error
}

func (l library) SavedTasks(context.Context) ([]domain.SavedTask, error) { return l.tasks, l.err }

// onDisk answers the way a checkout does: the definition is a file and the
// agent is told where.
type onDisk struct{}

func (onDisk) Definition(_ context.Context, pass domain.Pass, project string) (domain.Definition, error) {
	return domain.Definition{Path: pass.File(project)}, nil
}

type noDefinition struct{}

func (noDefinition) Definition(context.Context, domain.Pass, string) (domain.Definition, error) {
	return domain.Definition{}, errors.New("nothing to follow")
}

// The compactor opens a pull request, so it edits nowhere the operator is
// looking: it runs in a tree of its own, cut for the checkout's repository on
// a branch named for the pass and the night, and never in the shared checkout.
func TestTheCompactorRunsInAFenceOfItsOwn(t *testing.T) {
	started := &agents{}
	cut := &trees{existing: map[string]bool{}}
	night := time.Date(2026, 9, 26, 23, 12, 0, 0, time.UTC)
	service := app.Service{
		Project: "/w/morris-frank/cappy", Root: "/w", Agents: started, Worktrees: cut,
		Definitions: onDisk{}, Deny: denylist(""), Now: func() time.Time { return night },
	}

	if err := service.RunPass(context.Background(), "agreement-compactor", ""); err != nil {
		t.Fatalf("RunPass() error = %v, want nil", err)
	}
	if want := []string{"loop/agreement-compactor-2026-09-26"}; strings.Join(cut.cut, ",") != strings.Join(want, ",") {
		t.Fatalf("cut %v, want %v", cut.cut, want)
	}
	launch := started.ran[0]
	if want := "/w/fences/loop/agreement-compactor-2026-09-26/morris-frank/cappy"; launch.WorkDir != want {
		t.Errorf("ran in %q, want the fenced tree %q", launch.WorkDir, want)
	}
	if !strings.Contains(launch.Prompt, "for the repository at "+launch.WorkDir) {
		t.Errorf("prompt = %q, want it to name the fenced tree", launch.Prompt)
	}
}

// A second compactor on one day resumes the tree the first cut on tonight's
// branch rather than failing on the branch being there: on 2026-10-14 and 15
// the nightly run and the one a boost's end owes collided that way.
func TestASecondCompactorTonightResumesTheFirstsTree(t *testing.T) {
	started := &agents{}
	branch := "loop/agreement-compactor-2026-09-26"
	cut := &trees{existing: map[string]bool{branch: true}, fenced: map[string]bool{branch: true}}
	night := time.Date(2026, 9, 26, 23, 12, 0, 0, time.UTC)
	service := app.Service{
		Project: "/w/morris-frank/cappy", Root: "/w", Agents: started, Worktrees: cut,
		Definitions: onDisk{}, Deny: denylist(""), Now: func() time.Time { return night },
	}

	if err := service.RunPass(context.Background(), "agreement-compactor", ""); err != nil {
		t.Fatalf("RunPass() error = %v, want nil", err)
	}
	if len(cut.cut) != 0 {
		t.Errorf("cut %v, want tonight's tree resumed", cut.cut)
	}
	if len(started.ran) != 1 || started.ran[0].WorkDir != "/w/fences/"+branch+"/morris-frank/cappy" {
		t.Errorf("ran %+v, want one agent in tonight's tree", started.ran)
	}
}

// Tonight's branch with no tree of its own is somebody else's to settle, as a
// lane's is (Resumable): nothing is cut over it, deleted, or started.
func TestACompactorBranchWithNoTreeStartsNothing(t *testing.T) {
	started := &agents{}
	cut := &trees{existing: map[string]bool{"loop/agreement-compactor-2026-09-26": true}}
	night := time.Date(2026, 9, 26, 23, 12, 0, 0, time.UTC)
	service := app.Service{
		Project: "/w/morris-frank/cappy", Root: "/w", Agents: started, Worktrees: cut,
		Definitions: onDisk{}, Deny: denylist(""), Now: func() time.Time { return night },
	}

	err := service.RunPass(context.Background(), "agreement-compactor", "")
	if err == nil || !strings.Contains(err.Error(), "no fenced worktree") {
		t.Fatalf("RunPass() error = %v, want a refusal naming the missing tree", err)
	}
	if len(cut.cut)+len(started.ran) != 0 {
		t.Errorf("cut %v, ran %+v, want nothing", cut.cut, started.ran)
	}
}

// A fenced pass with nothing to cut its tree is refused rather than run in the
// shared checkout: the fence is the whole of why its edits are not the
// operator's.
func TestAFencedPassWithNoWorktreesStartsNothing(t *testing.T) {
	started := &agents{}
	service := app.Service{Project: "/w/morris-frank/cappy", Root: "/w", Agents: started, Definitions: onDisk{}, Deny: denylist("")}

	if err := service.RunPass(context.Background(), "agreement-compactor", ""); err == nil {
		t.Fatal("RunPass() error = nil, want a refusal")
	}
	if len(started.ran) != 0 {
		t.Errorf("a fenced pass with no fence started %+v", started.ran)
	}
}

// No pass may ask the operator anything: a pass reports through NOTIFY, and a
// question it ended on would be a second channel nobody reads it by.
func TestNoPassIsLaunchedAbleToAsk(t *testing.T) {
	for _, agent := range domain.PassAgents() {
		started := &agents{}
		service := app.Service{
			Project: "/w/morris-frank/cappy", Root: "/w", Agents: started, Worktrees: &trees{existing: map[string]bool{}},
			Definitions: onDisk{}, Tasks: library{}, Deny: denylist(""),
		}
		if err := service.RunPass(context.Background(), agent, ""); err != nil {
			t.Fatalf("RunPass(%s) error = %v, want nil", agent, err)
		}
		if len(started.ran) != 1 || started.ran[0].MayAsk {
			t.Errorf("%s was launched %+v, want once and unable to ask", agent, started.ran)
		}
	}
}

// What started a pass travels with its launch to the run, as a field.
func TestAPassCarriesItsTriggerToTheLaunch(t *testing.T) {
	started := &agents{}
	service := app.Service{Project: "/srv/mario", Root: "/srv", Agents: started, Definitions: onDisk{}, Deny: denylist(""), Trigger: domain.TriggerOnTask}
	if err := service.RunPass(context.Background(), domain.PassOrchestrator, ""); err != nil {
		t.Fatalf("RunPass() error = %v", err)
	}
	if len(started.ran) != 1 || started.ran[0].Trigger != domain.TriggerOnTask {
		t.Errorf("launched %+v, want one launch triggered on-task", started.ran)
	}
}

// The orchestrator is told demand from the library, the pacing state and the
// last refill; the auditor is told nothing of it, and an unread fact is
// unknown demand rather than demand not low.
func TestTheOrchestratorIsToldDemandAndTheAuditorIsNot(t *testing.T) {
	night := time.Date(2026, 10, 7, 23, 30, 0, 0, time.Local)
	quiet := ledger{
		flights: []domain.Flight{{Branch: "feat/a", At: night.Add(-2 * time.Hour), Live: true}},
		refill:  domain.Refilled{At: night.Add(-time.Minute), Cap: 3, Left: map[domain.Left]int{domain.LeftCapacity: 1}},
	}
	saved := library{tasks: []domain.SavedTask{{ID: "old", Title: "Old", Created: night.Add(-5 * time.Hour)}}}
	run := func(agent string, pacing app.PacingReader, refills app.Refills) string {
		t.Helper()
		started := &agents{}
		service := app.Service{
			Project: "/srv/mario", Root: "/srv", Agents: started, Definitions: onDisk{}, Deny: denylist(""),
			Tasks: saved, Pacing: pacing, Refills: refills, Now: func() time.Time { return night },
		}
		if err := service.RunPass(context.Background(), agent, ""); err != nil {
			t.Fatalf("RunPass(%s) error = %v", agent, err)
		}
		return started.ran[0].Prompt
	}

	if got, want := run(domain.PassOrchestrator, &loop{}, quiet), "Demand is low, 2 slot(s) free."; !strings.Contains(got, want) {
		t.Errorf("the orchestrator was told %q, want %q in it", got, want)
	}
	if got := run("contract-drift", &loop{}, quiet); strings.Contains(got, "emand") {
		t.Errorf("the auditor was told demand: %q", got)
	}
	got := run(domain.PassOrchestrator, nil, quiet)
	if !strings.Contains(got, "it is unknown") || strings.Contains(got, "Demand is not low") {
		t.Errorf("an unbound pacing state was told as %q, want unknown demand", got)
	}
}

type ledger struct {
	flights []domain.Flight
	refill  domain.Refilled
}

func (l ledger) Flights(context.Context) ([]domain.Flight, error)    { return l.flights, nil }
func (l ledger) LastRefill(context.Context) (domain.Refilled, error) { return l.refill, nil }

// A pass works for the loop and not for whoever saved the tasks it reads, so
// the orchestrator, the integrator and the nightly agents launch unowned even
// with a roster member's task in the library.
func TestNoPassIsLaunchedOwned(t *testing.T) {
	for _, agent := range domain.PassAgents() {
		started := &agents{}
		service := app.Service{
			Project: "/w/morris-frank/cappy", Root: "/w", Agents: started, Worktrees: &trees{existing: map[string]bool{}},
			Definitions: onDisk{}, Deny: denylist(""),
			Tasks: library{tasks: []domain.SavedTask{{ID: "maras-task", Title: "Hers", Origin: "api:mara@acme.example"}}},
		}
		if err := service.RunPass(context.Background(), agent, ""); err != nil {
			t.Fatalf("RunPass(%s) error = %v, want nil", agent, err)
		}
		if len(started.ran) != 1 || started.ran[0].Owner != "" {
			t.Errorf("%s was launched %+v, want once and unowned", agent, started.ran)
		}
	}
}
