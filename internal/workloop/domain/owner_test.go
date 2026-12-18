package domain_test

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// A lane is billed to the address its task's member resolves to, and to
// nobody where the member is no address: never a guess.
func TestALanesOwnerIsItsTasksMemberAddressOrNobody(t *testing.T) {
	for _, tc := range []struct {
		origin string
		shared bool
		want   string
	}{
		{"api:mara@acme.example", false, "mara@acme.example"},
		{"slack:Milo@acme.example", false, "Milo@acme.example"},
		{"terminal:mara@acme.example", false, "mara@acme.example"},
		{"telegram:42", false, ""},   // a bare chat id is nobody's address
		{"chat-reply:42", false, ""}, // nor is a reply's
		{"telegram:mara@acme.example", false, "mara@acme.example"},
		{"api:42", false, ""},
		{"terminal:mara", false, ""},
		{"api:mara@acme.example", true, ""},
		{"telegram", false, ""},
		{"", false, ""},
	} {
		task := savedtask.Task{Origin: savedtask.Origin(tc.origin), Shared: tc.shared}
		if got := domain.LaneOwner(task); got != tc.want {
			t.Errorf("LaneOwner(%q, shared %v) = %q, want %q", tc.origin, tc.shared, got, tc.want)
		}
	}
}
