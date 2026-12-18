package app

import (
	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// HeldTasks is the tasks one held capture's bytes carry, with what names
// those bytes and the meeting they are of. Tasks is nil where the bytes
// carried none.
type HeldTasks struct {
	// IntakeID and ContentHash name the held bytes the tasks were read from.
	IntakeID    string
	ContentHash string
	// MeetingID is the source's own identifier for the meeting, and
	// MeetingLabel the meeting as a reader is shown it (domain.Meeting.Label).
	MeetingID    string
	MeetingLabel string
	// Model names whose model extracted the tasks: the recorder's, never
	// cappy's.
	Model string
	Tasks []domain.Task
}

// ProposedIssue is one open task offered as an issue, with where it came from.
type ProposedIssue struct {
	domain.Proposal
	IntakeID     string
	MeetingID    string
	MeetingLabel string
	Provenance   provenance.Block
}

// ProposeIssues reads held's open tasks as proposed issues. It derives and
// writes nothing — it is handed no store and no tracker — so a proposal is
// shown to a person and filed, if at all, by one.
//
// Each is the recorder's inference from the meeting, from the held bytes'
// content hash, and is left unstamped: cappy read the claim, it did not make
// it, and a binary name and version on it would say otherwise.
func ProposeIssues(held HeldTasks) []ProposedIssue {
	var inputs []string
	if held.ContentHash != "" {
		inputs = []string{held.ContentHash}
	}
	var issues []ProposedIssue
	for _, proposal := range domain.Propose(held.Tasks) {
		issues = append(issues, ProposedIssue{
			Proposal:     proposal,
			IntakeID:     held.IntakeID,
			MeetingID:    held.MeetingID,
			MeetingLabel: held.MeetingLabel,
			Provenance: provenance.Block{
				Claim:  provenance.Inferred,
				Model:  held.Model,
				Inputs: inputs,
			},
		})
	}
	return issues
}
