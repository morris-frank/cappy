package domain_test

import (
	"reflect"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

const orderedPlan = "- A0 `before-any-lane`: ready.\n" +
	"\n" +
	"## Lane Sg — sign-in [morris-frank/cappy] (`cmd/cappy/login*.go`)\n" +
	"\n" +
	"- Sg1 the spike: merged vault#32.\n" +
	"- Sg2 `measure-the-token` (the spec's decision 1, `other-task`): parked, your hands. Gates every item below.\n" +
	"- Sg3 `register-a-client`: parked, your hands. behind Sg2.\n" +
	"- Sg4 `add-cappy-login`: in-flight (Sg2's answer may void it). behind Sg2, Sg3.\n" +
	"- Sg5 `give-one-token-source`: wondering, behind Sg4.\n" +
	"- Sg6 no task id at all: parked. behind Sg5.\n" +
	"\n" +
	"## Lane Dz — day zero [morris-frank/cappy]\n" +
	"\n" +
	"- Dz7 `build-the-urls`: parked (the task says ENG-1505 first). behind Sg4.\n" +
	"- Dz8 `run-setup`: ready. behind Sg4 and Dz7 (needs the sign-in).\n" +
	"- Dz3 `move-the-app`: merged #953.\n" +
	"- **#995 merged, for review.**\n"

// A chain (Sg2 → Sg3 → Sg4), a fork (Sg4 → Dz7, Dz8) across two lanes, and
// every bullet the format does not describe skipped.
func TestPlanOrderReadsEachLanesItemsAndWhatTheyAreBehind(t *testing.T) {
	got := domain.ParsePlanOrder(orderedPlan)
	want := []domain.PlanItem{
		{Lane: "Sg", ID: "Sg2", Task: "measure-the-token", State: "parked", Note: "your hands. Gates every item below"},
		{Lane: "Sg", ID: "Sg3", Task: "register-a-client", State: "parked", Behind: []string{"Sg2"}, Note: "your hands"},
		{Lane: "Sg", ID: "Sg4", Task: "add-cappy-login", State: "in-flight", Behind: []string{"Sg2", "Sg3"}, Note: "(Sg2's answer may void it)"},
		{Lane: "Dz", ID: "Dz7", Task: "build-the-urls", State: "parked", Behind: []string{"Sg4"}, Note: "(the task says ENG-1505 first)"},
		{Lane: "Dz", ID: "Dz8", Task: "run-setup", State: "ready", Behind: []string{"Sg4", "Dz7"}},
		{Lane: "Dz", ID: "Dz3", Task: "move-the-app", State: "merged", Note: "#953"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParsePlanOrder() =\n%+v\nwant\n%+v", got, want)
	}
}

// A bullet's pull requests are read as written, a URL or repo#N, and
// linked; a bare #N is left in the note, since a bullet cites other
// repositories' pull requests by it.
func TestPlanItemPullRequestsLinkOnlyWhereTheRepositoryIsWritten(t *testing.T) {
	got := domain.ParsePlanOrder("## Lane Lg — terraform [acme/terraform]\n" +
		"- Lg1 `apply-the-gateway`: in-review https://github.com/Acme/terraform/pull/583, then platform#523 after cappy's #9.\n")
	if len(got) != 1 || !reflect.DeepEqual(got[0].Pulls, []string{"https://github.com/Acme/terraform/pull/583", "platform#523"}) {
		t.Fatalf("ParsePlanOrder() pulls = %+v", got)
	}
	for ref, want := range map[string]string{
		"https://github.com/Acme/terraform/pull/583": "https://github.com/Acme/terraform/pull/583",
		"platform#523": "https://github.com/Acme/platform/pull/523",
		"#9":           "",
	} {
		if got := domain.PullURL("Acme", ref); got != want {
			t.Errorf("PullURL(%q) = %q, want %q", ref, got, want)
		}
	}
}

// The orchestrator's bullets as it writes them now: the id, the state, then
// the pull request and the task's words, no backticked task id; "done" is an
// operator step finished. The rail reads them all, the note holding the rest.
func TestPlanOrderReadsTheBulletsTheOrchestratorWrites(t *testing.T) {
	got := domain.ParsePlanOrder("## Lane Lp — the workbench may read ledger.project: SQL grant [acme/platform] (`services/**`)\n" +
		"- Lp1 in-review https://github.com/Acme/platform/pull/523 — grant-gxe-workbench-read-access-to-proje, platform half. Behind Lg1, merged and applied.\n" +
		"- Lp2 parked, needs the operator's hands — after Lp1 merges: apply `011_workbench_runtime_project_select.sql`. Behind Lp1.\n" +
		"- Lg2 done — applied: `mise run plan core/ledger`, No changes.\n")
	want := []domain.PlanItem{
		{
			Lane: "Lp", ID: "Lp1", State: "in-review", Behind: []string{"Lg1"}, Note: "https://github.com/Acme/platform/pull/523 — grant-gxe-workbench-read-access-to-proje, platform half",
			Pulls: []string{"https://github.com/Acme/platform/pull/523"},
		},
		{Lane: "Lp", ID: "Lp2", State: "parked", Behind: []string{"Lp1"}, Note: "needs the operator's hands — after Lp1 merges: apply `011_workbench_runtime_project_select.sql`"},
		{Lane: "Lp", ID: "Lg2", State: "done", Note: "applied: `mise run plan core/ledger`, No changes"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParsePlanOrder() =\n%+v\nwant\n%+v", got, want)
	}
}
