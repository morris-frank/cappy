package app

import (
	"reflect"
	"testing"

	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

func TestProposeIssuesCarriesTheRecordersInferenceFromTheHeldBytes(t *testing.T) {
	got := ProposeIssues(HeldTasks{
		IntakeID: "01INTAKE", ContentHash: "sha256:abc", MeetingID: "mtg_1", MeetingLabel: "2026-07-02 Readout", Model: "meetjamie.ai",
		Tasks: []domain.Task{{Content: "Send the chemistry"}, {Content: "Booked", Completed: true}},
	})
	want := []ProposedIssue{{
		Proposal: domain.Proposal{Title: "Send the chemistry"},
		IntakeID: "01INTAKE", MeetingID: "mtg_1", MeetingLabel: "2026-07-02 Readout",
		Provenance: provenance.Block{Claim: provenance.Inferred, Model: "meetjamie.ai", Inputs: []string{"sha256:abc"}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ProposeIssues() = %+v, want %+v", got, want)
	}
}

func TestProposeIssuesLeavesAnUnknownHashOut(t *testing.T) {
	got := ProposeIssues(HeldTasks{Tasks: []domain.Task{{Content: "Send"}}})
	if len(got) != 1 || got[0].Provenance.Inputs != nil {
		t.Errorf("ProposeIssues() = %+v, want one proposal naming no input", got)
	}
}
