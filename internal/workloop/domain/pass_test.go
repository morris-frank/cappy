package domain_test

import (
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// A pass is told to read its own agent file and nothing else. The prompt is
// the thinnest cappy writes on purpose — everything a pass decides lives in
// the definition — so a sentence added here would compete with a file somebody
// maintains.
func TestAPassIsToldToReadItsOwnFileAndTheCheckoutItIsFor(t *testing.T) {
	pass, ok := domain.PassOf("work-integrator")
	if !ok {
		t.Fatal("work-integrator is not a pass")
	}
	prompt := pass.Prompt(domain.Definition{Path: pass.File("/srv/mario")}, "/srv/mario", "/srv", "", domain.Library{}, domain.Workspace{}, domain.Demand{})
	for _, want := range []string{"/srv/mario/.claude/agents/work-integrator.md", "/srv/mario"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt = %q, want it to name %q", prompt, want)
		}
	}
}

// Every pass is told where the loop's files are, and it is the workspace root
// rather than the checkout the pass runs in: DRIFT, PLAN, LAUNCH, WAVE and
// NOTIFY are the operator's view of the work, not a part of cappy.
func TestEveryPassIsToldTheLoopsFilesAreAtTheWorkspaceRoot(t *testing.T) {
	for _, agent := range domain.PassAgents() {
		pass, _ := domain.PassOf(agent)
		prompt := pass.Prompt(domain.Definition{Path: pass.File("/srv/mario")}, "/srv/mario", "/srv", "", domain.Library{}, domain.Workspace{}, domain.Demand{})
		want := "The loop's files — DRIFT.md, PLAN.md, LAUNCH.md, WAVE.md, NOTIFY.md — are at /srv, not in that checkout."
		if !strings.Contains(prompt, want) {
			t.Errorf("%s was told %q, want %q in it", agent, prompt, want)
		}
	}
}

// Only the auditor reads a scope, and the word reaches it. A pass that does
// not read one is handed the same prompt whatever the schedule passed: the
// word selects a section of somebody else's file, and a scheduled pass must
// not fail on a hint it has no use for.
func TestOnlyTheAuditorIsToldTheScope(t *testing.T) {
	auditor, _ := domain.PassOf("contract-drift")
	onDisk := domain.Definition{Path: "/srv/mario/.claude/agents/contract-drift.md"}
	if got := auditor.Prompt(onDisk, "/srv/mario", "/srv", "full", domain.Library{}, domain.Workspace{}, domain.Demand{}); !strings.Contains(got, "scope for this pass is: full") {
		t.Errorf("the auditor was told %q, want the scope in it", got)
	}

	planner, _ := domain.PassOf("work-orchestrator")
	plan := domain.Definition{Path: planner.File("/srv/mario")}
	if got, bare := planner.Prompt(plan, "/srv/mario", "/srv", "full", domain.Library{}, domain.Workspace{}, domain.Demand{}), planner.Prompt(plan, "/srv/mario", "/srv", "", domain.Library{}, domain.Workspace{}, domain.Demand{}); got != bare {
		t.Errorf("a scope changed an unscoped pass's prompt:\n %q\n %q", got, bare)
	}
}

// Each pass's allowlist is a property of the pass rather than of whoever
// invoked it: the auditor reads the tree and writes one file, so it does not
// edit; the integrator alone may merge; the other two implement.
func TestEachPassRunsUnderItsOwnExactAllowlist(t *testing.T) {
	auditor, _ := domain.PassOf("contract-drift")
	if strings.Contains(auditor.Tools, "Edit") {
		t.Errorf("the auditor runs with %q — an audit that edits the tree is not an audit", auditor.Tools)
	}
	want := map[string]string{
		"work-orchestrator":   domain.ImplementingTools,
		"agreement-compactor": domain.ImplementingTools,
		"work-integrator":     domain.ImplementingTools + ",Bash(gh pr merge *)",
	}
	for agent, tools := range want {
		pass, _ := domain.PassOf(agent)
		if pass.Tools != tools {
			t.Errorf("%s runs with %q, want %q", agent, pass.Tools, tools)
		}
	}
}

