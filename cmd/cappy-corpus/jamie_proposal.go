package main

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingcontract "github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// pageProposals is the corpus page's Proposals: the tasks Jamie extracted
// from a shown meeting, read from custody alone. It decides access afresh,
// as Object does, from the stored meeting's own roster: the reader the
// listener verified, granted by the attendee rule, and nobody else, the
// operator included, since a proposal is offered to the meeting's own people.
// It reads and writes nothing else and calls nothing: serve holds no Linear
// credential, TestBinaryLinks keeps internal/linear out, and
// filing is the reader's, in Linear.
//
// held, where set, keeps what it read per meeting document: a document is
// named by its hash and a Jamie capture's bytes by theirs, so neither changes
// under its name, and a corrected capture is re-assembled into a document of
// another name. Access is still decided per request.
type pageProposals struct {
	data  objectstore.Store
	slack slackid.Directory
	zone  *time.Location
	held  *heldProposals
}

// heldProposals is each meeting document's roster and proposals as read.
type heldProposals struct {
	mu       sync.Mutex
	meetings map[string]meetingdomain.Meeting
	issues   map[string][]corpusapp.ProposedIssue
}

func newHeldProposals() *heldProposals {
	return &heldProposals{meetings: map[string]meetingdomain.Meeting{}, issues: map[string][]corpusapp.ProposedIssue{}}
}

func (p pageProposals) Proposed(ctx context.Context, meeting corpusapp.Document, held []corpusapp.HeldCapture) ([]corpusapp.ProposedIssue, error) {
	reader, known := corpusapp.ReaderFrom(ctx)
	if !known || meeting.Metadata == nil {
		return nil, nil
	}
	stored, err := p.stored(ctx, meeting.Locator)
	if err != nil {
		return nil, err
	}
	if !stored.MayRead(reader, p.slack) {
		return nil, nil
	}
	key := meeting.Locator
	for _, capture := range held {
		key += " " + capture.Key
	}
	if p.held != nil {
		p.held.mu.Lock()
		issues, read := p.held.issues[key]
		p.held.mu.Unlock()
		if read {
			return issues, nil
		}
	}
	issues, err := p.proposed(ctx, stored, held)
	if err == nil && p.held != nil {
		p.held.mu.Lock()
		p.held.issues[key] = issues
		p.held.mu.Unlock()
	}
	return issues, err
}

// stored is the meeting document locator names, read once where held.
func (p pageProposals) stored(ctx context.Context, locator string) (meetingdomain.Meeting, error) {
	if p.held != nil {
		p.held.mu.Lock()
		meeting, read := p.held.meetings[locator]
		p.held.mu.Unlock()
		if read {
			return meeting, nil
		}
	}
	document, err := docstore.NewReader(p.data).Read(ctx, locator)
	if err != nil {
		return meetingdomain.Meeting{}, fmt.Errorf("read meeting %s: %w", locator, err)
	}
	stored, err := meetingcontract.Decode(locator, document)
	if err != nil {
		return meetingdomain.Meeting{}, err
	}
	// Held without its utterances and summary, which neither access nor
	// proposals read: the roster and the parts.
	kept := meetingdomain.Meeting{Participants: stored.Meeting.Participants, Parts: stored.Meeting.Parts}
	if p.held != nil {
		p.held.mu.Lock()
		p.held.meetings[locator] = kept
		p.held.mu.Unlock()
	}
	return kept, nil
}

// proposed reads the tasks of each Jamie capture of stored among held.
func (p pageProposals) proposed(ctx context.Context, stored meetingdomain.Meeting, held []corpusapp.HeldCapture) ([]corpusapp.ProposedIssue, error) {
	store := artifactstore.New(p.data, nil)
	var issues []corpusapp.ProposedIssue
	for _, capture := range held {
		part := slices.IndexFunc(stored.Parts, func(part meetingdomain.Part) bool {
			return part.ContentHash == capture.ContentHash && part.MediaType == jamie.MediaType
		})
		if part < 0 || capture.Source != string(intakedomain.SourceKindJamie) {
			continue
		}
		rows, err := readCaptures(ctx, store, []string{capture.Key})
		if err != nil {
			return nil, err
		}
		proposed, err := jamieProposals(ctx, store, rows[0], p.zone)
		if err != nil {
			return nil, err
		}
		for _, issue := range proposed {
			issues = append(issues, corpusapp.ProposedIssue{
				Title: issue.Title, Assignee: namedAssignee(issue.Assignee),
				MeetingLabel: issue.MeetingLabel, IntakeID: issue.IntakeID,
			})
		}
	}
	return issues, nil
}

// namedAssignee is the assignee as Jamie named them: the name, the address
// beside it where Jamie gave one, and "" where it named nobody.
func namedAssignee(a *meetingdomain.Assignee) string {
	switch {
	case a == nil:
		return ""
	case a.Name != "" && a.Email != "":
		return a.Name + " <" + a.Email + ">"
	case a.Name != "":
		return a.Name
	}
	return a.Email
}

// jamieProposals reads the tasks Jamie extracted from one held meeting as
// proposed issues. It reads custody and writes nothing, there or anywhere.
func jamieProposals(ctx context.Context, store artifactstore.Store, row storedCapture, zone *time.Location) ([]meetingapp.ProposedIssue, error) {
	body, err := store.Read(ctx, row.key)
	if err != nil {
		return nil, err
	}
	meeting, err := jamie.Decode(body)
	if err != nil {
		return nil, fmt.Errorf("read tasks %s: %w", row.intake.Artifact.Location, err)
	}
	capture := fromIntake(row.intake)
	label := meetingdomain.Meeting{Date: capture.OccurredAt.In(zone).Format(time.DateOnly), Title: capture.Title}.Label()
	held := meetingapp.HeldTasks{
		IntakeID:     capture.IntakeID,
		ContentHash:  capture.ContentHash,
		MeetingID:    meeting.ID,
		MeetingLabel: label,
		Model:        jamie.Model,
	}
	for _, task := range meeting.Tasks {
		t := meetingdomain.Task{Content: task.Content, Completed: task.Completed}
		if task.Assignee != nil {
			t.Assignee = &meetingdomain.Assignee{Name: jamie.Name(task.Assignee.Name), Email: task.Assignee.Email}
		}
		held.Tasks = append(held.Tasks, t)
	}
	return meetingapp.ProposeIssues(held), nil
}
