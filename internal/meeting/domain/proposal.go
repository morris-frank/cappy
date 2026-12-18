package domain

import "strings"

// Task is one action item a meeting's recorder extracted, as its held bytes
// state it. Assignee is nil where the recorder named nobody.
type Task struct {
	Content   string
	Completed bool
	Assignee  *Assignee
}

// Assignee is whom the recorder named for a task, as it named them: neither
// is matched against the attendee list or any other directory.
type Assignee struct {
	Name  string
	Email string
}

// Proposal is one task offered as an issue a person may file. It is a
// proposal and never an issue: nothing here files it.
type Proposal struct {
	Title    string
	Assignee *Assignee
}

// Propose is the open tasks as proposals, in the recorder's order: a
// completed task asks nothing more of anybody, and one with no words has no
// title a person could read.
func Propose(tasks []Task) []Proposal {
	var proposals []Proposal
	for _, task := range tasks {
		title := strings.Join(strings.Fields(task.Content), " ")
		if task.Completed || title == "" {
			continue
		}
		proposal := Proposal{Title: title}
		if task.Assignee != nil {
			assignee := *task.Assignee
			proposal.Assignee = &assignee
		}
		proposals = append(proposals, proposal)
	}
	return proposals
}