// Auto mode's classifier refuses `gh pr merge` as "Merge Without Review"
// whatever the allowlist says, so the loop's one merger runs outside it; every
// other pass keeps the classifier as its guard.
func TestOnlyTheIntegratorRunsOutsideAutoMode(t *testing.T) {
	for _, agent := range domain.PassAgents() {
		pass, _ := domain.PassOf(agent)
		want := ""
		if agent == domain.PassIntegrator {
			want = "default"
		}
		if pass.PermissionMode != want {
			t.Errorf("%s runs in permission mode %q, want %q", agent, pass.PermissionMode, want)
		}
	}
}

// A file dropped into .claude/agents/ is a proposal and not something the
// schedule may launch unattended, so the set is an enumeration and anything
// else is refused.
func TestOnlyTheFourPassesAreLaunchable(t *testing.T) {
	if _, ok := domain.PassOf("work-integrator.md"); ok {
		t.Error("a file name was accepted as a pass")
	}
	want := []string{"agreement-compactor", "contract-drift", "work-integrator", "work-orchestrator"}
	if got := domain.PassAgents(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("PassAgents() = %v, want %v", got, want)
	}
}

// The compactor is the one pass that opens a pull request, so it is the one
// that works in a fence of its own: the other three read or merge into the
// shared checkout, and an edit there is an edit under the operator's hands.
func TestOnlyTheCompactorWorksInAFence(t *testing.T) {
	for _, agent := range domain.PassAgents() {
		pass, _ := domain.PassOf(agent)
		if want := agent == "agreement-compactor"; pass.Fenced != want {
			t.Errorf("%s.Fenced = %v, want %v", agent, pass.Fenced, want)
		}
	}
}

// A definition with no file behind it travels in the prompt, and the prompt
// says so. That is what a binary somebody copied to a machine with no checkout
// beside it has: an agent told to read a path that is not there would be a
// pass failing on a path rather than doing its work.
func TestADefinitionWithNoFileIsCarriedInThePromptAndNotNamed(t *testing.T) {
	auditor, _ := domain.PassOf("contract-drift")
	words := "# contract-drift\n\nRead the tree and write DRIFT."

	prompt := auditor.Prompt(domain.Definition{Text: words}, "/srv/mario", "/srv", "full", domain.Library{}, domain.Workspace{}, domain.Demand{})
	if !strings.Contains(prompt, words) {
		t.Errorf("prompt = %q, want the definition's own words in it", prompt)
	}
	if strings.Contains(prompt, domain.AgentDir) {
		t.Errorf("prompt = %q, want no path to a file that is not there", prompt)
	}
	// The scope is an instruction about the words, so it is read before them:
	// a sentence after somebody's Markdown is a sentence after several pages
	// of somebody else's headings.
	if strings.Index(prompt, "scope for this pass is: full") > strings.Index(prompt, words) {
		t.Errorf("prompt = %q, want the scope before the definition", prompt)
	}
}

