package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/grant/domain"
)

// An invented profile: two evidenced capabilities and one named gap.
const profile = `# Capability profile

Prose a person wrote is ignored.

## Groundwater sampling
terms: groundwater, aquifer*, Grundwasser
- report: wells-2025.md#results
- dataset: catalogue/wells

## Drone imaging
terms: drone, UAV
- deliverable: flights-d3.pdf

## Clinical trials
terms: clinical trial
`

func mustProfile(t *testing.T) domain.Profile {
	t.Helper()
	p, err := domain.ParseProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseProfileReadsTermsAndEvidence(t *testing.T) {
	p := mustProfile(t)
	if len(p.Capabilities) != 3 {
		t.Fatalf("capabilities = %d, want 3", len(p.Capabilities))
	}
	gw := p.Capabilities[0]
	if gw.Name != "Groundwater sampling" || len(gw.Terms) != 3 || len(gw.Evidence) != 2 {
		t.Fatalf("groundwater = %+v", gw)
	}
	if gw.Evidence[0] != "report: wells-2025.md#results" {
		t.Errorf("evidence[0] = %q", gw.Evidence[0])
	}
	if len(p.Capabilities[2].Evidence) != 0 {
		t.Errorf("a capability with no locator is a gap, got %v", p.Capabilities[2].Evidence)
	}
}

func TestParseProfileRefusesACapabilityWithoutTerms(t *testing.T) {
	if _, err := domain.ParseProfile("## Lonely\n- report: x.md\n"); err == nil {
		t.Fatal("want an error for a capability no call text could ever match")
	}
	if _, err := domain.ParseProfile("nothing here"); err == nil {
		t.Fatal("want an error for a profile with no capability")
	}
}

func TestScoreSplitsEvidencedFromUnevidencedNeeds(t *testing.T) {
	c := domain.Call{ID: "X-1", Topic: "Projects will map Aquifers with UAV flights and run a clinical trial."}
	f := domain.Score(c, mustProfile(t))
	if got := names(f.Evidenced); got != "Groundwater sampling,Drone imaging" {
		t.Errorf("evidenced = %s", got)
	}
	if got := names(f.Unevidenced); got != "Clinical trials" {
		t.Errorf("unevidenced = %s", got)
	}
	gw := f.Evidenced[0]
	if len(gw.Evidence) != 2 || gw.Terms[0] != "aquifer*" {
		t.Errorf("groundwater match = %+v", gw)
	}
	if !strings.Contains(gw.Quote, "Aquifers") {
		t.Errorf("quote %q does not show the call's words", gw.Quote)
	}
}

func TestScoreMatchesWholeWordsOnly(t *testing.T) {
	// "drones" is not "drone", and "groundwaterless" is not "groundwater":
	// only a trailing * widens a term.
	c := domain.Call{Topic: "Groundwaterless drones."}
	f := domain.Score(c, mustProfile(t))
	if len(f.Evidenced)+len(f.Unevidenced) != 0 {
		t.Errorf("want no match, got %+v", f)
	}
}

func TestRankOrdersByEvidencedFitThenGapsThenDeadline(t *testing.T) {
	d := func(s string) time.Time { tm, _ := time.Parse("2006-01-02", s); return tm }
	calls := []domain.Call{
		{ID: "none", Topic: "Nothing relevant."},
		{ID: "one-late", Topic: "groundwater", Deadline: d("2027-09-01")},
		{ID: "one-unknown", Topic: "groundwater"},
		{ID: "one-early", Topic: "groundwater", Deadline: d("2027-03-01")},
		{ID: "two", Topic: "groundwater by drone"},
		{ID: "one-gap", Topic: "groundwater clinical trial", Deadline: d("2027-01-15")},
		{ID: "gap-only", Topic: "clinical trial"},
	}
	var ids []string
	for _, f := range domain.Rank(calls, mustProfile(t)) {
		ids = append(ids, f.Call.ID)
	}
	want := "two,one-early,one-late,one-unknown,one-gap"
	if got := strings.Join(ids, ","); got != want {
		t.Errorf("rank = %s, want %s", got, want)
	}
}

func names(ms []domain.Match) string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Capability)
	}
	return strings.Join(out, ",")
}
