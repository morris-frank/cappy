package adapter_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/adapter"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// Every pass has words in the binary. A cappy-worker somebody copied to a machine
// with no checkout beside it is the case this exists for, and a pass whose
// definition only ever lived in a repository would be one that cannot run
// there at all.
func TestEveryPassIsEmbeddedAndReachableWithNoCheckout(t *testing.T) {
	for _, agent := range domain.PassAgents() {
		pass, _ := domain.PassOf(agent)
		def, err := adapter.AgentDefinitions{}.Definition(context.Background(), pass, t.TempDir())
		if err != nil {
			t.Fatalf("%s: Definition() error = %v, want the embedded copy", agent, err)
		}
		if def.Path != "" {
			t.Errorf("%s: answered with %q, want words rather than a path", agent, def.Path)
		}
		if !strings.Contains(def.Text, agent) {
			t.Errorf("%s: the embedded definition does not name it: %q", agent, def.Text)
		}
	}
}

// A definition in the checkout wins, and it is handed over as a path: the
// agent opens the same file the operator edits, so a change to it takes effect
// without rebuilding anything.
func TestTheCheckoutsOwnDefinitionOutranksTheEmbeddedOne(t *testing.T) {
	project := t.TempDir()
	pass, _ := domain.PassOf("contract-drift")
	if err := os.MkdirAll(filepath.Join(project, domain.AgentDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pass.File(project), []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	def, err := adapter.AgentDefinitions{}.Definition(context.Background(), pass, project)
	if err != nil {
		t.Fatalf("Definition() error = %v", err)
	}
	if def.Path != pass.File(project) {
		t.Errorf("Path = %q, want the checkout's own %q", def.Path, pass.File(project))
	}
	if def.Text != "" {
		t.Errorf("Text = %q, want the file to be named rather than read into the prompt", def.Text)
	}
}

// A directory somebody named is answered from or refused. Falling back to the
// binary's own words would run an auditor the operator did not point cappy at,
// and nothing about the pass would say so.
func TestAnOverrideThatCouldNotBeReadSaysSoRatherThanFallingBack(t *testing.T) {
	pass, _ := domain.PassOf("contract-drift")
	dir := t.TempDir()

	_, err := adapter.AgentDefinitions{Dir: dir}.Definition(context.Background(), pass, t.TempDir())
	if !errors.Is(err, adapter.ErrNoDefinition) {
		t.Fatalf("Definition() error = %v, want %v", err, adapter.ErrNoDefinition)
	}
	if want := filepath.Join(dir, "contract-drift.md"); !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want it to name %q", err, want)
	}

	if err := os.WriteFile(filepath.Join(dir, "contract-drift.md"), []byte("# theirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	def, err := adapter.AgentDefinitions{Dir: dir}.Definition(context.Background(), pass, t.TempDir())
	if err != nil {
		t.Fatalf("Definition() error = %v", err)
	}
	if def.Path != filepath.Join(dir, "contract-drift.md") {
		t.Errorf("Path = %q, want the named directory's own", def.Path)
	}
}

// The override outranks a checkout that has the definition too: a directory
// nobody named is the ordinary case, and one somebody named is the answer.
func TestTheNamedDirectoryOutranksTheCheckout(t *testing.T) {
	project, dir := t.TempDir(), t.TempDir()
	pass, _ := domain.PassOf("work-integrator")
	if err := os.MkdirAll(filepath.Join(project, domain.AgentDir), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{pass.File(project), filepath.Join(dir, "work-integrator.md")} {
		if err := os.WriteFile(path, []byte("# one of two\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	def, err := adapter.AgentDefinitions{Dir: dir}.Definition(context.Background(), pass, project)
	if err != nil {
		t.Fatalf("Definition() error = %v", err)
	}
	if def.Path != filepath.Join(dir, "work-integrator.md") {
		t.Errorf("Path = %q, want the named directory's own", def.Path)
	}
}

// The supervisor calls the integrator and the orchestrator while lanes are
// still running, and the words the binary carries are what they act on. An
// integrator that cleaned every merged-looking worktree would remove one an
// agent is still working in; an orchestrator that rewrote LAUNCH from scratch
// would drop the lines already started.
func TestThePassesThatRunMidFlightAreToldTheSupervisorsRules(t *testing.T) {
	for agent, wants := range map[string][]string{
		domain.PassIntegrator: {
			"running/flights",
			"you never touch its worktree",
			"Your word applies to **refills**",
			"until no ready lane pull request is left",
			"merge sequence",
		},
		domain.PassOrchestrator: {
			"running/flights",
			"overlaps territory an item running, waiting for the\nintegrator or in review holds",
			"`LAUNCH.md` is kept and appended to",
			// The operator's direction of 2026-10-05: a pass launched 2 lanes of
			// 8 slots while 21 tasks were open, holding items behind unmerged
			// predecessors whose code they did not need and parking vague ones.
			"Keep the slots full: launch, do not wait for merges.",
			"stacks on it",
			"A vague task gets a scoping lane, not a parking spot.",
			"Write\nevery qualifying item, however many exceed the cap",
		},
	} {
		pass, _ := domain.PassOf(agent)
		def, err := adapter.AgentDefinitions{}.Definition(context.Background(), pass, t.TempDir())
		if err != nil {
			t.Fatalf("%s: Definition() error = %v", agent, err)
		}
		for _, want := range wants {
			if !strings.Contains(def.Text, want) {
				t.Errorf("%s: the embedded definition does not say %q", agent, want)
			}
		}
	}
}

// Nothing the loop does waits on the operator. A task's own "leave it open
// for the operator" parked #598 and #599 for hours after the operator had
// already answered, because the integrator's bar for parking pointed at the
// retired TASKS file and the task's wording was all it had left to go on.
func TestNoPassParksWorkForTheOperator(t *testing.T) {
	for agent, want := range map[string]string{
		domain.PassIntegrator:   "Nothing waits on the operator",
		domain.PassOrchestrator: "Nothing waits on the operator",
	} {
		pass, _ := domain.PassOf(agent)
		def, err := adapter.AgentDefinitions{}.Definition(context.Background(), pass, t.TempDir())
		if err != nil {
			t.Fatalf("%s: Definition() error = %v", agent, err)
		}
		if !strings.Contains(def.Text, want) {
			t.Errorf("%s: the embedded definition does not say %q", agent, want)
		}
		if !strings.Contains(def.Text, "Green means `mise run check` passed locally") && !strings.Contains(def.Text, "`mise run check` passing locally") {
			t.Errorf("%s: the embedded definition gates merges on GitHub's checks, which do not run", agent)
		}
		for _, parked := range []string{"`gh pr checks` for each", "`TASKS` sets it", "is not scheduled. Name the decision", "Leave it open if it changes the contract"} {
			if strings.Contains(def.Text, parked) {
				t.Errorf("%s: the embedded definition still parks work: %q", agent, parked)
			}
		}
	}
}

// A task several lanes finished is cited by no one lane's LAUNCH line, so the
// integrator never marked it and every planning pass re-planned it. The
// orchestrator lists what merged work finished under one fixed heading, and
// the integrator marks everything on that list.
func TestTheLoopMarksTasksThatSeveralLanesFinished(t *testing.T) {
	for agent, wants := range map[string][]string{
		domain.PassOrchestrator: {"## Finished, not marked", "unsure means not listed"},
		domain.PassIntegrator:   {"Every pass marks `PLAN.md`'s `## Finished, not marked` list", "its own `done` line in `NOTIFY.md`"},
	} {
		pass, _ := domain.PassOf(agent)
		def, err := adapter.AgentDefinitions{}.Definition(context.Background(), pass, t.TempDir())
		if err != nil {
			t.Fatalf("%s: Definition() error = %v", agent, err)
		}
		for _, want := range wants {
			if !strings.Contains(def.Text, want) {
				t.Errorf("%s: the embedded definition does not say %q", agent, want)
			}
		}
	}
}

// A red main fails every lane's check, so the loop saves one fix-main-<sha7>
// task per red head before each orchestrator pass. It is planned first and
// merged first, and holds nothing else: other lanes run, refill and merge on.
func TestARedMainIsFixedFirstWithoutHoldingTheRest(t *testing.T) {
	for agent, wants := range map[string][]string{
		domain.PassOrchestrator: {"`fix-main-<sha7>`", "ahead of every other lane", "superseded head", "dropped"},
		domain.PassIntegrator:   {"`fix-main-<sha7>`", "first in the merge sequence", "holds no other ready merge"},
	} {
		pass, _ := domain.PassOf(agent)
		def, err := adapter.AgentDefinitions{}.Definition(context.Background(), pass, t.TempDir())
		if err != nil {
			t.Fatalf("%s: Definition() error = %v", agent, err)
		}
		for _, want := range wants {
			if !strings.Contains(def.Text, want) {
				t.Errorf("%s: the embedded definition does not say %q", agent, want)
			}
		}
	}
}

// On 2026-10-11 PLAN still called the Apple signing secrets "your hands" hours
// after they were set: an item carried forward from PLAN's own text is a
// claim about the world, so the orchestrator checks it before repeating it.
func TestTheOrchestratorVerifiesWhatItCarriesForward(t *testing.T) {
	pass, _ := domain.PassOf(domain.PassOrchestrator)
	def, err := adapter.AgentDefinitions{}.Definition(context.Background(), pass, t.TempDir())
	if err != nil {
		t.Fatalf("Definition() error = %v", err)
	}
	for _, want := range []string{"Verify before you carry forward", "`gh secret list`", "release assets", "`git show origin/main:<path>`"} {
		if !strings.Contains(def.Text, want) {
			t.Errorf("the embedded definition does not say %q", want)
		}
	}
}