// Demand reaches the orchestrator and the integrator as a reading in one of
// three wordings, and an unread one is unknown, never not low: the integrator
// closes a refactor pull request at the window's end, so it is told that end.
func TestThePlannerAndIntegratorAreToldDemandInWords(t *testing.T) {
	planner, _ := domain.PassOf("work-orchestrator")
	integrator, _ := domain.PassOf("work-integrator")
	auditor, _ := domain.PassOf("contract-drift")
	def := domain.Definition{Path: planner.File("/srv/mario")}
	cases := []struct {
		demand domain.Demand
		want   string
	}{
		{domain.Demand{Low: true, Free: 2}, "Demand is low, 2 slot(s) free."},
		{domain.Demand{}, "Demand is not low."},
		{domain.Demand{Unread: "the pacing file: permission denied"}, "Whether demand is low could not be read (the pacing file: permission denied); it is unknown, not low or not low."},
	}
	for _, c := range cases {
		if got := planner.Prompt(def, "/srv/mario", "/srv", "", domain.Library{}, domain.Workspace{}, c.demand); !strings.Contains(got, c.want) {
			t.Errorf("the orchestrator was told %q, want %q in it", got, c.want)
		}
		if got := integrator.Prompt(def, "/srv/mario", "/srv", "", domain.Library{}, domain.Workspace{}, c.demand); !strings.Contains(got, c.want) {
			t.Errorf("the integrator was told %q, want %q in it", got, c.want)
		} else if strings.Contains(got, "saved-task library") {
			t.Errorf("the integrator was told the library: %q", got)
		}
		if got := auditor.Prompt(def, "/srv/mario", "/srv", "", domain.Library{}, domain.Workspace{}, c.demand); strings.Contains(got, "emand") {
			t.Errorf("the auditor was told demand: %q", got)
		}
	}
	if got := planner.Prompt(def, "/srv/mario", "/srv", "", domain.Library{}, domain.Workspace{}, domain.Demand{Unread: "x"}); strings.Contains(got, "Demand is not low") {
		t.Errorf("an unread demand was said as not low: %q", got)
	}
}

// The orchestrator is told which library tasks are idle and held for review,
// to plan them and pass both on to what it splits them into; the integrator
// is told only which are held for review, the one fact its merge needs, and
// an unread library as unknown rather than as none held.
func TestIdleAndReviewReachThePassesThatActOnThem(t *testing.T) {
	planner, _ := domain.PassOf("work-orchestrator")
	integrator, _ := domain.PassOf("work-integrator")
	auditor, _ := domain.PassOf("contract-drift")
	def := domain.Definition{Path: planner.File("/srv/mario")}
	lib := domain.Library{Tasks: []domain.SavedTask{
		{ID: "chile", Title: "Inventory Chile's data", Prompt: "inventory", Idle: true, Review: true},
		{ID: "stats", Title: "Migrate stats-server", Prompt: "migrate", Review: true},
		{ID: "tidy", Title: "Tidy", Prompt: "tidy"},
	}}
	planned := planner.Prompt(def, "/srv/mario", "/srv", "", lib, domain.Workspace{}, domain.Demand{})
	for _, want := range []string{"- chile: Inventory Chile's data [idle, review]", "- stats: Migrate stats-server [review]", "- tidy: Tidy\n"} {
		if !strings.Contains(planned, want) {
			t.Errorf("the orchestrator was told %q, want %q in it", planned, want)
		}
	}
	integrated := integrator.Prompt(def, "/srv/mario", "/srv", "", lib, domain.Workspace{}, domain.Demand{})
	if want := "Library tasks held for review, whose pull requests a person merges: chile, stats."; !strings.Contains(integrated, want) {
		t.Errorf("the integrator was told %q, want %q in it", integrated, want)
	}
	if strings.Contains(integrated, "inventory") || strings.Contains(integrated, "tidy") {
		t.Errorf("the integrator was told the library's words: %q", integrated)
	}
	if got := integrator.Prompt(def, "/srv/mario", "/srv", "", domain.Library{}, domain.Workspace{}, domain.Demand{}); !strings.Contains(got, "No library task is held for review.") {
		t.Errorf("the integrator was told %q, want none held", got)
	}
	if got := integrator.Prompt(def, "/srv/mario", "/srv", "", domain.Library{Unread: "permission denied"}, domain.Workspace{}, domain.Demand{}); !strings.Contains(got, "could not be read (permission denied); unknown, not none") {
		t.Errorf("an unread library was told the integrator as %q", got)
	}
	if got := auditor.Prompt(def, "/srv/mario", "/srv", "", lib, domain.Workspace{}, domain.Demand{}); strings.Contains(got, "review") {
		t.Errorf("the auditor was told review: %q", got)
	}
}
