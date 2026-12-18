package domain

import (
	"reflect"
	"testing"
)

func TestProposeKeepsOnlyOpenTasksInTheRecordersOrder(t *testing.T) {
	ada := &Assignee{Name: "Ada Example", Email: "ada@example.com"}
	got := Propose([]Task{
		{Content: "Send the  chemistry\n", Assignee: ada},
		{Content: "Book the readout", Completed: true, Assignee: ada},
		{Content: "   "},
		{Content: "Check the protocol"},
	})
	want := []Proposal{
		{Title: "Send the chemistry", Assignee: &Assignee{Name: "Ada Example", Email: "ada@example.com"}},
		{Title: "Check the protocol"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Propose() = %+v, want %+v", got, want)
	}
	ada.Name = "changed"
	if got[0].Assignee.Name != "Ada Example" {
		t.Error("a proposal shares its assignee with the task it was read from")
	}
}

func TestProposeOfNoTasksIsNone(t *testing.T) {
	if got := Propose(nil); got != nil {
		t.Errorf("Propose(nil) = %+v, want nil", got)
	}
}
